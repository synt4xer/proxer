package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synt4xer/proxer/database"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/indexer"
)

func TestPathPrefixAndGlobValidation(t *testing.T) {
	p, err := parsePathPrefix(" ./services/auth/ ")
	require.NoError(t, err)
	assert.Equal(t, "services/auth", p)

	p, err = parsePathPrefix(".")
	require.NoError(t, err)
	assert.Equal(t, "", p)

	_, err = parsePathPrefix("/etc/passwd")
	require.Error(t, err)
	_, err = parsePathPrefix("../outside")
	require.Error(t, err)

	assert.True(t, matchPathPrefix("services/auth/handler.go", "services/auth"))
	assert.False(t, matchPathPrefix("services/auth_v2/handler.go", "services/auth"))

	g, err := parseGlob("./src/**/*.ts")
	require.NoError(t, err)
	assert.Equal(t, "src/**/*.ts", g)
	assert.True(t, matchGlob(g, "src/index.ts"))
	assert.True(t, matchGlob(g, "src/a/b/c.ts"))
	assert.False(t, matchGlob(g, "other/index.ts"))

	assert.True(t, matchGlob("**/*.go", "main.go"))
	assert.True(t, matchGlob("**/*.go", "a/b/main.go"))
	assert.True(t, matchGlob("*.go", "a/b/main.go"))
	assert.False(t, matchGlob("src/*/main.go", "src/a/b/main.go"))

	_, err = parseGlob("/abs/*.go")
	require.Error(t, err)
	_, err = parseGlob("../**/*.go")
	require.Error(t, err)
	_, err = parseGlob("[unclosed")
	require.Error(t, err)

	_, _, err = func() (string, string, error) {
		_, err := buildPathFilter("", "", "unknown-lang")
		return "", "", err
	}()
	require.Error(t, err)
}

func TestClassifyHitRoleAndMultiLineImports(t *testing.T) {
	goChunk := `package auth

import (
	"context"
	"github.com/example/token"
)

func (s *Service) Verify(ctx context.Context) error {
	return token.Check(ctx)
}`
	role, sym := classifyHitRole(goChunk, 1, 5, "content")
	assert.Equal(t, roleImport, role)
	assert.Empty(t, sym)

	role, sym = classifyHitRole(goChunk, 1, 8, "content")
	assert.Equal(t, roleDef, role)
	assert.Equal(t, "Verify", sym)

	role, sym = classifyHitRole(goChunk, 1, 9, "content")
	assert.Equal(t, roleRef, role)
	assert.Empty(t, sym)

	role, sym = classifyHitRole(goChunk, 1, 0, "path")
	assert.Empty(t, role)
	assert.Empty(t, sym)

	sqlChunk := "CREATE TABLE IF NOT EXISTS user_tokens (\n  id INT PRIMARY KEY\n);"
	role, sym = classifyHitRole(sqlChunk, 1, 1, "content")
	assert.Equal(t, roleDef, role)
	assert.Equal(t, "user_tokens", sym)

	hclChunk := "resource \"aws_s3_bucket\" \"audit_logs\" {\n  acl = \"private\"\n}"
	role, sym = classifyHitRole(hclChunk, 1, 1, "content")
	assert.Equal(t, roleDef, role)
	assert.Equal(t, "audit_logs", sym)

	rustChunk := "pub async fn verify_signature() -> bool {\n  true\n}"
	role, sym = classifyHitRole(rustChunk, 1, 1, "content")
	assert.Equal(t, roleDef, role)
	assert.Equal(t, "verify_signature", sym)
}

func setupDiscoveryRepo(t *testing.T) (*sqlx.DB, string) {
	t.Helper()
	root := t.TempDir()

	files := map[string]string{
		".gitignore":                       "ignored.go\n",
		".env":                             "SECRET_TOKEN=VerifyToken\n",
		"services/auth/verifier.go":        "package auth\n\ntype Claims struct {\n\tTokenID string `json:\"token_id\"`\n}\n\nfunc VerifyToken(raw string) bool {\n\treturn raw != \"\"\n}\n",
		"services/auth/verifier_test.go":   "package auth\n\nimport \"testing\"\n\nfunc TestVerifyToken(t *testing.T) {\n\tVerifyToken(\"ok\")\n}\n",
		"services/billing/invoice.ts":      "export async function VerifyToken(raw: string): Promise<boolean> {\n  return raw.length > 0;\n}\n",
		"services/billing/invoice.test.ts": "import { VerifyToken } from './invoice';\nVerifyToken('test');\n",
		"docs/auth.md":                     "# Auth\nVerifyToken checks bearer tokens.\n",
		"ignored.go":                       "package ignored\nfunc VerifyToken() {}\n",
		"dist/bundle.min.js":               strings.Repeat("var x=VerifyToken;", 400) + "\n",
	}
	for rel, content := range files {
		abs := filepath.Join(root, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
		require.NoError(t, os.WriteFile(abs, []byte(content), 0o644))
	}

	db, err := database.Open(filepath.Join(root, config.DBFile), database.OpenOptions{Chunking: indexer.Chunking()})
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	return db, root
}

func TestScopedSearchFiltersFTS(t *testing.T) {
	db, root := setupDiscoveryRepo(t)
	baseOpts := SearchOptions{IgnoredDirs: config.DefaultIgnoredDirs}

	// --path
	opts := baseOpts
	opts.PathPrefix = "services/billing"
	res, err := PerformSearch(db, root, "VerifyToken", opts)
	require.NoError(t, err)
	require.NotEmpty(t, res.Results)
	for _, r := range res.Results {
		assert.True(t, strings.HasPrefix(r.Filepath, "services/billing/"), r.Filepath)
	}

	// --lang ts
	opts = baseOpts
	opts.Lang = "ts"
	res, err = PerformSearch(db, root, "VerifyToken", opts)
	require.NoError(t, err)
	require.Len(t, res.Results, 2)
	assert.Equal(t, "services/billing/invoice.ts", res.Results[0].Filepath)
	assert.Equal(t, roleDef, res.Results[0].Role)
	assert.Equal(t, "VerifyToken", res.Results[0].Symbol)

	// --glob
	opts = baseOpts
	opts.Glob = "**/*.go"
	res, err = PerformSearch(db, root, "VerifyToken", opts)
	require.NoError(t, err)
	require.Len(t, res.Results, 2)
	for _, r := range res.Results {
		assert.True(t, strings.HasSuffix(r.Filepath, ".go"))
	}

	// --kind test
	opts = baseOpts
	opts.Kind = "test"
	res, err = PerformSearch(db, root, "VerifyToken", opts)
	require.NoError(t, err)
	require.Len(t, res.Results, 2)
	assert.ElementsMatch(t, []string{
		"services/auth/verifier_test.go",
		"services/billing/invoice.test.ts",
	}, []string{res.Results[0].Filepath, res.Results[1].Filepath})
}

func TestExactLiteralAndRegexSearch(t *testing.T) {
	db, root := setupDiscoveryRepo(t)

	// Literal punctuation / struct tag search
	res, err := PerformSearch(db, root, "`json:\"token_id\"`", SearchOptions{
		IgnoredDirs: config.DefaultIgnoredDirs,
		Mode:        "literal",
	})
	require.NoError(t, err)
	require.Len(t, res.Results, 1)
	assert.Equal(t, "services/auth/verifier.go", res.Results[0].Filepath)
	assert.Equal(t, 4, res.Results[0].Line)
	assert.Contains(t, res.Results[0].Snippet, "<b>`json:\"token_id\"`</b>")
	assert.NotEmpty(t, res.Results[0].Hash)

	// Literal case-insensitive
	res, err = PerformSearch(db, root, "verifytoken", SearchOptions{
		IgnoredDirs: config.DefaultIgnoredDirs,
		Mode:        "literal",
		IgnoreCase:  true,
		Lang:        "go",
	})
	require.NoError(t, err)
	require.Len(t, res.Results, 2)
	assert.Equal(t, "services/auth/verifier.go", res.Results[0].Filepath)

	// Regex search (must exclude .env, ignored.go, and minified bundle.min.js)
	res, err = PerformSearch(db, root, `func\s+Verify\w+`, SearchOptions{
		IgnoredDirs: config.DefaultIgnoredDirs,
		Mode:        "regex",
	})
	require.NoError(t, err)
	require.Len(t, res.Results, 1)
	assert.Equal(t, "services/auth/verifier.go", res.Results[0].Filepath)
	assert.Equal(t, roleDef, res.Results[0].Role)
	assert.Equal(t, "VerifyToken", res.Results[0].Symbol)

	// Invalid regex & invalid mode fail fast
	_, err = PerformSearch(db, root, "[unclosed", SearchOptions{Mode: "regex"})
	require.Error(t, err)
	_, err = PerformSearch(db, root, "foo", SearchOptions{Mode: "fuzzy"})
	require.Error(t, err)

	// Empty keyword in exact mode returns empty results
	emptyRes, err := PerformSearch(db, root, "", SearchOptions{Mode: "literal"})
	require.NoError(t, err)
	assert.Empty(t, emptyRes.Results)

	// Long chunk snippet windowing (startRune > 0 and endRune < total) + docs kind
	longFile := filepath.Join(root, "docs", "long.md")
	require.NoError(t, os.WriteFile(longFile, []byte(strings.Repeat("word ", 60)+"ExactLongMarker"+strings.Repeat(" tail", 60)+"\n"), 0o644))
	longRes, err := PerformSearch(db, root, "ExactLongMarker", SearchOptions{
		IgnoredDirs: config.DefaultIgnoredDirs,
		Mode:        "literal",
		Kind:        "docs",
	})
	require.NoError(t, err)
	require.Len(t, longRes.Results, 1)
	assert.True(t, strings.HasPrefix(longRes.Results[0].Snippet, "..."))
	assert.True(t, strings.HasSuffix(longRes.Results[0].Snippet, "..."))
	assert.Equal(t, roleRef, longRes.Results[0].Role)

	// Limit clamping and truncation in exact mode
	truncRes, err := PerformSearch(db, root, "VerifyToken", SearchOptions{
		IgnoredDirs: config.DefaultIgnoredDirs,
		Mode:        "literal",
		Limit:       1,
	})
	require.NoError(t, err)
	assert.True(t, truncRes.Truncated)
	assert.Len(t, truncRes.Results, 1)
}

func TestHybridFTSAndLiteralFallback(t *testing.T) {
	db, root := setupDiscoveryRepo(t)

	require.NoError(t, os.WriteFile(filepath.Join(root, "services", "auth", "hybrid.go"), []byte(
		"package auth\n\nfunc NewHTTPServer() {}\n\nfunc WithAuthMiddleware() {}\n\nfunc Check(err error) error {\n\tx := 1\n\t_ = x\n\tif err != nil {\n\t\treturn err\n\t}\n\treturn nil\n}\n",
	), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "services", "auth", "other.go"), []byte(
		"package auth\n\nfunc Ignore(err error) {\n\tif err == nil {\n\t\treturn\n\t}\n}\n",
	), 0o644))

	// 1. CamelCase/PascalCase tail query resolves in FTS5 without falling back to literal.
	res, err := PerformSearch(db, root, "HTTPServer", SearchOptions{
		IgnoredDirs: config.DefaultIgnoredDirs,
	})
	require.NoError(t, err)
	require.Len(t, res.Results, 1)
	assert.Equal(t, "services/auth/hybrid.go", res.Results[0].Filepath)
	assert.Equal(t, 3, res.Results[0].Line)
	assert.NotNil(t, res.Refreshed)

	res, err = PerformSearch(db, root, "AuthMiddleware", SearchOptions{
		IgnoredDirs: config.DefaultIgnoredDirs,
	})
	require.NoError(t, err)
	require.Len(t, res.Results, 1)
	assert.Equal(t, "services/auth/hybrid.go", res.Results[0].Filepath)
	assert.Equal(t, 5, res.Results[0].Line)

	// 2. Pure symbol/operator query auto-falls back to literal.
	res, err = PerformSearch(db, root, ":=", SearchOptions{
		IgnoredDirs: config.DefaultIgnoredDirs,
	})
	require.NoError(t, err)
	require.Len(t, res.Results, 1)
	assert.Equal(t, "services/auth/hybrid.go", res.Results[0].Filepath)
	assert.Equal(t, 8, res.Results[0].Line)

	// 3. Code-operator query ("err != nil") auto-falls back to literal and does not match "err == nil".
	res, err = PerformSearch(db, root, "err != nil", SearchOptions{
		IgnoredDirs: config.DefaultIgnoredDirs,
	})
	require.NoError(t, err)
	require.Len(t, res.Results, 1)
	assert.Equal(t, "services/auth/hybrid.go", res.Results[0].Filepath)
	assert.Equal(t, 10, res.Results[0].Line)

	// 4. Mid-word substring (0 hits in FTS5) auto-falls back to literal.
	res, err = PerformSearch(db, root, "ddlewa", SearchOptions{
		IgnoredDirs: config.DefaultIgnoredDirs,
	})
	require.NoError(t, err)
	require.Len(t, res.Results, 1)
	assert.Equal(t, "services/auth/hybrid.go", res.Results[0].Filepath)
	assert.Equal(t, 5, res.Results[0].Line)
}

func TestPerformFilesDiscoveryAndBounds(t *testing.T) {
	_, root := setupDiscoveryRepo(t)

	res, err := PerformFiles(root, FilesOptions{
		IgnoredDirs: config.DefaultIgnoredDirs,
	})
	require.NoError(t, err)
	assert.False(t, res.Truncated)
	assert.NotContains(t, res.Files, ".env")
	assert.NotContains(t, res.Files, "ignored.go")
	assert.Contains(t, res.Files, "services/auth/verifier.go")

	// --lang and --kind test
	res, err = PerformFiles(root, FilesOptions{
		IgnoredDirs: config.DefaultIgnoredDirs,
		Lang:        "ts",
		Kind:        "test",
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"services/billing/invoice.test.ts"}, res.Files)

	// --max-depth 2 (root=1, dist/docs/services=2 -> no files in services/auth/* which is depth 3)
	res, err = PerformFiles(root, FilesOptions{
		IgnoredDirs: config.DefaultIgnoredDirs,
		MaxDepth:    2,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"dist/bundle.min.js", "docs/auth.md"}, res.Files)

	// --limit and ReadOnly
	res, err = PerformFiles(root, FilesOptions{
		IgnoredDirs: config.DefaultIgnoredDirs,
		Limit:       2,
		ReadOnly:    true,
	})
	require.NoError(t, err)
	assert.True(t, res.Truncated)
	assert.Len(t, res.Files, 2)
	assert.True(t, res.Stale)
	assert.Equal(t, "readonly", res.StaleReason)

	// Negative max-depth, invalid kind, invalid glob
	_, err = PerformFiles(root, FilesOptions{MaxDepth: -1})
	require.Error(t, err)
	_, err = PerformFiles(root, FilesOptions{Kind: "bogus"})
	require.Error(t, err)
	_, err = PerformFiles(root, FilesOptions{Glob: "[bad"})
	require.Error(t, err)
	assert.True(t, matchGlob("", "any.go"))
	assert.True(t, matchGlob("a/**/**/b.go", "a/x/b.go"))
	assert.Equal(t, maxFilesLimit, clampFilesLimit(5000))

	// 32 KB payload cap
	bigRoot := t.TempDir()
	for i := 0; i < 600; i++ {
		name := fmt.Sprintf("pkg/sub/very_long_directory_and_filename_for_budget_test_%04d.go", i)
		abs := filepath.Join(bigRoot, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
		require.NoError(t, os.WriteFile(abs, []byte("package sub\n"), 0o644))
	}
	bigRes, err := PerformFiles(bigRoot, FilesOptions{Limit: 1000})
	require.NoError(t, err)
	assert.Equal(t, 600, bigRes.Total)
	assert.True(t, bigRes.Truncated)
	assert.Less(t, len(bigRes.Files), 600)
}

func TestPerformFilesWalkEdgeCases(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "ok.go"), []byte("package ok\n"), 0o644))

	// Oversized file is skipped.
	oversized := filepath.Join(root, "oversized.go")
	f, err := os.Create(oversized)
	require.NoError(t, err)
	require.NoError(t, f.Truncate(config.MaxFileSize+1))
	require.NoError(t, f.Close())

	// Unreadable subdirectory is skipped without failing the walk.
	if os.Geteuid() != 0 {
		locked := filepath.Join(root, "locked")
		require.NoError(t, os.Mkdir(locked, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(locked, "hidden.go"), []byte("package locked\n"), 0o644))
		require.NoError(t, os.Chmod(locked, 0o000))
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	}

	res, err := PerformFiles(root, FilesOptions{IgnoredDirs: config.DefaultIgnoredDirs})
	require.NoError(t, err)
	assert.Equal(t, []string{"ok.go"}, res.Files)

	// Cancelled context aborts the walk.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = PerformFiles(root, FilesOptions{Ctx: ctx})
	require.ErrorIs(t, err, context.Canceled)

	// Missing root fails fast.
	_, err = PerformFiles(filepath.Join(t.TempDir(), "missing"), FilesOptions{})
	require.ErrorContains(t, err, "failed to walk the project root")
}
