package main

import (
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoReaderValueBecomesTextOutsideKeep is the gate for the claim on
// fontWalker.name, by TYPE rather than by spelling: in the walker, a value
// whose type comes from the reader package (Name, Object, Dict, Ref ...)
//   - is converted to a string only as the argument of w.keep, which cuts and
//     charges it;
//   - is handed to a call only if the callee is a method of the walker, a
//     function of the reader package or a builtin: not fmt.Sprint, not
//     strings.*, not a Builder write, not anything else that prints it;
//   - has no String method called on it.
//
// fmt.Sprint(w.obj(x)) and "" + string(n) were both missed by the first,
// textual form of this gate.
func TestNoReaderValueBecomesTextOutsideKeep(t *testing.T) {
	bp, err := build.ImportDir(".", 0)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range bp.GoFiles {
		f, perr := parser.ParseFile(fset, filepath.Join(".", name), nil, 0)
		if perr != nil {
			t.Fatal(perr)
		}
		files = append(files, f)
	}
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Selections: map[*ast.SelectorExpr]*types.Selection{}, Uses: map[*ast.Ident]types.Object{}}
	conf := types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
	if _, err := conf.Check("main", fset, files, info); err != nil {
		t.Fatal(err)
	}
	fromReader := func(ty types.Type) bool {
		for {
			switch x := ty.(type) {
			case *types.Pointer:
				ty = x.Elem()
				continue
			case *types.Slice:
				ty = x.Elem()
				continue
			case *types.Map:
				ty = x.Elem()
				continue
			case *types.Named:
				return x.Obj().Pkg() != nil && strings.HasSuffix(x.Obj().Pkg().Path(), "/reader")
			}
			return false
		}
	}
	typeOf := func(e ast.Expr) types.Type {
		if tv, ok := info.Types[e]; ok {
			return tv.Type
		}
		return nil
	}
	conversions, calls, receivers := 0, 0, 0
	for _, f := range files {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			walks := fn.Name.Name == "walkFonts"
			if fn.Recv != nil {
				if star, isStar := fn.Recv.List[0].Type.(*ast.StarExpr); isStar {
					if id, isID := star.X.(*ast.Ident); isID && id.Name == "fontWalker" {
						walks = true
					}
				}
			}
			if !walks {
				continue
			}
			keptArg := map[ast.Expr]bool{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if c, isCall := n.(*ast.CallExpr); isCall && callName(c) == "keep" {
					for _, a := range c.Args {
						keptArg[a] = true
					}
				}
				return true
			})
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				c, isCall := n.(*ast.CallExpr)
				if !isCall {
					return true
				}
				pos := fset.Position(c.Pos())
				// a conversion: T(x)
				if tv, ok := info.Types[c.Fun]; ok && tv.IsType() && len(c.Args) == 1 {
					if b, isBasic := tv.Type.Underlying().(*types.Basic); isBasic && b.Info()&types.IsString != 0 && fromReader(typeOf(c.Args[0])) {
						conversions++
						if !keptArg[c] {
							t.Errorf("%s: a value of type %s becomes text in %s outside w.keep", pos, typeOf(c.Args[0]), fn.Name.Name)
						}
					}
					return true
				}
				sel, isSel := c.Fun.(*ast.SelectorExpr)
				// x.String() on a reader value
				if isSel && sel.Sel.Name == "String" && fromReader(typeOf(sel.X)) {
					t.Errorf("%s: String called on a %s in %s", pos, typeOf(sel.X), fn.Name.Name)
				}
				// where does the call go?
				safe := false
				switch fun := c.Fun.(type) {
				case *ast.Ident:
					_, builtin := info.Uses[fun].(*types.Builtin)
					safe = builtin
					if _, isFunc := info.Uses[fun].(*types.Func); isFunc {
						safe = true // a function of this package: the walk's own
					}
				case *ast.SelectorExpr:
					if s, ok := info.Selections[fun]; ok {
						// a method: of the walker, or of a reader type
						recv := s.Recv()
						if p, isPtr := recv.(*types.Pointer); isPtr {
							recv = p.Elem()
						}
						if nm, isNamed := recv.(*types.Named); isNamed {
							safe = nm.Obj().Name() == "fontWalker" || fromReader(nm)
						}
					} else if pk, isPkg := info.Uses[fun.Sel]; isPkg && pk.Pkg() != nil {
						safe = strings.HasSuffix(pk.Pkg().Path(), "/reader")
					}
				}
				for _, a := range c.Args {
					if fromReader(typeOf(a)) {
						calls++
						if !safe {
							t.Errorf("%s: a %s is handed to %s in %s: it would print or keep a PDF name uncut and uncharged", pos, typeOf(a), types.ExprString(c.Fun), fn.Name.Name)
						}
					}
				}
				if isSel && fromReader(typeOf(sel.X)) {
					receivers++
				}
				return true
			})
		}
	}
	if conversions < 3 || calls < 10 || receivers < 3 {
		t.Errorf("%d conversions, %d reader-typed arguments and %d reader receivers seen: the gate would pass without holding it", conversions, calls, receivers)
	}
}
