package outline

import (
	"fmt"
	"strings"
	"testing"
)

func make1000LineGo() []byte {
	var sb strings.Builder
	sb.WriteString("package bench\n\n")
	for i := 0; i < 250; i++ {
		fmt.Fprintf(&sb, "func Fn%03d(x int) int {\n\t// comment\n\treturn x + %d\n}\n", i, i)
	}
	return []byte(sb.String())
}

func make1000LineTS() []byte {
	var sb strings.Builder
	sb.WriteString("export class Service {\n")
	for i := 0; i < 250; i++ {
		fmt.Fprintf(&sb, "  async method%03d(x: number): Promise<number> {\n    // comment\n    return x + %d;\n  }\n", i, i)
	}
	sb.WriteString("}\n")
	return []byte(sb.String())
}

func make1000LinePython() []byte {
	var sb strings.Builder
	sb.WriteString("class Service:\n")
	for i := 0; i < 250; i++ {
		fmt.Fprintf(&sb, "    def method_%03d(self, x):\n        # comment\n        return x + %d\n\n", i, i)
	}
	return []byte(sb.String())
}

func BenchmarkOutlineGo1000Lines(b *testing.B) {
	data := make1000LineGo()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Extract("bench.go", data); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkOutlineTS1000Lines(b *testing.B) {
	data := make1000LineTS()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Extract("bench.ts", data); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkOutlinePython1000Lines(b *testing.B) {
	data := make1000LinePython()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Extract("bench.py", data); err != nil {
			b.Fatal(err)
		}
	}
}
