package sncb

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// representation names the formal files may share with the code: they encode how a value is stored,
// not a rule an oracle checks.
var representation = map[string]bool{"noTime": true, "minuteMs": true, "modeActual": true, "modePlanned": true}

// TestFormalOraclesWriteConstantsOut: the formal_*_test.go files hold the oracles and the harness that
// feeds them, and no line of either may name a package-level constant or variable of the product code
// (outside representation). An oracle that borrowed maxTransfers moved with it and could not catch a
// change to it.
func TestFormalOraclesWriteConstantsOut(t *testing.T) {
	product := map[string]token.Pos{}
	fset := token.NewFileSet()
	code, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var formal []*ast.File
	for _, name := range code {
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(name, "formal_") && strings.HasSuffix(name, "_test.go") {
			formal = append(formal, f)
			continue
		}
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		for _, d := range f.Decls {
			if g, ok := d.(*ast.GenDecl); ok && (g.Tok == token.CONST || g.Tok == token.VAR) {
				for _, s := range g.Specs {
					for _, n := range s.(*ast.ValueSpec).Names {
						product[n.Name] = n.Pos()
					}
				}
			}
		}
	}
	if len(formal) == 0 {
		t.Fatal("no formal_*_test.go files found")
	}
	for _, f := range formal {
		// Unresolved holds every identifier not declared in its own file: shadowed names and field
		// selectors are not in it.
		for _, id := range f.Unresolved {
			if _, ok := product[id.Name]; ok && !representation[id.Name] {
				t.Errorf("%s: names product %s; write the documented value out (see formal-sncb-delay SKILL.md)", fset.Position(id.Pos()), id.Name)
			}
		}
	}
}
