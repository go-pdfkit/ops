package ops

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// r18Pictures: n pages sharing ONE content stream that says a word and draws
// ONE shared gray picture of `decoded` bytes (deflated zeros).
func r18Pictures(n, decoded int) []byte {
	w := 1024
	h := decoded / w
	z := r16Deflate(make([]byte, w*h))
	var img bytes.Buffer
	fmt.Fprintf(&img, "7 0 obj<</Type/XObject/Subtype/Image/Width %d/Height %d/BitsPerComponent 8/ColorSpace/DeviceGray/Filter/FlateDecode/Length %d>>stream\n", w, h, len(z))
	img.Write(z)
	img.WriteString("\nendstream endobj\n")
	content := []byte("BT /F1 9 Tf 1 0 0 1 1 1 Tm (hello) Tj ET q 9 0 0 9 0 0 cm /Im1 Do Q\n")
	res := "/Resources<</Font<</F1<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>>>/XObject<</Im1 7 0 R>>>>"
	return r16Gen(n, [][]byte{content}, img.String(), res, func(i int) string { return "/Contents 5 0 R" })
}

// Compare reads the pictures of every paired page inside the one operation the
// words are read in: the delivery ceiling of a 69 KB file is a few MiB, and a
// scope per page let it decode 71 GB with err=nil.
func TestR18CompareStaysWithinOneCeiling(t *testing.T) {
	file := r18Pictures(200, 7<<20)
	var err error
	alloc, _ := r13Alloc(func() { _, err = Compare(file, file) })
	if err == nil && alloc > r16Bound(len(file)) {
		t.Errorf("%d B of file: Compare allocated %d B (%.0fx the file) and succeeded", len(file), alloc, float64(alloc)/float64(len(file)))
	}
}

// What a composed document reads is held with the rest of its sources, so
// writing it again is another operation and not a lifetime sum.
func TestR18AComposedDocumentCanBeWrittenAgain(t *testing.T) {
	d, err := Open(r17Inked(4, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.NUp(2); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 12; i++ {
		if _, err := d.Bytes(); err != nil {
			t.Fatalf("write %d of an NUp document refused: %v", i, err)
		}
	}
}

// pageReaders are the calls that read a page of a document; a loop that makes
// one of them is a whole-document operation, and the ceiling it is read under
// is the document's, so the function that loops must hold the operation (or be
// called with it held, which its entry says).
var pageReaders = map[string]bool{
	"Page": true, "PageContent": true, "PageOperations": true,
	"extractText": true, "extractImages": true,
	"Text": true, "Images": true, "Tables": true, "Runs": true, "Words": true,
}

// holders are the calls that open the scope a loop is read in.
var holders = map[string]bool{"HoldOperation": true, "beginOperation": true, "eachPage": true}

// heldByCaller lists the functions that loop over pages and read none of them
// under a hold of their own, with who holds for them. A new entry is a decision
// that something else holds, not a way to silence the check.
var heldByCaller = map[string]string{
	"FromDocument": "reads each page's tree entry and /Rotate, which is structure the open already charged to the structure account; it decodes no content stream",
	"runInfo":      "reads each page's /MediaBox from the page tree; it decodes no content stream",
	"Links":        "reads each page's /Annots dictionaries from the tree; it decodes no content stream",
	"floorAbove":   "follows /Contents, /Resources and /Annots references for their /StructParents numbers; it decodes no stream",
	"encodeIn":     "its Text is the font's code table (256 codes), not a page's text",
}

// No source of the package or of the command decodes or scans through the
// reader's package-level functions: they are charged to nothing. Every decode
// goes through a Document method, charged to the document's delivery ceiling.
func TestNoPackageLevelDecodeIsCalled(t *testing.T) {
	var files []string
	for _, pat := range []string{"*.go", filepath.Join("cmd", "pdfops", "*.go")} {
		m, err := filepath.Glob(pat)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, m...)
	}
	forbidden := []string{
		"reader.Decode(", "reader.DecodeRecovering(", "reader.DecodeRecoveringBudget(",
		"reader.DecodeBudgeted(", "reader.DecodeRecoveringLimit(", "reader.DecodeStream(",
		"reader.DecodeStreamRecovering(", "reader.OperationsBudget(", "reader.NewContentScanner(",
	}
	checked := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for _, bad := range forbidden {
			if bytes.Contains(src, []byte(bad)) {
				t.Errorf("%s calls %s: use the Document method, charged to the ceiling", f, bad)
			}
		}
	}
	if checked < 20 {
		t.Fatalf("only %d sources checked", checked)
	}
}

func calledNames(n ast.Node) map[string]bool {
	out := map[string]bool{}
	ast.Inspect(n, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			switch f := c.Fun.(type) {
			case *ast.Ident:
				out[f.Name] = true
			case *ast.SelectorExpr:
				out[f.Sel.Name] = true
			}
		}
		return true
	})
	return out
}

func loopsReadingPages(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		switch n.(type) {
		case *ast.ForStmt, *ast.RangeStmt:
			for name := range calledNames(n) {
				if pageReaders[name] {
					found = true
				}
			}
		}
		return !found
	})
	return found
}

// No function of the package, or of the command, loops over pages reading them
// without a hold: a whole-document operation that iterates pages without one
// gets a fresh ceiling per page, which is the defect of round 18 (Compare, the
// images and tables commands).
func TestNoWholeDocumentLoopRunsWithoutAHold(t *testing.T) {
	var files []string
	for _, pat := range []string{"*.go", filepath.Join("cmd", "pdfops", "*.go")} {
		m, err := filepath.Glob(pat)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, m...)
	}
	fset := token.NewFileSet()
	checked := 0
	var bad []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, f, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			checked++
			if !loopsReadingPages(fn.Body) {
				continue
			}
			held := false
			for name := range calledNames(fn.Body) {
				if holders[name] {
					held = true
				}
			}
			if _, ok := heldByCaller[fn.Name.Name]; !held && !ok {
				bad = append(bad, f+":"+fn.Name.Name)
			}
		}
	}
	if checked < 200 {
		t.Fatalf("only %d functions checked", checked)
	}
	sort.Strings(bad)
	for _, b := range bad {
		t.Errorf("%s loops over pages and reads them with no hold of its own", b)
	}
}
