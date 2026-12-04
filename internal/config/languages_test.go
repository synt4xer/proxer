package config_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synt4xer/proxer/internal/config"
)

func TestPolyglotLanguageRegistryCoverage(t *testing.T) {
	expectedCode := []string{
		"main.go", "lib.rs", "app.cpp", "kernel.cu", "init.s", "math.f90",
		"App.java", "Main.kt", "Build.scala", "script.groovy", "core.clj", "deps.edn",
		"Program.cs", "Lib.fsx", "Module.vb", "View.swift", "main.dart",
		"index.ts", "App.tsx", "Page.vue", "Widget.svelte", "index.astro",
		"app.py", "script.rb", "index.php", "tool.pl", "init.lua", "stats.jl",
		"app.cr", "fast.nim", "model.mojo", "run.zsh", "prompt.fish", "build.ps1", "build.bat",
		"server.ex", "app.gleam", "Main.hs", "parser.ml", "Main.elm", "Main.purs",
		"init.el", "macro.scm", "lang.rkt",
		"shader.wgsl", "shader.hlsl", "shader.metal", "cpu.sv", "alu.vhd",
		"Token.sol", "coin.move", "contract.cairo",
		"schema.prisma", "service.thrift", "msg.capnp", "data.fbs", "event.avsc",
		"flake.nix", "rules.bzl", "BUILD.bazel", "CMakeLists.txt", "meson.build",
		"Containerfile", "GNUmakefile", "Justfile", "Taskfile.yml", "Tiltfile",
		"Vagrantfile", "Caddyfile", "Cargo.toml", "pyproject.toml",
	}
	for _, name := range expectedCode {
		spec, ok := config.LookupFileSpec(name)
		assert.True(t, ok, "expected %s to be in polyglot registry", name)
		assert.Equal(t, config.KindCode, spec.Kind, "expected %s to be KindCode", name)
		assert.NotEmpty(t, spec.Language, "expected %s to have a language", name)
	}

	expectedDocs := []string{"README.md", "guide.mdx", "notes.txt", "spec.rst", "manual.adoc", "todo.org", "paper.tex"}
	for _, name := range expectedDocs {
		spec, ok := config.LookupFileSpec(name)
		assert.True(t, ok, "expected %s to be in polyglot registry", name)
		assert.Equal(t, config.KindDocs, spec.Kind, "expected %s to be KindDocs", name)
	}

	for ext, spec := range config.ExtensionSpecs {
		assert.Equal(t, spec.Kind, config.AllowedExtensions[ext], "AllowedExtensions must match ExtensionSpecs for %s", ext)
	}
	for name, spec := range config.ExactNameSpecs {
		assert.Equal(t, spec.Kind, config.AllowedExactNames[name], "AllowedExactNames must match ExactNameSpecs for %s", name)
	}
}

func TestIsIndentSensitive(t *testing.T) {
	sensitive := []string{"app.py", "types.pyi", "config.yaml", "docker-compose.yml", "fast.nim", "Main.hs", "Makefile", "GNUmakefile", "view.pug", "app.coffee", "style.sass"}
	for _, name := range sensitive {
		assert.True(t, config.IsIndentSensitive(name), "expected %s to be indent-sensitive", name)
	}

	insensitive := []string{"main.go", "lib.rs", "index.ts", "App.java", "README.md", "unknown.bin"}
	for _, name := range insensitive {
		assert.False(t, config.IsIndentSensitive(name), "expected %s not to be indent-sensitive", name)
	}
}

func TestResolveToolProfile(t *testing.T) {
	t.Setenv(config.ToolsEnvVar, "")
	profile, err := config.ResolveToolProfile("")
	require.NoError(t, err)
	assert.Equal(t, config.ToolProfileRetrieval, profile)

	t.Setenv(config.ToolsEnvVar, "full")
	profile, err = config.ResolveToolProfile("")
	require.NoError(t, err)
	assert.Equal(t, config.ToolProfileFull, profile)

	profile, err = config.ResolveToolProfile("retrieval")
	require.NoError(t, err)
	assert.Equal(t, config.ToolProfileRetrieval, profile)

	_, err = config.ResolveToolProfile("edit-only")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid tool profile")
}

func TestNormalizeAndMatchesLanguage(t *testing.T) {
	cases := map[string]string{
		"":       "",
		"go":     "go",
		"golang": "go",
		"ts":     "typescript",
		"TSX":    "typescript",
		"py":     "python",
		"rs":     "rust",
		"c++":    "cpp",
		"c#":     "csharp",
		"md":     "markdown",
		"tf":     "hcl",
		"sh":     "shell",
	}
	for input, want := range cases {
		got, ok := config.NormalizeLanguage(input)
		assert.True(t, ok, "input %q", input)
		assert.Equal(t, want, got, "input %q", input)
	}

	_, ok := config.NormalizeLanguage("brainfuck")
	assert.False(t, ok)

	assert.True(t, config.MatchesLanguage("main.go", ""))
	assert.True(t, config.MatchesLanguage("main.go", "go"))
	assert.True(t, config.MatchesLanguage("app.tsx", "typescript"))
	assert.False(t, config.MatchesLanguage("app.py", "go"))
	assert.False(t, config.MatchesLanguage("unknown.bin", "go"))
}
