package outline

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func symbolRanges(res Result) map[string][2]int {
	out := make(map[string][2]int, len(res.Symbols))
	for _, s := range res.Symbols {
		out[s.Name] = [2]int{s.StartLine, s.EndLine}
	}
	return out
}

func TestHeuristicExtractor_BracesInsideCommentsAndStringsDoNotBreakScopes(t *testing.T) {
	src := strings.Join([]string{
		"/* header comment with { unbalanced",
		"   brace spanning lines */",
		"public class Billing {",
		"    String tpl = \"{{ not a scope\";",
		"    char c = '\\'';",
		"    void charge() {",
		"        // } stray brace in comment",
		"        log(\"}\");",
		"    }",
		"}",
		"class Tax { }",
	}, "\n") + "\n"

	res, err := Extract("Billing.java", []byte(src))
	require.NoError(t, err)

	got := symbolRanges(res)
	assert.Equal(t, [2]int{3, 10}, got["Billing"])
	assert.Equal(t, [2]int{6, 9}, got["charge"])
	assert.Equal(t, 11, got["Tax"][0])
}

func TestHeuristicExtractor_PythonNestedScopesCloseOnDedent(t *testing.T) {
	src := strings.Join([]string{
		"class Repo:",
		"    \"\"\"Docstring mentioning def fake(): and class Fake:",
		"    spanning lines.\"\"\"",
		"",
		"    def load(self):",
		"        return 1",
		"",
		"    def save(self):",
		"        return 2",
		"",
		"def helper():",
		"    pass",
	}, "\n") + "\n"

	res, err := Extract("repo.py", []byte(src))
	require.NoError(t, err)

	got := symbolRanges(res)
	assert.NotContains(t, got, "fake")
	assert.NotContains(t, got, "Fake")
	assert.Equal(t, [2]int{1, 9}, got["Repo"])
	assert.Equal(t, [2]int{5, 6}, got["load"])
	assert.Equal(t, [2]int{8, 9}, got["save"])
	assert.Equal(t, [2]int{11, 12}, got["helper"])
}

func TestHeuristicExtractor_RubyMethodsEndedByKeyword(t *testing.T) {
	src := "class Order\n  def total\n    items.sum\n  end\n\n  def one_liner; 1 end\nend\n"

	res, err := Extract("order.rb", []byte(src))
	require.NoError(t, err)

	got := symbolRanges(res)
	assert.Equal(t, [2]int{1, 7}, got["Order"])
	assert.Equal(t, [2]int{2, 4}, got["total"])
}

func TestHeuristicExtractor_SQLFunctionBodyWithDollarQuotingIsOneSymbol(t *testing.T) {
	src := strings.Join([]string{
		"-- migration 001",
		"CREATE FUNCTION audit() RETURNS trigger AS $$",
		"BEGIN",
		"  INSERT INTO log VALUES (1);",
		"  RETURN NEW;",
		"END;",
		"$$ LANGUAGE plpgsql;",
		"",
		"CREATE TABLE users (id int);",
	}, "\n") + "\n"

	res, err := Extract("001.sql", []byte(src))
	require.NoError(t, err)
	require.NotEmpty(t, res.Symbols)

	for _, s := range res.Symbols {
		if s.Name == "audit" {
			assert.Equal(t, 2, s.StartLine)
			assert.GreaterOrEqual(t, s.EndLine, 6, "dollar-quoted body must not end at the first semicolon")
			return
		}
	}
	t.Fatalf("audit function not found in %+v", res.Symbols)
}

func TestHeuristicExtractor_VeryLongSignatureIsAbbreviated(t *testing.T) {
	params := strings.Repeat("int argument, ", 30)
	src := "void process(" + params + "int last) {\n}\n"

	res, err := Extract("long.c", []byte(src))
	require.NoError(t, err)
	require.NotEmpty(t, res.Symbols)

	sig := res.Symbols[0].Signature
	assert.LessOrEqual(t, len(sig), 200)
	assert.True(t, strings.HasSuffix(sig, "..."), "signature=%q", sig)
}

func TestHeuristicExtractor_WhitespaceOnlyFileHasNoSymbols(t *testing.T) {
	res, err := Extract("blank.java", []byte("\n"))
	require.NoError(t, err)
	assert.Empty(t, res.Symbols)
}

func TestCleanSignature_TrimsBraceAndWhitespace(t *testing.T) {
	assert.Equal(t, "func main()", cleanSignature("  func main()  {  "))
	assert.Equal(t, "", cleanSignature("   "))
}

func TestHeuristicExtractor_LineCommentsHideFakeDeclarations(t *testing.T) {
	tests := []struct {
		name      string
		path      string
		src       string
		wantNames []string
		notNames  []string
	}{
		{
			name:      "python hash comment mentioning a def",
			path:      "svc.py",
			src:       "# def commented_out(): pass\ndef real():  # class Trailing:\n    pass\n",
			wantNames: []string{"real"},
			notNames:  []string{"commented_out", "Trailing"},
		},
		{
			name:      "lua double-dash comment mentioning a function",
			path:      "mod.lua",
			src:       "-- function disabled() end\nfunction active()\nend\n",
			wantNames: []string{"active"},
			notNames:  []string{"disabled"},
		},
		{
			name:      "python triple-quoted string closed on the same line",
			path:      "doc.py",
			src:       "x = \"\"\"def inside_string(): pass\"\"\"\ndef outside():\n    pass\n",
			wantNames: []string{"outside"},
			notNames:  []string{"inside_string"},
		},
		{
			name:      "string with escaped quote does not leak following braces",
			path:      "Q.java",
			src:       "class Q {\n    String s = \"a \\\" { b\";\n    void m() {}\n}\nclass After {}\n",
			wantNames: []string{"Q", "m", "After"},
		},
		{
			name:      "block comment closing on the same line as code",
			path:      "B.java",
			src:       "/* start\n end */ class B {\n    void m() {}\n}\n",
			wantNames: []string{"B", "m"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := Extract(tt.path, []byte(tt.src))
			require.NoError(t, err)
			got := symbolRanges(res)
			for _, n := range tt.wantNames {
				assert.Contains(t, got, n)
			}
			for _, n := range tt.notNames {
				assert.NotContains(t, got, n)
			}
		})
	}
}

func TestMaskCommentsAndStrings_PreservesOffsetsWhileHidingNonCode(t *testing.T) {
	tests := []struct {
		name     string
		lang     string
		in       []string
		wantCode []string
	}{
		{"shell hash comment", "shell", []string{"run # def x"}, []string{"run"}},
		{"sql dash comment", "sql", []string{"select 1 -- drop"}, []string{"select 1"}},
		{"block comment spanning lines", "c", []string{"a /* x", "y */ b"}, []string{"a", "b"}},
		{"python triple quote spanning lines", "python", []string{"s = '''ab", "cd''' + 1"}, []string{"s =", "+ 1"}},
		{"escaped quote inside string", "c", []string{`x = "a\"b" + 1`}, []string{"x =        + 1"}},
		{"backtick string ignores backslash", "go", []string{"x = `a\\` + 1"}, []string{"x =      + 1"}},
		{"CRLF is stripped from the masked line", "c", []string{"int a;\r"}, []string{"int a;"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := maskCommentsAndStrings(tt.in, tt.lang)
			require.Len(t, got, len(tt.in))
			for i := range got {
				assert.Equal(t, len(strings.TrimSuffix(tt.in[i], "\r")), len(got[i]), "masking must keep byte offsets")
				assert.Equal(t, strings.Join(strings.Fields(tt.wantCode[i]), " "), strings.Join(strings.Fields(got[i]), " "))
			}
		})
	}
}
