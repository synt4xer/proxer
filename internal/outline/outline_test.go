package outline

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGoExtractor(t *testing.T) {
	src := `package demo

import "fmt"

const Version = "1.0"

var (
	DefaultPort = 8080
	_           = 0
)

type Server struct {
	Port int
}

type Runner interface {
	Run() error
}

type ID string

// comment with brace {
func NewServer(port int) *Server {
	s := "{ not a func }"
	_ = fmt.Sprintf("%s", s)
	return &Server{Port: port}
}

func (s *Server) Start() error {
	return nil
}

/* café */ func Greet() {}
`
	res, err := Extract("server.go", []byte(src))
	require.NoError(t, err)
	assert.Equal(t, "go", res.Language)
	assert.Equal(t, EngineGoAST, res.Engine)
	assert.False(t, res.Approximate)
	assert.False(t, res.PartialParse)

	byName := make(map[string]Symbol)
	for _, sym := range res.Symbols {
		byName[sym.QualifiedName] = sym
	}

	assert.Equal(t, "const", byName["Version"].Kind)
	assert.Equal(t, "var", byName["DefaultPort"].Kind)
	assert.NotContains(t, byName, "_")
	assert.Equal(t, "struct", byName["Server"].Kind)
	assert.Equal(t, "interface", byName["Runner"].Kind)
	assert.Equal(t, "type", byName["ID"].Kind)

	ns := byName["NewServer"]
	assert.Equal(t, "func", ns.Kind)
	assert.Equal(t, 23, ns.StartLine)
	assert.Equal(t, 27, ns.EndLine)
	assert.Equal(t, 23, ns.NameLine)
	assert.Equal(t, 6, ns.NameColumn)

	st := byName["Server.Start"]
	assert.Equal(t, "method", st.Kind)
	assert.Equal(t, "Start", st.Name)
	assert.Equal(t, 29, st.StartLine)
	assert.Equal(t, 31, st.EndLine)

	gr := byName["Greet"]
	assert.Equal(t, 33, gr.NameLine)
	assert.Equal(t, 17, gr.NameColumn) // after "/* café */ func " (16 UTF-16 units)
}

func TestGoExtractorGenericsAndSevereError(t *testing.T) {
	src := `package gen

type Box[T any, U comparable] struct {
	V T
}

func (b *Box[T, U]) Get() T {
	return b.V
}
`
	res, err := Extract("box.go", []byte(src))
	require.NoError(t, err)
	assert.False(t, res.PartialParse)
	require.Len(t, res.Symbols, 2)
	assert.Equal(t, "Box.Get", res.Symbols[1].QualifiedName)

	// Unparseable file without package decl
	res2, err := Extract("bad.go", []byte("not valid go at all"))
	require.NoError(t, err)
	assert.True(t, res2.PartialParse)
	assert.Empty(t, res2.Symbols)
}

func TestGoExtractorPartialParse(t *testing.T) {
	src := `package broken

func Valid() int {
	return 1
}

func Broken( {
`
	res, err := Extract("broken.go", []byte(src))
	require.NoError(t, err)
	assert.Equal(t, EngineGoAST, res.Engine)
	assert.True(t, res.PartialParse)
	require.NotEmpty(t, res.Symbols)
	assert.Equal(t, "Valid", res.Symbols[0].Name)
}

func TestMarkdownExtractor(t *testing.T) {
	src := "Main\n====\n\nIntro\n\n## Setup ##\n\n~~~\n# Fake Heading\n~~~\n\nSetext Section\n--------------\n\nBody\n"
	res, err := Extract("README.md", []byte(src))
	require.NoError(t, err)
	assert.Equal(t, "markdown", res.Language)
	assert.Equal(t, EngineStructured, res.Engine)
	assert.False(t, res.Approximate)
	require.Len(t, res.Symbols, 3)

	assert.Equal(t, "Main", res.Symbols[0].QualifiedName)
	assert.Equal(t, 1, res.Symbols[0].StartLine)
	assert.Equal(t, 15, res.Symbols[0].EndLine)

	assert.Equal(t, "Main > Setup", res.Symbols[1].QualifiedName)
	assert.Equal(t, 6, res.Symbols[1].StartLine)
	assert.Equal(t, 11, res.Symbols[1].EndLine)

	assert.Equal(t, "Main > Setext Section", res.Symbols[2].QualifiedName)
	assert.Equal(t, 12, res.Symbols[2].StartLine)
	assert.Equal(t, 15, res.Symbols[2].EndLine)

	emptyRes, err := Extract("empty.md", nil)
	require.NoError(t, err)
	assert.Empty(t, emptyRes.Symbols)
}

func TestJSONExtractor(t *testing.T) {
	src := `{
  "name": "proxer",
  "enabled": true,
  "disabled": false,
  "extra": null,
  "count": -12.34e+5,
  "escaped": "a\"b\u0020é",
  "emptyObj": {},
  "emptyArr": [],
  "scripts": {
    "build": "go build",
    "test": "go test"
  },
  "tags": ["a", "b"]
}
`
	res, err := Extract("package.json", []byte(src))
	require.NoError(t, err)
	assert.Equal(t, "json", res.Language)
	assert.Equal(t, EngineStructured, res.Engine)
	assert.False(t, res.Approximate)
	assert.False(t, res.PartialParse)

	byQName := make(map[string]Symbol)
	for _, sym := range res.Symbols {
		byQName[sym.QualifiedName] = sym
	}
	assert.Equal(t, 2, byQName["name"].StartLine)
	assert.Equal(t, 4, byQName["name"].NameColumn)
	assert.Equal(t, 10, byQName["scripts"].StartLine)
	assert.Equal(t, 13, byQName["scripts"].EndLine)
	assert.Equal(t, 11, byQName["scripts.build"].StartLine)
	assert.Equal(t, 14, byQName["tags"].StartLine)

	// Broken JSON triggers partial_parse
	for _, bad := range []string{
		`{"ok": 1, "bad": `,
		`{"ok": 1} trailing`,
		`{"a": [1, 2`,
		`{"a": 1.e}`,
		`{"a": "unterminated`,
	} {
		brokenRes, err := Extract("broken.json", []byte(bad))
		require.NoError(t, err)
		assert.True(t, brokenRes.PartialParse, "expected partial_parse for %q", bad)
	}

	emptyRes, err := Extract("empty.json", nil)
	require.NoError(t, err)
	assert.Empty(t, emptyRes.Symbols)
}

func TestHeuristicPolyglotLanguages(t *testing.T) {
	cases := []struct {
		name     string
		path     string
		src      string
		expected []string
	}{
		{
			name: "TypeScript",
			path: "auth.ts",
			src: `// function fakeInComment() {}
export interface Token {
  id: string;
}
export class AuthService {
  async login(user: string): Promise<boolean> {
    const s = "class FakeInString {}";
    return true;
  }
}
export const helper = (x: number) => {
  return x + 1;
};
`,
			expected: []string{"Token", "AuthService", "AuthService.login", "helper"},
		},
		{
			name: "Python",
			path: "auth.py",
			src: `"""
def fake_in_docstring():
    pass
"""
class AuthService:
    async def login(self, user):
        # def fake_in_comment():
        return True

def standalone():
    return 1
`,
			expected: []string{"AuthService", "AuthService.login", "standalone"},
		},
		{
			name: "Rust",
			path: "token.rs",
			src: `pub struct Token {
    pub raw: String,
}
impl Token {
    pub fn validate(&self) -> bool {
        true
    }
}
`,
			expected: []string{"Token", "Token", "Token.validate"},
		},
		{
			name: "Java",
			path: "Auth.java",
			src: `public class Auth {
    public boolean verify(String token) {
        return token != null;
    }
}
`,
			expected: []string{"Auth", "Auth.verify"},
		},
		{
			name: "CSharp",
			path: "Auth.cs",
			src: `public class Auth
{
    public bool Verify(string token)
    {
        return true;
    }
}
`,
			expected: []string{"Auth", "Auth.Verify"},
		},
		{
			name: "Cpp",
			path: "auth.cpp",
			src: `namespace auth {
class Verifier {
    bool check(int x) {
        return x > 0;
    }
};
}
`,
			expected: []string{"auth", "auth.Verifier", "auth.Verifier.check"},
		},
		{
			name: "Ruby",
			path: "auth.rb",
			src: `module Auth
  class Service
    def login(user)
      true
    end
  end
end
`,
			expected: []string{"Auth", "Auth.Service", "Auth.Service.login"},
		},
		{
			name: "SQL",
			path: "schema.sql",
			src: `-- CREATE TABLE fake_comment (id int);
CREATE TABLE IF NOT EXISTS users (
    id INT PRIMARY KEY
);
CREATE OR REPLACE FUNCTION get_user() RETURNS INT AS $$
BEGIN
    RETURN 1;
END;
$$ LANGUAGE plpgsql;
`,
			expected: []string{"users", "get_user"},
		},
		{
			name: "HCL",
			path: "main.tf",
			src: `resource "aws_s3_bucket" "logs" {
  bucket = "my-logs"
}
`,
			expected: []string{"logs"},
		},
		{
			name: "Shell",
			path: "build.sh",
			src: `build_all() {
  echo "ok"
}
`,
			expected: []string{"build_all"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := (heuristicExtractor{language: DetectLanguage(tc.path)}).Extract(tc.path, []byte(tc.src))
			require.NoError(t, err)
			assert.Equal(t, EngineHeuristic, res.Engine)
			assert.True(t, res.Approximate)
			var got []string
			for _, s := range res.Symbols {
				got = append(got, s.QualifiedName)
				assert.GreaterOrEqual(t, s.EndLine, s.StartLine)
				assert.GreaterOrEqual(t, s.NameLine, 1)
				assert.GreaterOrEqual(t, s.NameColumn, 1)
			}
			assert.Equal(t, tc.expected, got)
		})
	}
}

func TestDetectLanguageAndEmpty(t *testing.T) {
	assert.Equal(t, "go", DetectLanguage("a/b/c.go"))
	assert.Equal(t, "unknown", DetectLanguage("README"))
	assert.Equal(t, "xyz", DetectLanguage("file.xyz"))

	res, err := Extract("empty.txt", nil)
	require.NoError(t, err)
	assert.Empty(t, res.Symbols)
}

func TestHeuristicEdgeCases(t *testing.T) {
	src := `/*
function fakeMultiLine() {}
*/
class Box {
	void single() { return "a\"b"; }
	void check() {
		if (true) {
			return;
		}
	}
}
`
	res, err := Extract("box.cpp", []byte(src))
	require.NoError(t, err)
	require.Len(t, res.Symbols, 3)
	assert.Equal(t, "Box", res.Symbols[0].QualifiedName)
	assert.Equal(t, "Box.single", res.Symbols[1].QualifiedName)
	assert.Equal(t, 5, res.Symbols[1].EndLine)
	assert.Equal(t, "Box.check", res.Symbols[2].QualifiedName)

	pyTabs := "def first():\n\tx = 1\ndef second():\n\ty = 2\n"
	pyRes, err := Extract("tabs.py", []byte(pyTabs))
	require.NoError(t, err)
	require.Len(t, pyRes.Symbols, 2)
	assert.Equal(t, 2, pyRes.Symbols[0].EndLine)
	assert.Equal(t, 4, pyRes.Symbols[1].EndLine)
}
