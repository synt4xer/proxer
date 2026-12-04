package config

import (
	"path/filepath"
	"strings"
)

// FileKind classifies an indexable file in the authoritative extension and
// exact-name registries shared by the filesystem scanner and search ranking.
type FileKind int

const (
	KindCode FileKind = iota
	KindDocs
)

// LanguageSpec describes an indexable file type in the unified polyglot registry.
type LanguageSpec struct {
	Language        string
	Kind            FileKind
	IndentSensitive bool
}

// ExtensionSpecs is the authoritative mapping from lowercase file extension to
// LanguageSpec. AllowedExtensions is derived from this map so scanner
// eligibility and kind classification cannot drift.
var ExtensionSpecs = map[string]LanguageSpec{
	// Systems & low-level
	".go":   {Language: "go", Kind: KindCode},
	".rs":   {Language: "rust", Kind: KindCode},
	".c":    {Language: "c", Kind: KindCode},
	".h":    {Language: "c", Kind: KindCode},
	".cc":   {Language: "cpp", Kind: KindCode},
	".hh":   {Language: "cpp", Kind: KindCode},
	".cpp":  {Language: "cpp", Kind: KindCode},
	".hpp":  {Language: "cpp", Kind: KindCode},
	".cxx":  {Language: "cpp", Kind: KindCode},
	".hxx":  {Language: "cpp", Kind: KindCode},
	".inl":  {Language: "cpp", Kind: KindCode},
	".zig":  {Language: "zig", Kind: KindCode},
	".odin": {Language: "odin", Kind: KindCode},
	".v":    {Language: "v", Kind: KindCode},
	".asm":  {Language: "asm", Kind: KindCode},
	".s":    {Language: "asm", Kind: KindCode},
	".cu":   {Language: "cuda", Kind: KindCode},
	".cuh":  {Language: "cuda", Kind: KindCode},
	".f":    {Language: "fortran", Kind: KindCode},
	".f90":  {Language: "fortran", Kind: KindCode},
	".f95":  {Language: "fortran", Kind: KindCode},

	// JVM / .NET / Apple
	".java":   {Language: "java", Kind: KindCode},
	".kt":     {Language: "kotlin", Kind: KindCode},
	".kts":    {Language: "kotlin", Kind: KindCode},
	".scala":  {Language: "scala", Kind: KindCode},
	".sc":     {Language: "scala", Kind: KindCode},
	".groovy": {Language: "groovy", Kind: KindCode},
	".clj":    {Language: "clojure", Kind: KindCode},
	".cljs":   {Language: "clojure", Kind: KindCode},
	".cljc":   {Language: "clojure", Kind: KindCode},
	".edn":    {Language: "clojure", Kind: KindCode},
	".cs":     {Language: "csharp", Kind: KindCode},
	".fs":     {Language: "fsharp", Kind: KindCode, IndentSensitive: true},
	".fsi":    {Language: "fsharp", Kind: KindCode, IndentSensitive: true},
	".fsx":    {Language: "fsharp", Kind: KindCode, IndentSensitive: true},
	".vb":     {Language: "vb", Kind: KindCode},
	".swift":  {Language: "swift", Kind: KindCode},
	".m":      {Language: "objc", Kind: KindCode},
	".mm":     {Language: "objcpp", Kind: KindCode},
	".dart":   {Language: "dart", Kind: KindCode},

	// Web / scripting / dynamic
	".js":      {Language: "javascript", Kind: KindCode},
	".jsx":     {Language: "javascript", Kind: KindCode},
	".mjs":     {Language: "javascript", Kind: KindCode},
	".cjs":     {Language: "javascript", Kind: KindCode},
	".ts":      {Language: "typescript", Kind: KindCode},
	".tsx":     {Language: "typescript", Kind: KindCode},
	".mts":     {Language: "typescript", Kind: KindCode},
	".cts":     {Language: "typescript", Kind: KindCode},
	".coffee":  {Language: "coffeescript", Kind: KindCode, IndentSensitive: true},
	".vue":     {Language: "vue", Kind: KindCode},
	".svelte":  {Language: "svelte", Kind: KindCode},
	".astro":   {Language: "astro", Kind: KindCode},
	".html":    {Language: "html", Kind: KindCode},
	".htm":     {Language: "html", Kind: KindCode},
	".pug":     {Language: "pug", Kind: KindCode, IndentSensitive: true},
	".css":     {Language: "css", Kind: KindCode},
	".scss":    {Language: "scss", Kind: KindCode},
	".sass":    {Language: "sass", Kind: KindCode, IndentSensitive: true},
	".less":    {Language: "less", Kind: KindCode},
	".py":      {Language: "python", Kind: KindCode, IndentSensitive: true},
	".pyi":     {Language: "python", Kind: KindCode, IndentSensitive: true},
	".ipynb":   {Language: "python", Kind: KindCode},
	".rb":      {Language: "ruby", Kind: KindCode},
	".rake":    {Language: "ruby", Kind: KindCode},
	".gemspec": {Language: "ruby", Kind: KindCode},
	".php":     {Language: "php", Kind: KindCode},
	".phtml":   {Language: "php", Kind: KindCode},
	".pl":      {Language: "perl", Kind: KindCode},
	".pm":      {Language: "perl", Kind: KindCode},
	".lua":     {Language: "lua", Kind: KindCode},
	".r":       {Language: "r", Kind: KindCode},
	".rmd":     {Language: "r", Kind: KindCode},
	".jl":      {Language: "julia", Kind: KindCode},
	".cr":      {Language: "crystal", Kind: KindCode},
	".nim":     {Language: "nim", Kind: KindCode, IndentSensitive: true},
	".mojo":    {Language: "mojo", Kind: KindCode, IndentSensitive: true},
	".sh":      {Language: "shell", Kind: KindCode},
	".bash":    {Language: "shell", Kind: KindCode},
	".zsh":     {Language: "shell", Kind: KindCode},
	".fish":    {Language: "shell", Kind: KindCode},
	".ps1":     {Language: "powershell", Kind: KindCode},
	".psm1":    {Language: "powershell", Kind: KindCode},
	".bat":     {Language: "batch", Kind: KindCode},
	".cmd":     {Language: "batch", Kind: KindCode},

	// Functional / BEAM / ML
	".ex":    {Language: "elixir", Kind: KindCode},
	".exs":   {Language: "elixir", Kind: KindCode},
	".erl":   {Language: "erlang", Kind: KindCode},
	".hrl":   {Language: "erlang", Kind: KindCode},
	".gleam": {Language: "gleam", Kind: KindCode},
	".hs":    {Language: "haskell", Kind: KindCode, IndentSensitive: true},
	".lhs":   {Language: "haskell", Kind: KindCode, IndentSensitive: true},
	".ml":    {Language: "ocaml", Kind: KindCode},
	".mli":   {Language: "ocaml", Kind: KindCode},
	".elm":   {Language: "elm", Kind: KindCode, IndentSensitive: true},
	".purs":  {Language: "purescript", Kind: KindCode, IndentSensitive: true},
	".lisp":  {Language: "lisp", Kind: KindCode},
	".el":    {Language: "lisp", Kind: KindCode},
	".scm":   {Language: "scheme", Kind: KindCode},
	".rkt":   {Language: "racket", Kind: KindCode},

	// Shaders / HDL / smart contracts / IDL / data
	".glsl":    {Language: "glsl", Kind: KindCode},
	".vert":    {Language: "glsl", Kind: KindCode},
	".frag":    {Language: "glsl", Kind: KindCode},
	".hlsl":    {Language: "hlsl", Kind: KindCode},
	".wgsl":    {Language: "wgsl", Kind: KindCode},
	".metal":   {Language: "metal", Kind: KindCode},
	".sv":      {Language: "systemverilog", Kind: KindCode},
	".svh":     {Language: "systemverilog", Kind: KindCode},
	".vhd":     {Language: "vhdl", Kind: KindCode},
	".vhdl":    {Language: "vhdl", Kind: KindCode},
	".sol":     {Language: "solidity", Kind: KindCode},
	".move":    {Language: "move", Kind: KindCode},
	".cairo":   {Language: "cairo", Kind: KindCode},
	".proto":   {Language: "protobuf", Kind: KindCode},
	".graphql": {Language: "graphql", Kind: KindCode},
	".gql":     {Language: "graphql", Kind: KindCode},
	".prisma":  {Language: "prisma", Kind: KindCode},
	".thrift":  {Language: "thrift", Kind: KindCode},
	".capnp":   {Language: "capnp", Kind: KindCode},
	".fbs":     {Language: "flatbuffers", Kind: KindCode},
	".avsc":    {Language: "avro", Kind: KindCode},
	".sql":     {Language: "sql", Kind: KindCode},

	// Build / IaC / config
	".nix":    {Language: "nix", Kind: KindCode},
	".bzl":    {Language: "starlark", Kind: KindCode, IndentSensitive: true},
	".bazel":  {Language: "starlark", Kind: KindCode, IndentSensitive: true},
	".cmake":  {Language: "cmake", Kind: KindCode},
	".tf":     {Language: "hcl", Kind: KindCode},
	".tfvars": {Language: "hcl", Kind: KindCode},
	".hcl":    {Language: "hcl", Kind: KindCode},
	".gradle": {Language: "gradle", Kind: KindCode},
	".xml":    {Language: "xml", Kind: KindCode},
	".json":   {Language: "json", Kind: KindCode},
	".jsonc":  {Language: "json", Kind: KindCode},
	".json5":  {Language: "json", Kind: KindCode},
	".yaml":   {Language: "yaml", Kind: KindCode, IndentSensitive: true},
	".yml":    {Language: "yaml", Kind: KindCode, IndentSensitive: true},
	".toml":   {Language: "toml", Kind: KindCode},
	".ini":    {Language: "ini", Kind: KindCode},
	".cfg":    {Language: "ini", Kind: KindCode},
	".conf":   {Language: "ini", Kind: KindCode},

	// Docs
	".md":   {Language: "markdown", Kind: KindDocs},
	".mdx":  {Language: "markdown", Kind: KindDocs},
	".txt":  {Language: "text", Kind: KindDocs},
	".rst":  {Language: "rst", Kind: KindDocs},
	".adoc": {Language: "asciidoc", Kind: KindDocs},
	".org":  {Language: "org", Kind: KindDocs},
	".tex":  {Language: "latex", Kind: KindDocs},
}

// ExactNameSpecs is the authoritative mapping from exact base filename to
// LanguageSpec. Safe .env templates live here because filepath.Ext returns
// ".example"/".sample"/".template", which are not in ExtensionSpecs.
var ExactNameSpecs = map[string]LanguageSpec{
	"Dockerfile":          {Language: "dockerfile", Kind: KindCode},
	"Containerfile":       {Language: "dockerfile", Kind: KindCode},
	"Makefile":            {Language: "makefile", Kind: KindCode, IndentSensitive: true},
	"GNUmakefile":         {Language: "makefile", Kind: KindCode, IndentSensitive: true},
	"Justfile":            {Language: "just", Kind: KindCode, IndentSensitive: true},
	"Taskfile.yml":        {Language: "yaml", Kind: KindCode, IndentSensitive: true},
	"Tiltfile":            {Language: "starlark", Kind: KindCode, IndentSensitive: true},
	"Vagrantfile":         {Language: "ruby", Kind: KindCode},
	"Caddyfile":           {Language: "caddyfile", Kind: KindCode},
	"Gemfile":             {Language: "ruby", Kind: KindCode},
	"Rakefile":            {Language: "ruby", Kind: KindCode},
	"Podfile":             {Language: "ruby", Kind: KindCode},
	"Jenkinsfile":         {Language: "groovy", Kind: KindCode},
	"CMakeLists.txt":      {Language: "cmake", Kind: KindCode},
	"meson.build":         {Language: "meson", Kind: KindCode},
	"BUILD":               {Language: "starlark", Kind: KindCode, IndentSensitive: true},
	"BUILD.bazel":         {Language: "starlark", Kind: KindCode, IndentSensitive: true},
	"WORKSPACE":           {Language: "starlark", Kind: KindCode, IndentSensitive: true},
	"go.mod":              {Language: "gomod", Kind: KindCode},
	"Cargo.toml":          {Language: "toml", Kind: KindCode},
	"pyproject.toml":      {Language: "toml", Kind: KindCode},
	"package.json":        {Language: "json", Kind: KindCode},
	"docker-compose.yml":  {Language: "yaml", Kind: KindCode, IndentSensitive: true},
	"docker-compose.yaml": {Language: "yaml", Kind: KindCode, IndentSensitive: true},
	".env.example":        {Language: "dotenv", Kind: KindCode},
	".env.sample":         {Language: "dotenv", Kind: KindCode},
	".env.template":       {Language: "dotenv", Kind: KindCode},
}

// AllowedExtensions is derived from ExtensionSpecs for O(1) FileKind lookups.
var AllowedExtensions = deriveKinds(ExtensionSpecs)

// AllowedExactNames is derived from ExactNameSpecs for O(1) FileKind lookups.
var AllowedExactNames = deriveKinds(ExactNameSpecs)

func deriveKinds(specs map[string]LanguageSpec) map[string]FileKind {
	out := make(map[string]FileKind, len(specs))
	for k, spec := range specs {
		out[k] = spec.Kind
	}
	return out
}

// LookupFileSpec returns the built-in LanguageSpec for a file's base name,
// checking exact names before lowercased extensions.
func LookupFileSpec(baseName string) (LanguageSpec, bool) {
	if spec, ok := ExactNameSpecs[baseName]; ok {
		return spec, true
	}
	ext := strings.ToLower(filepath.Ext(baseName))
	if ext != "" {
		if spec, ok := ExtensionSpecs[ext]; ok {
			return spec, true
		}
	}
	return LanguageSpec{}, false
}

// IsIndentSensitive reports whether the built-in registry marks baseName as
// belonging to an indentation-significant language.
func IsIndentSensitive(baseName string) bool {
	spec, ok := LookupFileSpec(baseName)
	return ok && spec.IndentSensitive
}

var canonicalLanguages = buildCanonicalLanguages()

var languageAliases = map[string]string{
	"adoc":          "asciidoc",
	"bash":          "shell",
	"c#":            "csharp",
	"c++":           "cpp",
	"clj":           "clojure",
	"cs":            "csharp",
	"cxx":           "cpp",
	"docker":        "dockerfile",
	"elisp":         "lisp",
	"erl":           "erlang",
	"ex":            "elixir",
	"exs":           "elixir",
	"f#":            "fsharp",
	"fish":          "shell",
	"fs":            "fsharp",
	"golang":        "go",
	"gql":           "graphql",
	"hs":            "haskell",
	"js":            "javascript",
	"jsx":           "javascript",
	"kt":            "kotlin",
	"make":          "makefile",
	"md":            "markdown",
	"ml":            "ocaml",
	"objective-c":   "objc",
	"objective-c++": "objcpp",
	"pl":            "perl",
	"proto":         "protobuf",
	"ps1":           "powershell",
	"pwsh":          "powershell",
	"py":            "python",
	"rb":            "ruby",
	"rs":            "rust",
	"sh":            "shell",
	"sol":           "solidity",
	"sv":            "systemverilog",
	"terraform":     "hcl",
	"tex":           "latex",
	"tf":            "hcl",
	"ts":            "typescript",
	"tsx":           "typescript",
	"yml":           "yaml",
	"zsh":           "shell",
}

func buildCanonicalLanguages() map[string]struct{} {
	langs := make(map[string]struct{}, len(ExtensionSpecs))
	for _, spec := range ExtensionSpecs {
		langs[spec.Language] = struct{}{}
	}
	for _, spec := range ExactNameSpecs {
		langs[spec.Language] = struct{}{}
	}
	return langs
}

// NormalizeLanguage resolves a language name or common alias (e.g. "ts" ->
// "typescript", "py" -> "python") to its canonical registry name. An empty
// string returns ("", true).
func NormalizeLanguage(lang string) (string, bool) {
	norm := strings.ToLower(strings.TrimSpace(lang))
	if norm == "" {
		return "", true
	}
	if _, ok := canonicalLanguages[norm]; ok {
		return norm, true
	}
	if canonical, ok := languageAliases[norm]; ok {
		return canonical, true
	}
	return "", false
}

// MatchesLanguage reports whether baseName belongs to canonicalLang (as
// returned by NormalizeLanguage). An empty canonicalLang matches everything.
func MatchesLanguage(baseName, canonicalLang string) bool {
	if canonicalLang == "" {
		return true
	}
	spec, ok := LookupFileSpec(baseName)
	return ok && spec.Language == canonicalLang
}
