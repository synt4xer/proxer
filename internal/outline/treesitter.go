package outline

import (
	"path/filepath"
	"strings"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/bash"
	"github.com/odvcencio/gotreesitter/grammars/c_sharp"
	"github.com/odvcencio/gotreesitter/grammars/cpp"
	"github.com/odvcencio/gotreesitter/grammars/java"
	"github.com/odvcencio/gotreesitter/grammars/javascript"
	"github.com/odvcencio/gotreesitter/grammars/kotlin"
	"github.com/odvcencio/gotreesitter/grammars/php"
	"github.com/odvcencio/gotreesitter/grammars/python"
	"github.com/odvcencio/gotreesitter/grammars/ruby"
	"github.com/odvcencio/gotreesitter/grammars/rust"
	"github.com/odvcencio/gotreesitter/grammars/swift"
	"github.com/odvcencio/gotreesitter/grammars/tsx"
	"github.com/odvcencio/gotreesitter/grammars/typescript"
)

type treeSitterExtractor struct {
	language string
	grammar  *gotreesitter.Language
}

func treeSitterLanguage(path, lang string) (*gotreesitter.Language, bool) {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".tsx" {
		return tsx.Language(), true
	}
	switch lang {
	case "typescript":
		return typescript.Language(), true
	case "javascript":
		return javascript.Language(), true
	case "python":
		return python.Language(), true
	case "rust":
		return rust.Language(), true
	case "cpp":
		return cpp.Language(), true
	case "java":
		return java.Language(), true
	case "ruby":
		return ruby.Language(), true
	case "php":
		return php.Language(), true
	case "csharp":
		return c_sharp.Language(), true
	case "shell":
		return bash.Language(), true
	case "kotlin":
		return kotlin.Language(), true
	case "swift":
		return swift.Language(), true
	default:
		return nil, false
	}
}

func (e treeSitterExtractor) Extract(path string, content []byte) (Result, error) {
	res := Result{
		Language: e.language,
		Engine:   EngineTreeSitter,
		Symbols:  []Symbol{},
	}
	if len(content) == 0 || e.grammar == nil {
		return res, nil
	}

	parser := gotreesitter.NewParser(e.grammar)
	tree, err := parser.Parse(content)
	if err != nil {
		return res, err
	}
	defer tree.Release()

	root := tree.RootNode()
	if root == nil {
		return res, nil
	}
	res.PartialParse = root.HasError()

	lines := strings.Split(string(content), "\n")
	w := &tsWalker{
		lang:    e.grammar,
		src:     content,
		lines:   lines,
		symbols: &res.Symbols,
	}
	w.walk(root, nil)
	return res, nil
}

type tsWalker struct {
	lang    *gotreesitter.Language
	src     []byte
	lines   []string
	symbols *[]Symbol
}

func (w *tsWalker) walk(n *gotreesitter.Node, scope []string) {
	if n == nil {
		return
	}

	nodeType := n.Type(w.lang)
	if sym, nextScope, ok := w.extractNode(n, nodeType, scope); ok {
		*w.symbols = append(*w.symbols, sym)
		for i := 0; i < n.NamedChildCount(); i++ {
			w.walk(n.NamedChild(i), nextScope)
		}
		return
	}

	for i := 0; i < n.NamedChildCount(); i++ {
		w.walk(n.NamedChild(i), scope)
	}
}

func (w *tsWalker) extractNode(n *gotreesitter.Node, nodeType string, scope []string) (Symbol, []string, bool) {
	var kind string
	var isContainer bool
	var nameNode *gotreesitter.Node

	switch nodeType {
	case "class_declaration", "abstract_class_declaration", "class_definition",
		"class_specifier", "class":
		kind = "class"
		isContainer = true
		nameNode = w.findNameNode(n)
	case "struct_item", "struct_declaration", "struct_specifier":
		kind = "struct"
		isContainer = true
		nameNode = w.findNameNode(n)
	case "interface_declaration":
		kind = "interface"
		isContainer = true
		nameNode = w.findNameNode(n)
	case "trait_item", "trait_declaration":
		kind = "trait"
		isContainer = true
		nameNode = w.findNameNode(n)
	case "protocol_declaration":
		kind = "protocol"
		isContainer = true
		nameNode = w.findNameNode(n)
	case "enum_declaration", "enum_item", "enum_specifier":
		kind = "enum"
		isContainer = true
		nameNode = w.findNameNode(n)
	case "module":
		kind = "module"
		isContainer = true
		nameNode = w.findNameNode(n)
	case "mod_item":
		kind = "module"
		isContainer = true
		nameNode = w.findNameNode(n)
	case "namespace_declaration", "file_scoped_namespace_declaration", "namespace_definition":
		kind = "namespace"
		isContainer = true
		nameNode = w.findNameNode(n)
	case "object_declaration":
		kind = "object"
		isContainer = true
		nameNode = w.findNameNode(n)
	case "impl_item":
		kind = "impl"
		isContainer = true
		nameNode = n.ChildByFieldName("type", w.lang)
	case "type_alias_declaration", "type_item":
		kind = "type"
		nameNode = w.findNameNode(n)
	case "function_declaration", "generator_function_declaration", "function_definition",
		"function_item", "method_definition", "method_declaration",
		"constructor_declaration", "method", "singleton_method":
		if len(scope) > 0 && (nodeType == "method_definition" || nodeType == "method_declaration" ||
			nodeType == "constructor_declaration" || nodeType == "method" ||
			nodeType == "singleton_method" || nodeType == "function_definition" ||
			nodeType == "function_item" || nodeType == "function_declaration") {
			kind = "method"
		} else {
			kind = "func"
		}
		nameNode = w.findFunctionNameNode(n)
	case "lexical_declaration", "variable_declaration":
		return w.extractJSArrowFunc(n, scope)
	default:
		return Symbol{}, scope, false
	}

	if nameNode == nil {
		return Symbol{}, scope, false
	}
	name := strings.TrimSpace(nameNode.Text(w.src))
	if name == "" {
		return Symbol{}, scope, false
	}

	sym := w.buildSymbol(n, nameNode, name, kind, scope)
	nextScope := scope
	if isContainer {
		nextScope = append(append([]string(nil), scope...), name)
	}
	return sym, nextScope, true
}

func (w *tsWalker) extractJSArrowFunc(n *gotreesitter.Node, scope []string) (Symbol, []string, bool) {
	for i := 0; i < n.NamedChildCount(); i++ {
		child := n.NamedChild(i)
		if child == nil || child.Type(w.lang) != "variable_declarator" {
			continue
		}
		val := child.ChildByFieldName("value", w.lang)
		if val == nil {
			continue
		}
		vt := val.Type(w.lang)
		if vt != "arrow_function" && vt != "function_expression" && vt != "function" {
			continue
		}
		nameNode := child.ChildByFieldName("name", w.lang)
		if nameNode == nil {
			continue
		}
		name := strings.TrimSpace(nameNode.Text(w.src))
		if name == "" {
			continue
		}
		sym := w.buildSymbol(n, nameNode, name, "func", scope)
		return sym, scope, true
	}
	return Symbol{}, scope, false
}

func (w *tsWalker) findNameNode(n *gotreesitter.Node) *gotreesitter.Node {
	if nameNode := n.ChildByFieldName("name", w.lang); nameNode != nil {
		return nameNode
	}
	for i := 0; i < n.NamedChildCount(); i++ {
		child := n.NamedChild(i)
		if child == nil {
			continue
		}
		switch child.Type(w.lang) {
		case "identifier", "type_identifier", "simple_identifier", "constant", "namespace_identifier":
			return child
		}
	}
	return nil
}

func (w *tsWalker) findFunctionNameNode(n *gotreesitter.Node) *gotreesitter.Node {
	if nameNode := n.ChildByFieldName("name", w.lang); nameNode != nil {
		return nameNode
	}
	if decl := n.ChildByFieldName("declarator", w.lang); decl != nil {
		return w.unwrapDeclaratorName(decl)
	}
	return w.findNameNode(n)
}

func (w *tsWalker) unwrapDeclaratorName(n *gotreesitter.Node) *gotreesitter.Node {
	for cur := n; cur != nil; {
		switch cur.Type(w.lang) {
		case "identifier", "field_identifier", "destructor_name", "operator_name":
			return cur
		case "qualified_identifier":
			if name := cur.ChildByFieldName("name", w.lang); name != nil {
				return name
			}
			return cur
		}
		next := cur.ChildByFieldName("declarator", w.lang)
		if next == nil {
			break
		}
		cur = next
	}
	return w.findNameNode(n)
}

func (w *tsWalker) buildSymbol(node, nameNode *gotreesitter.Node, name, kind string, scope []string) Symbol {
	qname := name
	if len(scope) > 0 {
		qname = strings.Join(append(append([]string(nil), scope...), name), ".")
	}

	startLine := int(node.StartPoint().Row) + 1
	endLine := int(node.EndPoint().Row) + 1
	if endLine < startLine {
		endLine = startLine
	}

	namePt := nameNode.StartPoint()
	nameLine := int(namePt.Row) + 1
	nameCol := 1
	if nameLine >= 1 && nameLine <= len(w.lines) {
		nameCol = utf16Column(w.lines[nameLine-1], int(namePt.Column))
	}

	sig := ""
	if startLine >= 1 && startLine <= len(w.lines) {
		sig = strings.TrimSpace(w.lines[startLine-1])
		if idx := strings.Index(sig, "{"); idx > 0 {
			sig = strings.TrimSpace(sig[:idx])
		}
	}

	return Symbol{
		Name:          name,
		QualifiedName: qname,
		Kind:          kind,
		Signature:     sig,
		StartLine:     startLine,
		EndLine:       endLine,
		NameLine:      nameLine,
		NameColumn:    nameCol,
	}
}
