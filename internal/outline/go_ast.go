package outline

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"strings"
)

type goExtractor struct{}

func (goExtractor) Extract(path string, content []byte) (Result, error) {
	fset := token.NewFileSet()
	file, parseErr := parser.ParseFile(fset, path, content, parser.SkipObjectResolution)
	res := Result{
		Language:     "go",
		Engine:       EngineGoAST,
		Approximate:  false,
		PartialParse: parseErr != nil,
		Symbols:      []Symbol{},
	}
	if file == nil {
		return res, nil
	}

	lines := strings.Split(string(content), "\n")

	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name == nil {
				continue
			}
			kind := "func"
			qname := d.Name.Name
			if d.Recv != nil && len(d.Recv.List) > 0 {
				kind = "method"
				if recv := receiverTypeName(d.Recv.List[0].Type); recv != "" {
					qname = recv + "." + d.Name.Name
				}
			}
			startPos := fset.Position(d.Pos())
			endPos := fset.Position(d.End())
			namePos := fset.Position(d.Name.Pos())
			res.Symbols = append(res.Symbols, Symbol{
				Name:          d.Name.Name,
				QualifiedName: qname,
				Kind:          kind,
				Signature:     goFuncSignature(fset, d),
				StartLine:     startPos.Line,
				EndLine:       endPos.Line,
				NameLine:      namePos.Line,
				NameColumn:    lineUTF16Column(lines, namePos),
			})

		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}
			singleSpec := len(d.Specs) == 1 && !d.Lparen.IsValid()
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if s.Name == nil {
						continue
					}
					kind := "type"
					switch s.Type.(type) {
					case *ast.StructType:
						kind = "struct"
					case *ast.InterfaceType:
						kind = "interface"
					}
					spanStart := fset.Position(s.Pos()).Line
					if singleSpec {
						spanStart = fset.Position(d.Pos()).Line
					}
					spanEnd := fset.Position(s.End()).Line
					namePos := fset.Position(s.Name.Pos())
					res.Symbols = append(res.Symbols, Symbol{
						Name:          s.Name.Name,
						QualifiedName: s.Name.Name,
						Kind:          kind,
						Signature:     "type " + s.Name.Name + " " + kindLabel(kind),
						StartLine:     spanStart,
						EndLine:       spanEnd,
						NameLine:      namePos.Line,
						NameColumn:    lineUTF16Column(lines, namePos),
					})

				case *ast.ValueSpec:
					declKind := "var"
					if d.Tok == token.CONST {
						declKind = "const"
					}
					spanStart := fset.Position(s.Pos()).Line
					if singleSpec {
						spanStart = fset.Position(d.Pos()).Line
					}
					spanEnd := fset.Position(s.End()).Line
					for _, ident := range s.Names {
						if ident == nil || ident.Name == "_" {
							continue
						}
						namePos := fset.Position(ident.Pos())
						res.Symbols = append(res.Symbols, Symbol{
							Name:          ident.Name,
							QualifiedName: ident.Name,
							Kind:          declKind,
							Signature:     declKind + " " + ident.Name,
							StartLine:     spanStart,
							EndLine:       spanEnd,
							NameLine:      namePos.Line,
							NameColumn:    lineUTF16Column(lines, namePos),
						})
					}
				}
			}
		}
	}

	return res, nil
}

func lineUTF16Column(lines []string, pos token.Position) int {
	if pos.Line < 1 || pos.Line > len(lines) {
		return 1
	}
	return utf16Column(lines[pos.Line-1], pos.Column-1)
}

func receiverTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return receiverTypeName(t.X)
	case *ast.IndexExpr:
		return receiverTypeName(t.X)
	case *ast.IndexListExpr:
		return receiverTypeName(t.X)
	case *ast.Ident:
		return t.Name
	default:
		return ""
	}
}

func kindLabel(kind string) string {
	if kind == "type" {
		return "definition"
	}
	return kind
}

func goFuncSignature(fset *token.FileSet, fn *ast.FuncDecl) string {
	cp := *fn
	cp.Body = nil
	cp.Doc = nil
	var buf bytes.Buffer
	if err := printer.Fprint(&buf, fset, &cp); err != nil {
		return "func " + fn.Name.Name
	}
	sig := strings.Join(strings.Fields(buf.String()), " ")
	if len(sig) > 200 {
		sig = sig[:197] + "..."
	}
	return sig
}
