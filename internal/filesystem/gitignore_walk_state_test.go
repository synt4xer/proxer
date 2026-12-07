package filesystem_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/synt4xer/proxer/internal/filesystem"
)

func TestGitignore_TopDownWalkStateMatchesLikeGit(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".git", "info", "exclude"), "scratch/\n")
	writeFile(t, filepath.Join(root, ".gitignore"), "/dist\n*.log\n!keep.log\n")
	writeFile(t, filepath.Join(root, "pkg", ".gitignore"), "*.gen.go\n/local\n")

	m := filesystem.NewIgnoreMatcher(root, []string{"node_modules"})
	rootState := m.RootState()
	pkgState := rootState.EnterDir("pkg")

	t.Run("exact ignored dir names always win", func(t *testing.T) {
		assert.True(t, rootState.IsDirIgnored("node_modules", "node_modules"))
		assert.True(t, pkgState.IsDirIgnored("pkg/node_modules", "node_modules"))
	})
	t.Run("info/exclude applies from the root layer", func(t *testing.T) {
		assert.True(t, rootState.IsDirIgnored("scratch", "scratch"))
	})
	t.Run("anchored rule only hits at its own level", func(t *testing.T) {
		assert.True(t, rootState.IsDirIgnored("dist", "dist"))
		assert.False(t, pkgState.IsDirIgnored("pkg/dist", "dist"))
		assert.True(t, pkgState.IsDirIgnored("pkg/local", "local"))
	})
	t.Run("nested gitignore adds to inherited rules", func(t *testing.T) {
		assert.True(t, pkgState.IsFileIgnored("pkg/api.gen.go"))
		assert.True(t, pkgState.IsFileIgnored("pkg/debug.log"))
		assert.False(t, pkgState.IsFileIgnored("pkg/keep.log"))
		assert.False(t, pkgState.IsFileIgnored("pkg/api.go"))
	})
	t.Run("entering a directory without a gitignore reuses the parent state", func(t *testing.T) {
		emptyState := rootState.EnterDir("docs")
		assert.True(t, emptyState.IsFileIgnored("docs/run.log"))
		assert.False(t, rootState.EnterDir("").IsFileIgnored("README.md"))
	})
}

func TestGitignore_RepositoryWithoutAnyRulesIgnoresNothing(t *testing.T) {
	root := t.TempDir()
	m := filesystem.NewIgnoreMatcher(root, nil)

	state := m.RootState()

	assert.False(t, state.IsDirIgnored("src", "src"))
	assert.False(t, state.IsFileIgnored("src/main.go"))
	assert.False(t, m.IsPathIgnored("src/main.go", false))
	assert.False(t, m.IsPathIgnored("src", true))
}

func TestGitignore_PathQueriesOutsideAWalkLoadAncestorRules(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "svc", "api", ".gitignore"), "secrets.txt\ntmp/\n")

	m := filesystem.NewIgnoreMatcher(root, nil)

	assert.True(t, m.IsPathIgnored("svc/api/secrets.txt", false))
	assert.True(t, m.IsPathIgnored("svc/api/tmp", true))
	assert.False(t, m.IsPathIgnored("svc/api/main.go", false))
	assert.False(t, m.IsPathIgnored("svc/other/secrets.txt", false))
}

func TestGitignore_DegenerateAndDoubleStarPatterns(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".gitignore"), "/\n!\n\n#only comment\n/**\n")

	m := filesystem.NewIgnoreMatcher(root, nil)

	assert.True(t, m.IsPathIgnored("anything/at/all.go", false), "'/**' ignores everything below the root")
}

func TestGitignore_DoubleStarInMiddleSpansAnyDepth(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".gitignore"), "docs/**/draft.md\nout/**\n")

	m := filesystem.NewIgnoreMatcher(root, nil)

	assert.True(t, m.IsPathIgnored("docs/draft.md", false))
	assert.True(t, m.IsPathIgnored("docs/a/b/c/draft.md", false))
	assert.False(t, m.IsPathIgnored("docs/a/final.md", false))
	assert.True(t, m.IsPathIgnored("out/bin/app", false))
}
