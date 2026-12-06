package config

import (
	"fmt"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
)

// UnmarshalYAML decodes a loss selector from either a single YAML mapping
// (lose: { zone: any }) or a YAML sequence of mappings (lose: [{...}, ...]).
//
// The AST route is required: a plain interface{} unmarshaler would decode a
// nested mapping to map[string]any instead of Selector.
func (l *Lose) UnmarshalYAML(node ast.Node) error {
	dec := yaml.NewDecoder(strings.NewReader(""), yaml.DisallowUnknownField())
	switch n := node.(type) {
	case *ast.MappingNode:
		var s Selector
		if err := dec.DecodeFromNode(n, &s); err != nil {
			return err
		}
		l.Selectors = []Selector{s}
	case *ast.SequenceNode:
		if len(n.Values) == 0 {
			return fmt.Errorf("lose list must not be empty")
		}
		var ss []Selector
		if err := dec.DecodeFromNode(n, &ss); err != nil {
			return err
		}
		l.Selectors = ss
	default:
		return fmt.Errorf("lose must be a mapping or a list of mappings, got %T", node)
	}
	return nil
}
