package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synt4xer/proxer/internal/config"
)

func TestPerformOutlineAndReadSymbol(t *testing.T) {
	root := t.TempDir()

	goFile := `package sample

type Token struct {
	Raw string
}

func (t *Token) Validate() bool {
	return t.Raw != ""
}

type Session struct{}

func (s *Session) Validate() bool {
	return true
}

func AuthMiddleware() {}
`
	require.NoError(t, os.WriteFile(filepath.Join(root, "auth.go"), []byte(goFile), 0644))

	pyFile := `class AuthService:
    def login(self, user):
        return user == "ok"
`
	require.NoError(t, os.WriteFile(filepath.Join(root, "auth.py"), []byte(pyFile), 0644))

	// Outline works with zero SQLite database in root.
	out, err := PerformOutline(root, "auth.go")
	require.NoError(t, err)
	assert.Equal(t, root, out.Root)
	assert.Equal(t, "auth.go", out.Filepath)
	assert.Equal(t, "go", out.Language)
	assert.Equal(t, "go/ast", out.Engine)
	assert.False(t, out.Approximate)
	assert.False(t, out.PartialParse)
	assert.False(t, out.Truncated)
	assert.NotEmpty(t, out.Hash)
	assert.Equal(t, 17, out.TotalLines)
	require.Len(t, out.Symbols, 5)

	// Bare unique symbol
	symRead, err := PerformReadSymbol(root, "auth.go", "AuthMiddleware", ReadOptions{Numbered: true})
	require.NoError(t, err)
	assert.Equal(t, 17, symRead.StartLine)
	assert.Equal(t, 17, symRead.EndLine)
	assert.Contains(t, symRead.Content, "17\tfunc AuthMiddleware() {}")
	assert.False(t, symRead.Approximate)

	// Qualified symbol disambiguates Validate
	qRead, err := PerformReadSymbol(root, "auth.go", "Token.Validate", ReadOptions{})
	require.NoError(t, err)
	assert.Equal(t, 7, qRead.StartLine)
	assert.Equal(t, 9, qRead.EndLine)
	assert.Contains(t, qRead.Content, "func (t *Token) Validate() bool")

	// Ambiguous bare symbol refuses with structured candidates
	_, err = PerformReadSymbol(root, "auth.go", "Validate", ReadOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ambiguous symbol")
	assert.Contains(t, err.Error(), "Token.Validate")
	assert.Contains(t, err.Error(), "Session.Validate")

	// Tree-sitter file reports approximate: false
	pyRead, err := PerformReadSymbol(root, "auth.py", "AuthService.login", ReadOptions{})
	require.NoError(t, err)
	assert.False(t, pyRead.Approximate)
	assert.Equal(t, 2, pyRead.StartLine)
	assert.Equal(t, 3, pyRead.EndLine)

	// Heuristic file propagates approximate: true
	sqlFile := "CREATE TABLE users (\n    id INT PRIMARY KEY\n);\n"
	require.NoError(t, os.WriteFile(filepath.Join(root, "schema.sql"), []byte(sqlFile), 0644))
	sqlRead, err := PerformReadSymbol(root, "schema.sql", "users", ReadOptions{})
	require.NoError(t, err)
	assert.True(t, sqlRead.Approximate)
	assert.Equal(t, 1, sqlRead.StartLine)

	// Not found / empty symbol / missing file / outside root
	_, err = PerformReadSymbol(root, "auth.go", "DoesNotExist", ReadOptions{})
	require.Error(t, err)
	_, err = PerformReadSymbol(root, "auth.go", "", ReadOptions{})
	require.Error(t, err)
	_, err = PerformOutline(root, "missing.go")
	require.Error(t, err)
	_, err = PerformReadSymbol(root, "missing.go", "X", ReadOptions{})
	require.Error(t, err)
	_, err = PerformOutline(root, "../outside.go")
	require.Error(t, err)
}

func TestPerformOutlinePayloadCapAndSymbolTruncation(t *testing.T) {
	root := t.TempDir()

	// Generate a Go file with enough functions that serialized outline > 64 KB.
	var sb strings.Builder
	sb.WriteString("package big\n\n")
	for i := 0; i < 600; i++ {
		fmt.Fprintf(&sb, "func VeryLongFunctionNameForOutlinePayloadCapTestingNumber%04d() {}\n", i)
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "big.go"), []byte(sb.String()), 0644))

	out, err := PerformOutline(root, "big.go")
	require.NoError(t, err)
	assert.True(t, out.Truncated)
	assert.Less(t, len(out.Symbols), 600)

	encoded, err := json.Marshal(out)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(encoded), config.MaxReadBytes)

	// Generate a huge function (> 64 KB) and read via PerformReadSymbol.
	var bigFn strings.Builder
	bigFn.WriteString("package bigfn\n\nfunc Huge() {\n")
	for i := 0; i < 2000; i++ {
		bigFn.WriteString("\t_ = \"this is a padding line for testing 64KB symbol read truncation\"\n")
	}
	bigFn.WriteString("}\n")
	require.NoError(t, os.WriteFile(filepath.Join(root, "huge.go"), []byte(bigFn.String()), 0644))

	res, err := PerformReadSymbol(root, "huge.go", "Huge", ReadOptions{})
	require.NoError(t, err)
	assert.True(t, res.Truncated)
	assert.LessOrEqual(t, len(res.Content), config.MaxReadBytes)
	assert.Greater(t, res.NextStart, res.EndLine)
}
