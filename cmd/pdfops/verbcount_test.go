package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"
)

// TestTheVerbCountIsReadFromTheSource makes the number of verbs a page may state
// something that is READ, never typed: it parses run.go, counts the entries of
// the `commands` table and the distinct names in it, and requires the compiled
// table and the help to agree. `go test -run TestTheVerbCountIsReadFromTheSource
// -v ./cmd/pdfops` prints the count to put on a page.
func TestTheVerbCountIsReadFromTheSource(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "run.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	entries := 0
	ast.Inspect(f, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok || len(spec.Names) != 1 || spec.Names[0].Name != "commands" || len(spec.Values) != 1 {
			return true
		}
		for _, e := range spec.Values[0].(*ast.CompositeLit).Elts {
			entries++
			lit := e.(*ast.CompositeLit).Elts[0].(*ast.BasicLit)
			name, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			if names[name] {
				t.Errorf("the verb %q is listed twice", name)
			}
			names[name] = true
		}
		return false
	})
	if entries == 0 {
		t.Fatal("no commands table found in run.go")
	}
	if entries != len(commands) || len(names) != len(commands) {
		t.Errorf("source lists %d entries and %d names, the program has %d", entries, len(names), len(commands))
	}
	for _, c := range commands {
		if !names[c.name] {
			t.Errorf("the verb %q is in the program and not in the source", c.name)
		}
	}
	t.Logf("pdfops has %d verbs", len(commands))
}
