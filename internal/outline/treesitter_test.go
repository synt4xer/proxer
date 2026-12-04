package outline

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTreeSitterAllGrammars(t *testing.T) {
	cases := []struct {
		name     string
		path     string
		lang     string
		src      string
		expected []string
	}{
		{
			name: "TypeScript",
			path: "auth.ts",
			lang: "typescript",
			src: `export interface Token { id: string; }
export type UserID = string;
export enum Role { Admin, User }
export class AuthService {
  async login(user: string): Promise<boolean> { return true; }
}
export const helper = (x: number) => x + 1;
export function standalone() { return 1; }
`,
			expected: []string{"Token", "UserID", "Role", "AuthService", "AuthService.login", "helper", "standalone"},
		},
		{
			name: "TSX",
			path: "Button.tsx",
			lang: "typescript",
			src: `export interface ButtonProps { label: string; }
export function Button(props: ButtonProps) {
  return <button>{props.label}</button>;
}
`,
			expected: []string{"ButtonProps", "Button"},
		},
		{
			name: "JavaScript",
			path: "app.js",
			lang: "javascript",
			src: `class Router {
  dispatch(req) { return req; }
}
const middleware = function(req) { return req; };
function startServer() { return new Router(); }
`,
			expected: []string{"Router", "Router.dispatch", "middleware", "startServer"},
		},
		{
			name: "Python",
			path: "auth.py",
			lang: "python",
			src: `class AuthService:
    async def login(self, user):
        return True

def standalone():
    return 1
`,
			expected: []string{"AuthService", "AuthService.login", "standalone"},
		},
		{
			name: "Rust",
			path: "token.rs",
			lang: "rust",
			src: `pub mod inner {
    pub struct Token { pub raw: String }
    pub enum Kind { Bearer }
    pub trait Check { fn ok(&self) -> bool; }
    impl Token {
        pub fn validate(&self) -> bool { true }
    }
    pub fn top() {}
}
`,
			expected: []string{"inner", "inner.Token", "inner.Kind", "inner.Check", "inner.Token", "inner.Token.validate", "inner.top"},
		},
		{
			name: "Cpp",
			path: "auth.cpp",
			lang: "cpp",
			src: `namespace auth {
class Verifier {
    bool check(int x) { return x > 0; }
};
int* alloc_ptr() { return nullptr; }
}
void Verifier::run() {}
`,
			expected: []string{"auth", "auth.Verifier", "auth.Verifier.check", "auth.alloc_ptr", "run"},
		},
		{
			name: "Java",
			path: "Auth.java",
			lang: "java",
			src: `public interface Guard { boolean check(); }
public enum Mode { Strict }
public class Auth {
    public Auth() {}
    public boolean verify(String token) { return token != null; }
}
`,
			expected: []string{"Guard", "Guard.check", "Mode", "Auth", "Auth.Auth", "Auth.verify"},
		},
		{
			name: "Ruby",
			path: "auth.rb",
			lang: "ruby",
			src: `module Auth
  class Service
    def login(user)
      true
    end
    def self.ping
      true
    end
  end
end
`,
			expected: []string{"Auth", "Auth.Service", "Auth.Service.login", "Auth.Service.ping"},
		},
		{
			name: "PHP",
			path: "auth.php",
			lang: "php",
			src: `<?php
interface Authenticatable { public function id(); }
trait Logger { public function log() {} }
class AuthService {
    public function login($user) { return true; }
}
function helper() { return 1; }
`,
			expected: []string{"Authenticatable", "Authenticatable.id", "Logger", "Logger.log", "AuthService", "AuthService.login", "helper"},
		},
		{
			name: "CSharp",
			path: "Auth.cs",
			lang: "csharp",
			src: `namespace Demo {
    public interface IAuth { }
    public struct Claim { }
    public class Auth {
        public bool Verify(string token) { return true; }
    }
}
`,
			expected: []string{"Demo", "Demo.IAuth", "Demo.Claim", "Demo.Auth", "Demo.Auth.Verify"},
		},
		{
			name: "Bash",
			path: "build.sh",
			lang: "shell",
			src: `build_all() {
  echo "ok"
}
function deploy() {
  echo "deploy"
}
`,
			expected: []string{"build_all", "deploy"},
		},
		{
			name: "Kotlin",
			path: "Auth.kt",
			lang: "kotlin",
			src: `object Config {
    fun load() {}
}
class AuthService {
    fun login(user: String): Boolean = true
}
fun topLevel() {}
`,
			expected: []string{"Config", "Config.load", "AuthService", "AuthService.login", "topLevel"},
		},
		{
			name: "Swift",
			path: "Auth.swift",
			lang: "swift",
			src: `protocol Authenticatable {}
class AuthService {
    func login(user: String) -> Bool { return true }
}
func topLevel() {}
`,
			expected: []string{"Authenticatable", "AuthService", "AuthService.login", "topLevel"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Extract(tc.path, []byte(tc.src))
			require.NoError(t, err)
			assert.Equal(t, tc.lang, res.Language)
			assert.Equal(t, EngineTreeSitter, res.Engine)
			assert.False(t, res.Approximate)
			assert.False(t, res.PartialParse)

			var got []string
			for _, s := range res.Symbols {
				got = append(got, s.QualifiedName)
				assert.GreaterOrEqual(t, s.EndLine, s.StartLine)
				assert.GreaterOrEqual(t, s.NameLine, 1)
				assert.GreaterOrEqual(t, s.NameColumn, 1)
				assert.NotEmpty(t, s.Signature)
			}
			assert.Equal(t, tc.expected, got)
		})
	}
}

func TestTreeSitterErrorRecoveryAndEdgeCases(t *testing.T) {
	t.Run("PartialParseOnBrokenSyntax", func(t *testing.T) {
		brokenTS := `export function validOne() { return 1; }
export function broken( {
export function validTwo() { return 2; }
`
		res, err := Extract("broken.ts", []byte(brokenTS))
		require.NoError(t, err)
		assert.Equal(t, EngineTreeSitter, res.Engine)
		assert.False(t, res.Approximate)
		assert.True(t, res.PartialParse)
		require.NotEmpty(t, res.Symbols)
	})

	t.Run("EmptyContent", func(t *testing.T) {
		res, err := Extract("empty.ts", nil)
		require.NoError(t, err)
		assert.Equal(t, EngineTreeSitter, res.Engine)
		assert.False(t, res.PartialParse)
		assert.Empty(t, res.Symbols)
	})

	t.Run("ExcludedLanguagesFallbackToHeuristic", func(t *testing.T) {
		for _, path := range []string{"main.c", "Main.scala", "schema.sql"} {
			res, err := Extract(path, []byte("int main() { return 0; }\n"))
			require.NoError(t, err)
			assert.Equal(t, EngineHeuristic, res.Engine, "expected heuristic fallback for %s", path)
			assert.True(t, res.Approximate)
		}
	})

	t.Run("JSNonFunctionConstIgnored", func(t *testing.T) {
		res, err := Extract("vars.js", []byte("const limit = 42;\nconst fn = () => 1;\n"))
		require.NoError(t, err)
		require.Len(t, res.Symbols, 1)
		assert.Equal(t, "fn", res.Symbols[0].Name)
	})
}
