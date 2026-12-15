package catalog

import (
	"fmt"
	"strings"
	"text/template"
	"text/template/parse"
)

func parseAndCheckTemplate(path, tmplName, locale, field, src string, allowed map[string]struct{}) (*template.Template, error) {
	t, err := template.New(tmplName + ":" + locale + ":" + field).Option("missingkey=error").Parse(src)
	if err != nil {
		return nil, fmt.Errorf("%s: template %q locale %q %s parse failed: %w", path, tmplName, locale, field, err)
	}
	if err := validateTemplateTree(t.Tree.Root, allowed); err != nil {
		return nil, fmt.Errorf("%s: template %q locale %q %s: %w", path, tmplName, locale, field, err)
	}
	return t, nil
}

func validateTemplateTree(node parse.Node, allowed map[string]struct{}) error {
	if node == nil {
		return nil
	}
	switch n := node.(type) {
	case *parse.ListNode:
		if n == nil {
			return nil
		}
		for _, child := range n.Nodes {
			if err := validateTemplateTree(child, allowed); err != nil {
				return err
			}
		}
	case *parse.ActionNode:
		return validateTemplateTree(n.Pipe, allowed)
	case *parse.IfNode:
		if err := validateTemplateTree(n.Pipe, allowed); err != nil {
			return err
		}
		if err := validateTemplateTree(n.List, allowed); err != nil {
			return err
		}
		return validateTemplateTree(n.ElseList, allowed)
	case *parse.RangeNode:
		if err := validateTemplateTree(n.Pipe, allowed); err != nil {
			return err
		}
		if err := validateTemplateTree(n.List, allowed); err != nil {
			return err
		}
		return validateTemplateTree(n.ElseList, allowed)
	case *parse.WithNode:
		if err := validateTemplateTree(n.Pipe, allowed); err != nil {
			return err
		}
		if err := validateTemplateTree(n.List, allowed); err != nil {
			return err
		}
		return validateTemplateTree(n.ElseList, allowed)
	case *parse.TemplateNode:
		return validateTemplateTree(n.Pipe, allowed)
	case *parse.PipeNode:
		if n == nil {
			return nil
		}
		for _, cmd := range n.Cmds {
			if err := validateTemplateTree(cmd, allowed); err != nil {
				return err
			}
		}
	case *parse.CommandNode:
		for _, arg := range n.Args {
			if err := validateTemplateTree(arg, allowed); err != nil {
				return err
			}
		}
	case *parse.ChainNode:
		if err := validateTemplateTree(n.Node, allowed); err != nil {
			return err
		}
		if len(n.Field) > 0 {
			return fmt.Errorf("chained field access .%s is not allowed", strings.Join(n.Field, "."))
		}
	case *parse.FieldNode:
		if len(n.Ident) != 1 {
			return fmt.Errorf("nested field .%s is not allowed", strings.Join(n.Ident, "."))
		}
		if _, ok := allowed[n.Ident[0]]; !ok {
			return fmt.Errorf("undeclared variable %q", n.Ident[0])
		}
	}
	return nil
}

func treeReferencesField(node parse.Node, field string) bool {
	if node == nil {
		return false
	}
	switch n := node.(type) {
	case *parse.ListNode:
		if n == nil {
			return false
		}
		for _, child := range n.Nodes {
			if treeReferencesField(child, field) {
				return true
			}
		}
	case *parse.ActionNode:
		return treeReferencesField(n.Pipe, field)
	case *parse.IfNode:
		return treeReferencesField(n.Pipe, field) || treeReferencesField(n.List, field) || treeReferencesField(n.ElseList, field)
	case *parse.RangeNode:
		return treeReferencesField(n.Pipe, field) || treeReferencesField(n.List, field) || treeReferencesField(n.ElseList, field)
	case *parse.WithNode:
		return treeReferencesField(n.Pipe, field) || treeReferencesField(n.List, field) || treeReferencesField(n.ElseList, field)
	case *parse.TemplateNode:
		return treeReferencesField(n.Pipe, field)
	case *parse.PipeNode:
		if n == nil {
			return false
		}
		for _, cmd := range n.Cmds {
			if treeReferencesField(cmd, field) {
				return true
			}
		}
	case *parse.CommandNode:
		for _, arg := range n.Args {
			if treeReferencesField(arg, field) {
				return true
			}
		}
	case *parse.ChainNode:
		return treeReferencesField(n.Node, field)
	case *parse.FieldNode:
		return len(n.Ident) == 1 && n.Ident[0] == field
	}
	return false
}

func hasDisallowedControlChar(s string) bool {
	for _, r := range s {
		if (r < 0x20 && r != '\n') || r == 0x7f {
			return true
		}
	}
	return false
}
