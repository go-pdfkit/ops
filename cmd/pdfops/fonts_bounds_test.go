package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/go-pdfkit/reader"
)

// measuredWalk runs walkFonts over a file and returns what it cost: the bytes
// allocated and the time taken. Callers assert on both, refusal or not.
func measuredWalk(t *testing.T, b []byte) (rows []fontEntry, err error, alloc uint64, took time.Duration) {
	t.Helper()
	doc, oerr := reader.Open(b)
	if oerr != nil {
		t.Fatal(oerr)
	}
	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	start := time.Now()
	rows, err = walkFonts(doc, 1, 0)
	took = time.Since(start)
	runtime.ReadMemStats(&m1)
	return rows, err, m1.TotalAlloc - m0.TotalAlloc, took
}

// sameFontPDF is pages sharing ONE /Font dictionary of keys entries that all
// name the same font object.
func sameFontPDF(pages, keys int) []byte {
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", "", "<< /Type /Font /Subtype /Type1 /BaseFont /A >>"}
	var kids, res strings.Builder
	for i := 0; i < pages; i++ {
		fmt.Fprintf(&kids, "%d 0 R ", 5+i)
		objs = append(objs, "<< /Type /Page /Parent 2 0 R /Resources 3 0 R >>")
	}
	for i := 0; i < keys; i++ {
		fmt.Fprintf(&res, "/F%d 4 0 R ", i)
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids.String(), pages)
	objs[2] = "<< /Font << " + res.String() + ">> >>"
	return rawPDF(objs...)
}

// A shared dictionary of many keys naming one font is walked once, not once
// per page: 2000 pages x 20000 keys took 16 s and 629 MiB before.
func TestFontsASharedFontDictionaryIsWalkedOnce(t *testing.T) {
	rows, err, alloc, took := measuredWalk(t, sameFontPDF(2000, 20000))
	t.Logf("rows=%d err=%v allocated=%d MiB took=%v", len(rows), err, alloc>>20, took)
	if alloc > 64<<20 {
		t.Errorf("allocated %d MiB", alloc>>20)
	}
	if took > 3*time.Second {
		t.Errorf("took %v", took)
	}
	if err != nil || len(rows) != 1 || len(rows[0].Pages) != 2000 {
		t.Errorf("rows=%d err=%v, want the one font on all 2000 pages", len(rows), err)
	}
}

// Every entry of a resource dictionary visited is charged to the step budget,
// so a dictionary the memo cannot share (XObject entries) is refused.
func TestFontsEveryResourceEntryIsCharged(t *testing.T) {
	for _, kind := range []string{"XObject", "Pattern", "ExtGState"} {
		_, err, alloc, took := measuredWalk(t, ownResourcesPDF(2000, 20000, kind, "4 0 R"))
		t.Logf("%s: err=%v allocated=%d MiB took=%v", kind, err, alloc>>20, took)
		if err == nil {
			t.Errorf("%s: 2000 x 20000 entries were visited without a refusal", kind)
		}
		if alloc > 64<<20 || took > 3*time.Second {
			t.Errorf("%s: allocated %d MiB in %v", kind, alloc>>20, took)
		}
	}
}

// ownResourcesPDF is pages that each have /Resources of their own (so the page
// memo cannot help), whose entry kind is ONE dictionary of keys entries shared
// by reference, every entry being val.
func ownResourcesPDF(pages, keys int, kind, val string) []byte {
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", "", "<< /Type /Font /Subtype /Type1 /BaseFont /A >>"}
	var kids, res strings.Builder
	for i := 0; i < pages; i++ {
		fmt.Fprintf(&kids, "%d 0 R ", 5+i)
		objs = append(objs, "<< /Type /Page /Parent 2 0 R /Resources << /"+kind+" 3 0 R >> >>")
	}
	for i := 0; i < keys; i++ {
		fmt.Fprintf(&res, "/K%d %s ", i, val)
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids.String(), pages)
	objs[2] = "<< " + res.String() + ">>"
	return rawPDF(objs...)
}

// A /Font dictionary met with the step budget spent is refused, and says so.
func TestFontsAFontDictionaryPastTheStepBudgetIsRefused(t *testing.T) {
	doc, err := reader.Open(chainOfForms(1))
	if err != nil {
		t.Fatal(err)
	}
	w := &fontWalker{doc: doc, steps: maxFontSteps, lists: map[reader.Ref][]reader.Object{}}
	if l := w.fontList(reader.Dict{"A": reader.Null{}}); l != nil || w.err == nil {
		t.Errorf("list=%v err=%v, want a refusal", l, w.err)
	}
}

// A /Font dictionary shared by reference between pages whose resources differ
// is read once as well.
func TestFontsASharedFontDictionaryByReferenceIsReadOnce(t *testing.T) {
	rows, err, alloc, took := measuredWalk(t, ownResourcesPDF(2000, 20000, "Font", "4 0 R"))
	t.Logf("rows=%d err=%v allocated=%d MiB took=%v", len(rows), err, alloc>>20, took)
	if err != nil || len(rows) != 1 || len(rows[0].Pages) != 2000 || alloc > 64<<20 || took > 3*time.Second {
		t.Errorf("rows=%d err=%v alloc=%d MiB took=%v", len(rows), err, alloc>>20, took)
	}
}

// The pair bound is reached while fonts are being recorded (not while a page
// memo is replayed) when every page has resources of its own.
func TestFontsPairBoundRefusesOnOwnResources(t *testing.T) {
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", ""}
	var kids, res strings.Builder
	const pages, fonts = 1100, 1000
	for i := 0; i < pages; i++ {
		fmt.Fprintf(&kids, "%d 0 R ", 4+fonts+i)
	}
	for i := 0; i < fonts; i++ {
		fmt.Fprintf(&res, "/K%d %d 0 R ", i, 4+i)
		objs = append(objs, fmt.Sprintf("<< /Type /Font /Subtype /Type1 /BaseFont /F%d >>", i))
	}
	for i := 0; i < pages; i++ {
		objs = append(objs, "<< /Type /Page /Parent 2 0 R /Resources << /Font 3 0 R >> >>")
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids.String(), pages)
	objs[2] = "<< " + res.String() + ">>"
	// The font objects sit at 4..: objects 1..3 are catalog, pages, the dictionary.
	_, err, alloc, took := measuredWalk(t, rawPDF(objs...))
	t.Logf("err=%v allocated=%d MiB took=%v", err, alloc>>20, took)
	if err == nil || !strings.Contains(err.Error(), "pairs") || alloc > 128<<20 || took > 10*time.Second {
		t.Errorf("err=%v alloc=%d MiB took=%v, want the pair bound", err, alloc>>20, took)
	}
}

// The (font, page) pair bound, reached with fewer steps than the step bound.
func TestFontsPairBoundRefuses(t *testing.T) {
	rows, err, alloc, took := measuredWalk(t, sharedFontsPDF(1500, 1000))
	t.Logf("rows=%d err=%v allocated=%d MiB took=%v", len(rows), err, alloc>>20, took)
	if err == nil || !strings.Contains(err.Error(), "pairs") {
		t.Errorf("err = %v, want the pair bound", err)
	}
	if alloc > 96<<20 || took > 10*time.Second {
		t.Errorf("allocated %d MiB in %v", alloc>>20, took)
	}
}

// chainOfForms is a page whose font sits depth forms down.
func chainOfForms(depth int) []byte {
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Resources << /XObject << /A 4 0 R >> >> >>"}
	for i := 0; i < depth; i++ {
		n := 5 + i
		if i == depth-1 {
			objs = append(objs, streamObj(fmt.Sprintf("/Subtype /Form /Resources << /Font << /F %d 0 R >> >>", n), ""))
		} else {
			objs = append(objs, streamObj(fmt.Sprintf("/Subtype /Form /Resources << /XObject << /A %d 0 R >> >>", n), ""))
		}
	}
	objs = append(objs, "<< /Type /Font /Subtype /Type1 /BaseFont /Deep >>")
	return rawPDF(objs...)
}

// The depth bound refuses, like the others: a font past it must not print as
// if the file held no more.
func TestFontsTheDepthBoundRefuses(t *testing.T) {
	doc, _ := reader.Open(chainOfForms(maxFontDepth))
	if rows, err := walkFonts(doc, 1, 0); err != nil || len(rows) != 1 {
		t.Errorf("at the bound: rows=%d err=%v, want the font", len(rows), err)
	}
	doc, _ = reader.Open(chainOfForms(maxFontDepth + 1))
	if _, err := walkFonts(doc, 1, 0); err == nil {
		t.Errorf("past the bound: no refusal")
	}
	p := writeFontsTemp(t, "deep.pdf", chainOfForms(maxFontDepth+1))
	for _, a := range [][]string{{"fonts", p}, {"fonts", "-set", p}, {"fonts", "-json", p}} {
		// -set prints the refusal as an ERR line on stdout.
		if code, out, errOut := exec(a...); code != 1 || !strings.Contains(out+errOut, "giving up") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q, want a refusal", a, code, out, errOut)
		}
	}
}

// repairedMidWalk is a file whose font object has a wrong table entry: reading
// it makes the reader repair, which rebuilds the page list from the later
// definition of the page tree (one page, not two) in the middle of the walk.
func repairedMidWalk() []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	offs := map[int]int{}
	put := func(num int, body string) {
		offs[num] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	put(1, "<< /Type /Catalog /Pages 2 0 R >>")
	put(2, "<< /Type /Pages /Kids [3 0 R 5 0 R] /Count 2 >>")
	put(3, "<< /Type /Page /Parent 2 0 R /Resources << /Font << /F 4 0 R >> >> >>")
	put(4, "<< /Type /Font /Subtype /Type1 /BaseFont /OnPageOne >>")
	put(5, "<< /Type /Page /Parent 2 0 R /Resources << /Font << /F 6 0 R >> >> >>")
	put(6, "<< /Type /Font /Subtype /Type1 /BaseFont /OnPageTwo >>")
	fmt.Fprintf(&b, "2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n")
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 7\n0000000000 65535 f \n")
	for n := 1; n <= 6; n++ {
		o := offs[n]
		if n == 4 {
			o = offs[1] // the table sends object 4 to object 1's bytes
		}
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size 7 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", x)
	return b.Bytes()
}

// A page the walk can no longer read fails the verb: the page list changed
// under it, and what was printed would be a partial answer with exit 0.
func TestFontsAPageThatCannotBeReadFailsTheVerb(t *testing.T) {
	doc, err := reader.Open(repairedMidWalk())
	if err != nil {
		t.Fatal(err)
	}
	if _, werr := walkFonts(doc, 1, 0); werr == nil || !strings.Contains(werr.Error(), "page 2") {
		t.Errorf("walk error = %v, want one naming page 2", werr)
	}
	p := writeFontsTemp(t, "repair.pdf", repairedMidWalk())
	for _, a := range [][]string{{"fonts", p}, {"fonts", "-set", p}, {"fonts", "-json", p}} {
		if code, out, errOut := exec(a...); code != 1 || !strings.Contains(out+errOut, "page 2") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q, want a refusal naming page 2", a, code, out, errOut)
		}
	}
}

// A space in a font name must not split it inside -set.
func TestFontsSetEscapesTheSpace(t *testing.T) {
	b := rawPDF(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Resources << /Font << /F 4 0 R >> >> >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Two#20Words >>",
	)
	p := writeFontsTemp(t, "space.pdf", b)
	_, out, _ := exec("fonts", "-set", p)
	if !strings.Contains(out, `Two\x20Words`) || strings.Contains(out, "Two Words") {
		t.Errorf("-set = %q, want the space escaped", out)
	}
}

// TestEveryFontBoundSetsTheError is the static gate behind the depth bug of
// #127, the fourth time a refusal became per-item data or a silent cutoff: it
// walks fonts.go and requires that every `if` testing one of the maxFont*
// bounds assigns the walker's err in its body, so the verb fails.
func TestEveryFontBoundSetsTheError(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "fonts.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		ifs, ok := n.(*ast.IfStmt)
		if !ok {
			return true
		}
		var bounds []string
		ast.Inspect(ifs.Cond, func(c ast.Node) bool {
			if id, ok := c.(*ast.Ident); ok && strings.HasPrefix(id.Name, "maxFont") {
				bounds = append(bounds, id.Name)
			}
			return true
		})
		if len(bounds) == 0 {
			return true
		}
		sets := false
		ast.Inspect(ifs.Body, func(c ast.Node) bool {
			if as, ok := c.(*ast.AssignStmt); ok {
				for i, l := range as.Lhs {
					sel, ok := l.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "err" {
						continue
					}
					// err = nil clears a refusal: it is not one.
					if id, isID := as.Rhs[min(i, len(as.Rhs)-1)].(*ast.Ident); !isID || id.Name != "nil" {
						sets = true
					}
				}
			}
			return true
		})
		for _, b := range bounds {
			seen[b] = true
		}
		if !sets {
			t.Errorf("fonts.go:%d: the check of %v returns or continues without setting err: a refusal that is not an error is a silent success",
				fset.Position(ifs.Pos()).Line, bounds)
		}
		return true
	})
	for _, b := range []string{"maxFontDepth", "maxFontSteps", "maxFontRows", "maxFontPageRefs"} {
		if !seen[b] {
			t.Errorf("no check of %s found: the gate would pass without holding it", b)
		}
	}
}

// callName is the name a call is made through: f(...) or x.f(...).
func callName(c *ast.CallExpr) string {
	switch f := c.Fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	}
	return ""
}

// TestEveryWalkLoopIsCharged is the second half of the gate, for the bound that
// is ABSENT: a loop over a PDF container that nobody charged passes the check
// above, because there is no `if` to inspect. In the walker every dictionary
// and array is ranged through w.keys, w.elems or w.fontList, which spend the
// step budget; sortedKeys is reached through keys only; and the result of
// charge, which says the budget is spent, is never dropped.
func TestEveryWalkLoopIsCharged(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "fonts.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	line := func(n ast.Node) int { return fset.Position(n.Pos()).Line }
	charged := map[string]bool{"keys": true, "elems": true, "fontList": true}
	ranged, loops, keeps, rowsets := 0, 0, 0, 0
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		walks := fn.Name.Name == "walkFonts" || fn.Recv != nil && strings.Contains(fmt.Sprint(fn.Recv.List[0].Type.(*ast.StarExpr).X), "fontWalker")
		// The bytes a name carries are charged where the name is read: a
		// string(...) conversion in the walker is an argument of w.keep, and
		// escapeText is called by w.show only.
		keptArg := map[ast.Node]bool{}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if c, isCall := n.(*ast.CallExpr); isCall && callName(c) == "keep" {
				for _, a := range c.Args {
					keptArg[a] = true
				}
			}
			return true
		})
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch s := n.(type) {
			case *ast.AssignStmt:
				// A name that reaches a row (what is kept, then written) comes
				// from a literal, from keep (cut and charged) or from show (escaped
				// once), or from base, which is a kept name.
				if !walks || len(s.Lhs) != 1 || len(s.Rhs) != 1 {
					return true
				}
				sel, isSel := s.Lhs[0].(*ast.SelectorExpr)
				if !isSel || (sel.Sel.Name != "Name" && sel.Sel.Name != "Encoding") {
					return true
				}
				ok := false
				switch r := s.Rhs[0].(type) {
				case *ast.BasicLit:
					ok = true
				case *ast.Ident:
					ok = r.Name == "base"
				case *ast.CallExpr:
					n := callName(r)
					ok = n == "keep" || n == "show" || n == "encoding"
				}
				if !ok {
					t.Errorf("fonts.go:%d: a row's %s is set from something that is neither a literal, keep, show nor a kept base name", line(s), sel.Sel.Name)
				}
				rowsets++
			case *ast.ForStmt:
				// A counted loop over a PDF container escapes the range check:
				// it must stop at the walk's error, or spend the budget itself.
				if !walks {
					return true
				}
				stops := false
				if s.Cond != nil {
					ast.Inspect(s.Cond, func(m ast.Node) bool {
						if sel, isSel := m.(*ast.SelectorExpr); isSel && sel.Sel.Name == "err" {
							stops = true
						}
						if c, isCall := m.(*ast.CallExpr); isCall && callName(c) == "charge" {
							stops = true
						}
						return true
					})
				}
				if !stops {
					t.Errorf("fonts.go:%d: a for loop in %s that neither stops at w.err nor charges", line(s), fn.Name.Name)
				}
				loops++
			case *ast.RangeStmt:
				if !walks {
					return true
				}
				ranged++
				ok := false
				switch x := s.X.(type) {
				case *ast.CallExpr:
					sel, isSel := x.Fun.(*ast.SelectorExpr)
					ok = isSel && charged[sel.Sel.Name]
				case *ast.CompositeLit: // a fixed list
					ok = true
				case *ast.Ident: // the walker's own rows, not a PDF container
					ok = x.Name == "rows" || x.Name == "mine"
				case *ast.SelectorExpr:
					ok = x.Sel.Name == "rows" || x.Sel.Name == "names" // names: the two a row keeps
				}
				if !ok {
					t.Errorf("fonts.go:%d: a range in %s over something that is not charged (use w.keys, w.elems or w.fontList)", line(s), fn.Name.Name)
				}
			case *ast.ExprStmt:
				if c, isCall := s.X.(*ast.CallExpr); isCall {
					if sel, isSel := c.Fun.(*ast.SelectorExpr); isSel && sel.Sel.Name == "charge" {
						t.Errorf("fonts.go:%d: the result of charge is ignored: a spent budget would go on", line(s))
					}
				}
			case *ast.CallExpr:
				if id, isID := s.Fun.(*ast.Ident); isID && id.Name == "sortedKeys" && fn.Name.Name != "keys" {
					t.Errorf("fonts.go:%d: sortedKeys called from %s: only w.keys, which charges, may call it", line(s), fn.Name.Name)
				}
				if !walks {
					return true
				}
				if id, isID := s.Fun.(*ast.Ident); isID && id.Name == "string" && !keptArg[s] {
					t.Errorf("fonts.go:%d: a PDF name turned into a string in %s without w.keep, which cuts and charges it", line(s), fn.Name.Name)
				}
				if id, isID := s.Fun.(*ast.Ident); isID && (id.Name == "escapeText" || id.Name == "showText") && fn.Name.Name != "show" {
					t.Errorf("fonts.go:%d: %s called from %s: only w.show, which memoizes, may call it", line(s), id.Name, fn.Name.Name)
				}
				if callName(s) == "keep" {
					keeps++
				}
			}
			return true
		})
	}
	if rowsets < 5 {
		t.Errorf("only %d assignments of a row name found: the gate would pass without holding it", rowsets)
	}
	if loops < 1 || keeps < 3 {
		t.Errorf("%d for loops and %d keep calls found in the walker: the gate would pass without holding it", loops, keeps)
	}
	if ranged < 8 {
		t.Errorf("only %d ranges found in the walker: the gate would pass without holding it", ranged)
	}
}
