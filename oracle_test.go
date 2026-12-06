package ops

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-pdfkit/reader"
)

// The resource oracle (round 13). Rounds 7 to 13 each found a walk that costs
// more than the file that feeds it, and each fix bounded the NAMED walk: the
// next round found its neighbour. This test asks the question of the whole
// surface instead.
//
//  1. It ENUMERATES, from the non-test source, every exported function that
//     takes a PDF and every method of Doc and Filling. A new one is in no table
//     and so the test fails until it is driven, or exempted with a reason.
//  2. Every driven entry point runs on every seed, the repros of rounds 12 and
//     13 among them, and must allocate at most oracleK x file + oracleC and
//     finish in oracleWall.
//  3. A control takes one charge away and requires the oracle to go RED.

const (
	oracleK    = 64
	oracleC    = 32 << 20
	oracleWall = 15 * time.Second
)

// oracleSlack is room a seed is given beyond oracleC, with the reason. The
// outline walk is capped at a FIXED number of bookmarks (maxOutlineItems), not
// in proportion to the file: a 400-byte file may make 65536 of them, about
// 80 MB. That ceiling is a constant, and this is where it is written down.
var oracleSlack = map[string]int64{"r13-outline-shared-chain": 64 << 20}

// oracleMethodK is the multiplier of a method that writes something onto EVERY
// page. Its output is bounded by the output budget (64 units per input byte,
// about a byte each), and the allocation that makes that output is about twelve
// times it (measured: 9.7 MB written, 118 MB allocated, for a 172 KB file of
// 1000 pages whose resources each page copies), so the allocation bound is 1024.
var oracleMethodK = map[string]int64{
	"Doc.Bates": 1024, "Doc.PageNumbers": 1024, "Doc.Stamp": 1024,
	"Doc.Watermark": 1024, "Doc.OutlineText": 1024,
	// Round 15: Divide and Poster make rows x cols pages out of each page, and
	// Overlay and Underlay write the other file's page onto every page.
	"Doc.Divide": 1024, "Doc.Poster": 1024, "Doc.Overlay": 1024, "Doc.Underlay": 1024,
}

// oracleMethodSlack is room a method is given beyond oracleC, with the reason:
// it draws a page into a raster before it measures it, and that raster is
// bounded by the pixel cap of the renderer, not by the file (62 MB measured for
// a 1-page file of 1 KB), and Compare renders both documents the same way.
var oracleMethodSlack = map[string]int64{
	"Doc.Deskew": 64 << 20, "Doc.DeskewContext": 64 << 20, "Doc.DropBlank": 64 << 20,
	"Compare": 16 << 20,
	// OutlineText writes at most maxOutlineBytes (64 MiB, a constant and not a
	// share of the file) of paths and resources, charged page by page as they are
	// built; the allocation behind that output is about 2.4 times it (154 MB
	// measured for a 250-page file whose pages inherit one resource dictionary of
	// 2000 entries), so what it is given beyond the proportional bound is 128 MiB.
	"Doc.OutlineText": 128 << 20,
	// RecolourText inflates a page's content once and writes it back changed: the
	// inflating buffer grows by doubling (21 MB of allocation for 4 MB of content,
	// measured) and the rewritten copy is another.
	"Doc.RecolourText": 16 << 20,
}

// oracleSeed is one hostile file. Its size is what the bound is measured on.
type oracleSeed struct {
	name string
	file []byte
}

func oracleSeeds() []oracleSeed {
	var fan strings.Builder
	const fanOut, levels = 4, 14
	for l := 0; l < levels; l++ {
		n := 10 + l
		if l == levels-1 {
			fmt.Fprintf(&fan, "%d 0 obj<</Nums[0 <</S/D>>]>>endobj\n", n)
			break
		}
		fmt.Fprintf(&fan, "%d 0 obj<</Kids[%s]>>endobj\n", n, strings.Repeat(fmt.Sprintf("%d 0 R ", n+1), fanOut))
	}
	var runs strings.Builder
	for i := 0; i < 8000; i++ {
		if i%2 == 0 {
			runs.WriteString("0<</S/D>>")
		} else {
			runs.WriteString("4000<</S/D>>")
		}
	}
	return append([]oracleSeed{
		{"honest", r12Labelled(300, "<</Nums[0 <</S/r>>5 <</S/D/P(A-)>>]>>", "")},
		{"r12-tree-fan-out", r12Labelled(1, "10 0 R", fan.String())},
		{"r13-prefix-per-page", r13Prefixed(2000, 100_000, "/S/D")},
		{"r13-parse-quadratic", r13Prefixed(8, 20_000, "")},
		{"r13-outline-shared-chain", r13OutlineChain(6)},
		{"r13-runs-times-pages", r12Labelled(4000, "<</Nums["+runs.String()+"]>>", "")},
		{"r14-struct-direct-fan-out", r14DirectFanOut(18)},
		{"r14-reaches-pages-shared", r14ReachPerPage(1000, 1000)},
		{"r14-large-mcid", r14MarkPerPage(32)},
		{"r14-shared-title", r14OutlineSharedTitle(6, 4000)},
	}, r15Seeds()...)
}

// oracleDrivers: the entry points that read a file, each run on the bytes.
var oracleDrivers = map[string]func(file []byte) error{
	"Open":              func(f []byte) error { _, err := Open(f); return err },
	"OpenWithPassword":  func(f []byte) error { _, err := OpenWithPassword(f, "x"); return err },
	"FromDocument":      func(f []byte) error { return withReader(f, func(r *reader.Document) { FromDocument(r) }) },
	"FromXFA":           func(f []byte) error { return withReader(f, func(r *reader.Document) { _, _, _ = FromXFA(r) }) },
	"BlankPages":        func(f []byte) error { _, err := BlankPages(f, BlankOptions{}); return err },
	"BlankPagesContext": func(f []byte) error { _, err := BlankPagesContext(context.Background(), f, BlankOptions{}); return err },
	"Sign":              func(f []byte) error { _, err := Sign(f, SignOptions{}); return err },
	"Compare":           func(f []byte) error { _, err := Compare(f, f); return err },
	"SkewAngles":        func(f []byte) error { _, err := SkewAngles(f, DeskewOptions{}); return err },
	"SkewAnglesContext": func(f []byte) error {
		_, err := SkewAnglesContext(context.Background(), f, DeskewOptions{})
		return err
	},
	"OpenForm":             func(f []byte) error { _, _, err := OpenForm(f); return err },
	"OpenFormWithPassword": func(f []byte) error { _, _, err := OpenFormWithPassword(f, "x"); return err },
	"Filling.Bytes": func(f []byte) error {
		fl, _, err := OpenForm(f)
		if err != nil || fl == nil {
			return nil
		}
		_, _ = fl.Bytes()
		return nil
	},
	"Doc.Bytes":       func(f []byte) error { return onDoc(f, func(d *Doc) { _, _ = d.Bytes() }) },
	"Doc.PageLabels":  func(f []byte) error { return onDoc(f, func(d *Doc) { d.PageLabels() }) },
	"Doc.Attachments": func(f []byte) error { return onDoc(f, func(d *Doc) { d.Attachments() }) },
	"Doc.Layers":      func(f []byte) error { return onDoc(f, func(d *Doc) { d.Layers() }) },
	"Doc.Links":       func(f []byte) error { return onDoc(f, func(d *Doc) { d.Links() }) },
	"Doc.Rotation":    func(f []byte) error { return onDoc(f, func(d *Doc) { _, _ = d.Rotation(0) }) },
	"Doc.PageBox":     func(f []byte) error { return onDoc(f, func(d *Doc) { _, _ = d.PageBox(0) }) },
	"Doc.Info":        func(f []byte) error { return onDoc(f, func(d *Doc) { d.Info() }) },
	"Doc.Protection":  func(f []byte) error { return onDoc(f, func(d *Doc) { d.Protection() }) },
	"Doc.Repaired":    func(f []byte) error { return onDoc(f, func(d *Doc) { d.Repaired() }) },
}

func withReader(f []byte, fn func(*reader.Document)) error {
	r, err := reader.Open(f)
	if err != nil {
		return nil // refusing a file is the bounded outcome
	}
	fn(r)
	return nil
}

func onDoc(f []byte, fn func(*Doc)) error {
	d, err := Open(f)
	if err != nil {
		return nil
	}
	fn(d)
	return nil
}

// oracleExempt: entry points with no walk of their own, each with the reason.
// A reason that stops being true is a defect: the test below checks the names,
// the reviewer checks the reasons.
var oracleExempt = map[string]string{}

func init() {
	const getter = "returns a field Open already built: no walk"
	for _, n := range []string{"PageCount", "Version", "OutlineSkipped", "UnreachedText"} {
		oracleExempt["Doc."+n] = getter
	}
	oracleExempt["Filling.Form"] = getter
	oracleExempt["Filling.Fill"] = "records one value in the form Open built; written by Filling.Bytes, which is driven"
	const recorder = "records the request in a field; the work is done by Doc.Bytes, which is driven"
	for _, n := range []string{"SetVersion", "SetInfo", "ClearInfo", "RemoveAnnotations", "Sanitize", "Flatten",
		"DropOutlines", "SetOutline", "Compress", "Encrypt", "Decrypt", "SetPageLabels", "SetMaxPixels",
		"Reverse", "SetLayerVisible", "AddLayer", "DropLayer"} {
		oracleExempt["Doc."+n] = recorder
	}
	const pages = "rearranges the page list Open built (bounded by Open); the file is read again only in Doc.Bytes, which is driven"
	for _, n := range []string{"Append", "Select", "Delete", "Move", "Rotate", "SetRotation", "Crop", "Resize",
		"Split", "SplitAt", "Interleave", "OnePage", "DuplexCollate", "Blank", "InsertBlank", "Turn", "Attach", "Detach"} {
		oracleExempt["Doc."+n] = pages
	}
	// The methods that read page content or build content while they run are
	// DRIVEN, in oracle_methods_test.go. OCR is the one that cannot be driven
	// without a trained recogniser, and says why its cost is bounded.
	oracleExempt["Doc.OCR"] = "needs a trained recogniser (nil is refused at the first line); its own cost is bounded before any page is drawn - the DPI is held between minOCRDPI and maxOCRDPI, MaxPixels is capped at MaxOCRPixels, a timeout and totalDraw end the run - and what it writes goes through Doc.Bytes, which is driven"
}

// oracleEntryPoints lists, from the source, what a caller can hand a PDF to.
func oracleEntryPoints(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	seen := map[string]bool{}
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, n, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || !fd.Name.IsExported() {
				continue
			}
			if fd.Recv != nil {
				if r := recvName(fd.Recv.List[0].Type); r == "Doc" || r == "Filling" {
					seen[r+"."+fd.Name.Name] = true
				}
				continue
			}
			if takesPDF(fd.Type.Params) {
				seen[fd.Name.Name] = true
			}
		}
	}
	var out []string
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func recvName(e ast.Expr) string {
	if s, ok := e.(*ast.StarExpr); ok {
		e = s.X
	}
	if id, ok := e.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

// takesPDF: a []byte or a *reader.Document among the parameters.
func takesPDF(params *ast.FieldList) bool {
	for _, p := range params.List {
		switch x := p.Type.(type) {
		case *ast.ArrayType:
			if id, ok := x.Elt.(*ast.Ident); ok && id.Name == "byte" {
				return true
			}
		case *ast.StarExpr:
			if sel, ok := x.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "Document" {
				return true
			}
		}
	}
	return false
}

// oracleIssue is the finding of the enumeration: empty when every entry point
// is accounted for.
func oracleIssue(points []string) string {
	var msg []string
	have := map[string]bool{}
	for _, p := range points {
		have[p] = true
		_, driven := oracleDrivers[p]
		_, exempt := oracleExempt[p]
		if !driven && !exempt {
			msg = append(msg, "new entry point "+p+" is neither driven nor exempted with a reason")
		}
		if driven && exempt {
			msg = append(msg, p+" is both driven and exempted")
		}
	}
	for n := range oracleDrivers {
		if !have[n] {
			msg = append(msg, "driver "+n+" names no entry point")
		}
	}
	for n := range oracleExempt {
		if !have[n] {
			msg = append(msg, "exemption "+n+" names no entry point")
		}
	}
	sort.Strings(msg)
	return strings.Join(msg, "; ")
}

func TestOracleEnumeratesTheSurface(t *testing.T) {
	points := oracleEntryPoints(t)
	if len(points) < 40 {
		t.Fatalf("only %d entry points found: the enumeration is blind", len(points))
	}
	if msg := oracleIssue(points); msg != "" {
		t.Fatal(msg)
	}
	// A new entry point must fail, an exemption with nothing behind it too.
	if oracleIssue(append(points, "Doc.Invented")) == "" {
		t.Fatal("an entry point nobody covered passed")
	}
	if oracleIssue(points[1:]) == "" {
		t.Fatal("a driver that names nothing passed")
	}
	// Doc.Bytes is the one that hid for twelve rounds.
	if _, ok := oracleDrivers["Doc.Bytes"]; !ok {
		t.Fatal("Doc.Bytes is not driven")
	}
}

// oracleRun returns what is wrong with running every driver on one seed, or "".
func oracleRun(seed oracleSeed) string {
	var bad []string
	names := make([]string, 0, len(oracleDrivers))
	for n := range oracleDrivers {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		drive := oracleDrivers[n]
		k := int64(oracleK)
		if m := oracleMethodK[n]; m > k {
			k = m
		}
		limit := k*int64(len(seed.file)) + oracleC + oracleSlack[seed.name] + oracleMethodSlack[n]
		alloc, wall := r13Alloc(func() { _ = drive(seed.file) })
		if alloc > limit || wall > oracleWall {
			bad = append(bad, fmt.Sprintf("%s on %s: %d B allocated (limit %d) in %v", n, seed.name, alloc, limit, wall))
		}
	}
	return strings.Join(bad, "; ")
}

func TestOracleEveryEntryPointIsBoundedByTheFile(t *testing.T) {
	if testing.Short() {
		t.Skip("the oracle runs every entry point on every seed")
	}
	for _, seed := range oracleSeeds() {
		if msg := oracleRun(seed); msg != "" {
			t.Errorf("%s", msg)
		}
	}
}

// The time of an honest document grows with its size: four times the pages must
// not cost sixteen times the time.
func TestOracleTimeIsProportionalToTheFile(t *testing.T) {
	timeOf := func(pages int) time.Duration {
		file := r12Labelled(pages, "<</Nums[0 <</S/D/P(A-)>>]>>", "")
		d, err := Open(file)
		if err != nil {
			t.Fatal(err)
		}
		best := time.Hour
		for i := 0; i < 3; i++ {
			start := time.Now()
			_, _ = d.Bytes()
			if w := time.Since(start); w < best {
				best = w
			}
		}
		return best
	}
	small, large := timeOf(20000), timeOf(80000)
	if small < 5*time.Millisecond {
		t.Skipf("%v is too short to compare", small)
	}
	if large > 12*small {
		t.Fatalf("4x the pages took %v against %v: not linear", large, small)
	}
}

// The control: take one charge away and the oracle must see it. Without this
// a bound that no seed can reach would pass forever.
func TestOracleControlGoesRedWithoutTheLabelCharge(t *testing.T) {
	seed := oracleSeeds()[2] // r13-prefix-per-page
	if msg := oracleRun(seed); msg != "" {
		t.Fatalf("the seed is already red with the charge in place: %s", msg)
	}
	defer func(v int) { labelWorkLimit = v }(labelWorkLimit)
	labelWorkLimit = 1 << 30
	if msg := oracleRun(seed); msg == "" {
		t.Fatal("the oracle stayed green with the label charge removed: it measures nothing")
	}
}

// The controls of round 14. The output budget is the root: with only it, and the
// guards of the two walks taken away, every r14 seed stays green (a walk nobody
// remembered is still bounded). With nothing, each goes red.
func TestOracleControlsOfRound14(t *testing.T) {
	var r14 []oracleSeed
	for _, s := range oracleSeeds() {
		if strings.HasPrefix(s.name, "r14-") {
			r14 = append(r14, s)
		}
	}
	if len(r14) != 4 {
		t.Fatalf("%d r14 seeds", len(r14))
	}
	saved := guards
	defer func() { guards = saved }()

	guards.budget, guards.direct, guards.roots = true, false, false
	for _, s := range r14 {
		if msg := oracleRun(s); msg != "" {
			t.Errorf("red with the output budget alone: %s", msg)
		}
	}
	guards.budget, guards.direct, guards.roots = false, false, false
	for _, s := range r14 {
		if msg := oracleRun(s); msg == "" {
			t.Errorf("%s stayed green with every guard removed: it measures nothing", s.name)
		}
	}
}
