package main

import (
	"fmt"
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

// textFuncs are the only functions of fonts.go in which an expression of a
// reader text type may occur freely: the one that turns a name into a string
// and cuts it, and the two that order a dictionary's keys.
var textFuncs = map[string]bool{"nameTrim": true, "keys": true, "sortedKeys": true}

// sabotage is checked by the same code as fonts.go, in the same type-check: each
// of its functions must be refused, so that the gate cannot pass because it
// looks at nothing. The first two are the bypasses of round 6, the third is a
// package-level helper, the fourth the one of round 5, the fifth a boxing.
const sabotage = `package main

import (
	"bytes"
	"fmt"

	"github.com/go-pdfkit/reader"
)

func sabBuilder(w *fontWalker, o reader.Object) string {
	nn, _ := w.obj(o).(reader.Name)
	var bb bytes.Buffer
	bb.Write([]byte(nn))
	return bb.String()
}

func sabAny(w *fontWalker, o reader.Object) string {
	nn, _ := w.obj(o).(reader.Name)
	return fmt.Sprint(any(nn))
}

func sabHelper(o reader.Object) string { return string(o.(reader.Name)) }

func sabSprint(w *fontWalker, o reader.Object) string { return fmt.Sprint(w.obj(o)) }

func sabBox(o reader.Object) any { return o }
`

// TestNoReaderValueBecomesTextOutsideKeep holds, by the TYPE of every expression
// in fonts.go and not by the shape of a flow, that a PDF name or string cannot
// reach the output uncut and uncharged:
//
//   - an expression whose type is reader.Name or reader.String, or a slice,
//     array, pointer, map or struct of them, occurs only in nameTrim, keys and
//     sortedKeys, or as a constant, or as the index of a map, or as the operand
//     of a range. Any conversion, assertion, type-switch binding, variable or
//     call result of such a type elsewhere is refused;
//   - no value of a reader type (Object included) is converted, by an argument,
//     an assignment, a return or a literal, to an interface of another package;
//   - a reader value is an argument only of a builtin, a function of the
//     package, a method of the walker or of a reader type, or a reader function;
//   - String is not called on one.
//
// What it does not hold: a function added to textFuncs, anything outside
// fonts.go, and a name that reaches the output without a reader type (a
// string taken from some other source).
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
	sab, err := parser.ParseFile(fset, "sabotage.go", sabotage, 0)
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, sab)
	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Uses:       map[*ast.Ident]types.Object{},
		Defs:       map[*ast.Ident]types.Object{},
	}
	conf := types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
	if _, err := conf.Check("main", fset, files, info); err != nil {
		t.Fatal(err)
	}
	inReader := func(n *types.Named) bool {
		return n.Obj().Pkg() != nil && strings.HasSuffix(n.Obj().Pkg().Path(), "/reader")
	}
	// fromReader: the type is, or is built of, a type of the reader package.
	var fromReader func(ty types.Type, depth int) bool
	fromReader = func(ty types.Type, depth int) bool {
		if depth > 6 {
			return false
		}
		switch x := ty.(type) {
		case *types.Named:
			return inReader(x)
		case *types.Pointer:
			return fromReader(x.Elem(), depth+1)
		case *types.Slice:
			return fromReader(x.Elem(), depth+1)
		case *types.Array:
			return fromReader(x.Elem(), depth+1)
		case *types.Map:
			return fromReader(x.Elem(), depth+1)
		}
		return false
	}
	// carriesText: the type holds the bytes of a PDF name or string.
	var carriesText func(ty types.Type, depth int) bool
	carriesText = func(ty types.Type, depth int) bool {
		if depth > 6 {
			return false
		}
		switch x := ty.(type) {
		case *types.Named:
			if inReader(x) {
				switch u := x.Underlying().(type) {
				case *types.Basic:
					return u.Info()&types.IsString != 0
				case *types.Slice:
					b, ok := u.Elem().Underlying().(*types.Basic)
					return ok && b.Kind() == types.Byte
				}
				return false
			}
			return carriesText(x.Underlying(), depth+1)
		case *types.Pointer:
			return carriesText(x.Elem(), depth+1)
		case *types.Slice:
			return carriesText(x.Elem(), depth+1)
		case *types.Array:
			return carriesText(x.Elem(), depth+1)
		case *types.Chan:
			return carriesText(x.Elem(), depth+1)
		case *types.Map:
			return carriesText(x.Key(), depth+1) || carriesText(x.Elem(), depth+1)
		case *types.Struct:
			for i := 0; i < x.NumFields(); i++ {
				if carriesText(x.Field(i).Type(), depth+1) {
					return true
				}
			}
		case *types.Tuple:
			for i := 0; i < x.Len(); i++ {
				if carriesText(x.At(i).Type(), depth+1) {
					return true
				}
			}
		}
		return false
	}
	// boxes: a value of type src is converted to dst, an interface of another
	// package (or the empty one), and so can be printed.
	boxes := func(src, dst types.Type) bool {
		if src == nil || dst == nil || !fromReader(src, 0) {
			return false
		}
		if _, isIface := dst.Underlying().(*types.Interface); !isIface {
			return false
		}
		return !fromReader(dst, 0)
	}

	// checked: the functions whose bodies the gate reads.
	checked := map[types.Object]bool{}
	for _, f := range files {
		switch filepath.Base(fset.Position(f.Pos()).Filename) {
		case "fonts.go", "sabotage.go":
			for _, d := range f.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil {
					checked[info.Defs[fn.Name]] = true
				}
			}
		}
	}
	// check reports every refusal in the functions of one file, by function name.
	type finding struct {
		fn  string
		msg string
		pos token.Position
	}
	var counts struct{ consts, indexes, ranges, ifaceArgs, readerArgs, receivers int }
	check := func(f *ast.File, counting bool) []finding {
		var found []finding
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil || textFuncs[fn.Name.Name] {
				continue
			}
			report := func(n ast.Node, format string, args ...any) {
				found = append(found, finding{fn.Name.Name, types.ExprString(exprOf(n)) + ": " + sprintf(format, args...), fset.Position(n.Pos())})
			}
			results := func(stack []ast.Node) *types.Signature {
				for i := len(stack) - 1; i >= 0; i-- {
					switch x := stack[i].(type) {
					case *ast.FuncLit:
						s, _ := info.Types[x].Type.(*types.Signature)
						return s
					case *ast.FuncDecl:
						s, _ := info.Defs[x.Name].Type().(*types.Signature)
						return s
					}
				}
				return nil
			}
			var stack []ast.Node
			stack = append(stack, fn)
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if n == nil {
					stack = stack[:len(stack)-1]
					return true
				}
				parent := stack[len(stack)-1]
				stack = append(stack, n)
				if e, isExpr := n.(ast.Expr); isExpr {
					tv, known := info.Types[e]
					if known && !tv.IsType() && carriesText(tv.Type, 0) {
						switch {
						case tv.Value != nil: // a constant holds no PDF bytes
							if counting {
								counts.consts++
							}
						case isMapIndex(info, parent, e):
							if counting {
								counts.indexes++
							}
						case isRangeOperand(parent, e):
							if counting {
								counts.ranges++
							}
						default:
							report(n, "an expression of type %s is used outside nameTrim, keys and sortedKeys", tv.Type)
						}
					}
				}
				switch x := n.(type) {
				case *ast.CallExpr:
					if tv, ok := info.Types[x.Fun]; ok && tv.IsType() {
						return true // a conversion: its operand is an expression, checked above
					}
					sig, _ := info.Types[x.Fun].Type.(*types.Signature)
					if sig != nil {
						for i, a := range x.Args {
							var pt types.Type
							switch {
							case sig.Variadic() && i >= sig.Params().Len()-1:
								if sl, ok := sig.Params().At(sig.Params().Len() - 1).Type().(*types.Slice); ok && !x.Ellipsis.IsValid() {
									pt = sl.Elem()
								} else {
									pt = sig.Params().At(sig.Params().Len() - 1).Type()
								}
							case i < sig.Params().Len():
								pt = sig.Params().At(i).Type()
							}
							if pt != nil {
								if _, isIface := pt.Underlying().(*types.Interface); isIface && !fromReader(pt, 0) && counting {
									counts.ifaceArgs++
								}
								if at := info.Types[a].Type; boxes(at, pt) {
									report(a, "a %s is boxed into %s", at, pt)
								}
							}
						}
					}
					sel, isSel := x.Fun.(*ast.SelectorExpr)
					if isSel && sel.Sel.Name == "String" && fromReader(info.Types[sel.X].Type, 0) {
						report(x, "String called on a %s", info.Types[sel.X].Type)
					}
					safe := false
					switch fun := x.Fun.(type) {
					case *ast.Ident:
						_, builtin := info.Uses[fun].(*types.Builtin)
						fo, isFunc := info.Uses[fun].(*types.Func)
						// a function of this package is safe only if the gate reads
						// its body: one declared in fonts.go (or the sabotage file)
						safe = builtin || (isFunc && checked[fo])
					case *ast.SelectorExpr:
						if s, ok := info.Selections[fun]; ok {
							recv := s.Recv()
							if p, isPtr := recv.(*types.Pointer); isPtr {
								recv = p.Elem()
							}
							if nm, isNamed := recv.(*types.Named); isNamed {
								safe = nm.Obj().Name() == "fontWalker" || inReader(nm)
							}
						} else if pk, isPkg := info.Uses[fun.Sel]; isPkg && pk.Pkg() != nil {
							safe = strings.HasSuffix(pk.Pkg().Path(), "/reader")
						}
					}
					for _, a := range x.Args {
						if at := info.Types[a].Type; at != nil && fromReader(at, 0) {
							if counting {
								counts.readerArgs++
							}
							if !safe {
								report(a, "a %s is handed to %s: it would print or keep a PDF name uncut and uncharged", at, types.ExprString(x.Fun))
							}
						}
					}
					if isSel && fromReader(info.Types[sel.X].Type, 0) && counting {
						counts.receivers++
					}
				case *ast.AssignStmt:
					if x.Tok != token.DEFINE && len(x.Lhs) == len(x.Rhs) {
						for i := range x.Rhs {
							if boxes(info.Types[x.Rhs[i]].Type, info.Types[x.Lhs[i]].Type) {
								report(x.Rhs[i], "a %s is boxed by an assignment", info.Types[x.Rhs[i]].Type)
							}
						}
					}
				case *ast.ReturnStmt:
					if sig := results(stack[:len(stack)-1]); sig != nil && sig.Results().Len() == len(x.Results) {
						for i, r := range x.Results {
							if boxes(info.Types[r].Type, sig.Results().At(i).Type()) {
								report(r, "a %s is boxed by a return", info.Types[r].Type)
							}
						}
					}
				case *ast.CompositeLit:
					lt := info.Types[x].Type
					if lt == nil {
						return true
					}
					for i, el := range x.Elts {
						var et types.Type
						v := el
						switch u := lt.Underlying().(type) {
						case *types.Slice:
							et = u.Elem()
						case *types.Array:
							et = u.Elem()
						case *types.Map:
							et = u.Elem()
						case *types.Struct:
							if i < u.NumFields() {
								et = u.Field(i).Type()
							}
						}
						if kv, ok := el.(*ast.KeyValueExpr); ok {
							v = kv.Value
							if st, isStruct := lt.Underlying().(*types.Struct); isStruct {
								et = nil
								if id, isID := kv.Key.(*ast.Ident); isID {
									for j := 0; j < st.NumFields(); j++ {
										if st.Field(j).Name() == id.Name {
											et = st.Field(j).Type()
										}
									}
								}
							}
						}
						if boxes(info.Types[v].Type, et) {
							report(v, "a %s is boxed by a literal", info.Types[v].Type)
						}
					}
				}
				return true
			})
		}
		return found
	}

	for _, f := range files {
		name := filepath.Base(fset.Position(f.Pos()).Filename)
		switch name {
		case "fonts.go":
			for _, fd := range check(f, true) {
				t.Errorf("%s: in %s: %s", fd.pos, fd.fn, fd.msg)
			}
		case "sabotage.go":
			got := map[string]int{}
			for _, fd := range check(f, false) {
				got[fd.fn]++
			}
			for _, want := range []string{"sabBuilder", "sabAny", "sabHelper", "sabSprint", "sabBox"} {
				if got[want] == 0 {
					t.Errorf("the gate lets %s through: it would pass a bypass", want)
				}
			}
		}
	}
	if counts.consts < 5 || counts.indexes < 3 || counts.ranges < 3 || counts.ifaceArgs < 3 || counts.readerArgs < 10 || counts.receivers < 3 {
		t.Errorf("%+v seen: the gate would pass without holding what it says", counts)
	}
}

// isMapIndex says e is the key of a lookup m[e] in a map.
func isMapIndex(info *types.Info, parent ast.Node, e ast.Expr) bool {
	ix, ok := parent.(*ast.IndexExpr)
	if !ok || ix.Index != e {
		return false
	}
	_, isMap := info.Types[ix.X].Type.Underlying().(*types.Map)
	return isMap
}

// isRangeOperand says e is what a range statement ranges over.
func isRangeOperand(parent ast.Node, e ast.Expr) bool {
	r, ok := parent.(*ast.RangeStmt)
	return ok && r.X == e
}

// exprOf is n when it is an expression, for a message.
func exprOf(n ast.Node) ast.Expr {
	if e, ok := n.(ast.Expr); ok {
		return e
	}
	return ast.NewIdent("?")
}

func sprintf(format string, args ...any) string {
	return fmt.Sprintf(format, args...)
}
