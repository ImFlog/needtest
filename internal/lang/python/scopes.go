package python

import (
	"slices"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// binds reports a name bound by a function around the code that walk reads.
func (p *parser) binds(name string) bool {
	return slices.ContainsFunc(p.scopes, func(names map[string]bool) bool { return names[name] })
}

// bound returns the names that a function, a lambda or a comprehension binds.
// Imports are left out: what they bind already leads to what they name.
func (p *parser) bound(scope *sitter.Node) map[string]bool {
	names := map[string]bool{}
	var target func(n *sitter.Node)
	target = func(n *sitter.Node) {
		if n == nil {
			return
		}
		switch n.Kind() {
		case "identifier":
			names[p.text(n)] = true
		case "pattern_list", "tuple_pattern", "list_pattern", "list_splat_pattern", "dictionary_splat_pattern",
			"as_pattern_target", "tuple", "list", "list_splat", "parenthesized_expression":
			for i := uint(0); i < n.NamedChildCount(); i++ {
				target(n.NamedChild(i))
			}
		}
	}
	var visit func(n *sitter.Node)
	visit = func(n *sitter.Node) {
		switch n.Kind() {
		case "function_definition", "class_definition":
			target(n.ChildByFieldName("name"))
			return // what it binds inside is its own
		case "lambda":
			return
		case "parameters", "lambda_parameters":
			for i := uint(0); i < n.NamedChildCount(); i++ {
				switch c := n.NamedChild(i); c.Kind() {
				case "typed_parameter":
					target(c.NamedChild(0))
				case "default_parameter", "typed_default_parameter":
					target(c.ChildByFieldName("name"))
				default:
					target(c)
				}
			}
		case "assignment", "augmented_assignment", "for_statement":
			target(n.ChildByFieldName("left"))
		case "for_in_clause":
			// An inner comprehension keeps its loop names, not those of `:=`.
			if n.Parent().Id() == scope.Id() {
				target(n.ChildByFieldName("left"))
			}
		case "named_expression":
			target(n.ChildByFieldName("name"))
		case "as_pattern": // of with, except and match
			target(n.NamedChild(n.NamedChildCount() - 1))
		case "case_pattern", "keyword_pattern":
			// In a match, a name alone captures the value and a dotted one reads it.
			for i := uint(0); i < n.NamedChildCount(); i++ {
				if c := n.NamedChild(i); c.Kind() == "dotted_name" && c.NamedChildCount() == 1 {
					target(c.NamedChild(0))
				}
			}
		case "splat_pattern":
			target(n.NamedChild(0))
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			visit(n.NamedChild(i))
		}
	}
	for i := uint(0); i < scope.NamedChildCount(); i++ {
		visit(scope.NamedChild(i))
	}
	return names
}
