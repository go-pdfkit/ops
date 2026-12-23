package ops

import (
	"errors"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

// ⛔ EVERY CONTENT SCANNER OF THIS PACKAGE IS THE DOCUMENT'S. The reader trial
// decodes a filtered inline image while it scans, and a scanner made by the
// package-level constructor was charged to no ceiling (2.5 KB of content,
// 5 GB). One the budget stopped is an error, never a page read to the middle.

// recolourContent is the test-side spelling of recolourIn: a document of no
// pages and the default budget, for content that decodes nothing.
func recolourContent(data []byte, colour [3]float64) ([]byte, int) {
	d, err := reader.Open(buildDocT())
	if err != nil {
		panic(err)
	}
	out, unreached, err := recolourIn(d, data, colour)
	if err != nil {
		panic(err)
	}
	return out, unreached
}

func buildDocT() []byte {
	w := reader.NewWriter("1.7")
	pagesRef := w.Reserve()
	page := w.Add(reader.Dict{"Type": reader.Name("Page"), "Parent": pagesRef})
	w.Put(pagesRef, reader.Dict{"Type": reader.Name("Pages"), "Kids": reader.Array{page}, "Count": reader.Integer(1)})
	root := w.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef})
	out, err := w.Finish(reader.Dict{"Root": root})
	if err != nil {
		panic(err)
	}
	return out
}

// r19Bomb is an inline image whose filters inflate to far more than the small
// per-filter limit the tests set on the document.
func r19Bomb(t *testing.T) string {
	t.Helper()
	data := r17Deflate(r17Deflate(make([]byte, 256<<10)))
	return "BI /W 1 /H 1 /CS /G /BPC 8 /F [/Fl /Fl] ID " + string(data) + " EI\n"
}

// r19Held opens a one-page document whose reader refuses a decode past 4 KiB.
func r19Held(t *testing.T, content string, build func(w *reader.Writer, res reader.Dict)) *Doc {
	t.Helper()
	if build == nil {
		build = stdFont
	}
	d, err := Open(buildDoc(t, 1, content, build, nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range d.pages {
		p.src.SetDecodeBudget(reader.DecodeBudget{Limit: 4 << 10})
	}
	return d
}

func TestR19RecolourOfAScanTheBudgetStoppedIsAnError(t *testing.T) {
	d := r19Held(t, "BT /F1 12 Tf (x) Tj ET\n"+r19Bomb(t), nil)
	if err := d.RecolourText("1", 0, 0, 1); err != nil {
		t.Fatal(err)
	}
	out, err := d.Bytes()
	if !errors.Is(err, reader.ErrOverBudget) {
		t.Fatalf("a recolouring of content the budget stopped: err=%v (%d bytes)", err, len(out))
	}
}

func TestR19OutlineOfAScanTheBudgetStoppedIsAnError(t *testing.T) {
	d := r19Held(t, "BT /F1 12 Tf (x) Tj ET\n"+r19Bomb(t), nil)
	if err := d.OutlineText("1"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Bytes(); !errors.Is(err, ErrOutlineTooLarge) || !errors.Is(err, reader.ErrOverBudget) {
		t.Fatalf("outlined text in content the budget stopped: err=%v", err)
	}
}

func TestR19OutlineOfAType3GlyphTheBudgetStoppedIsAnError(t *testing.T) {
	d := r19Held(t, "BT /F1 12 Tf (A) Tj ET", type3Font("1000 0 d0 "+r19Bomb(t)+" 0 0 5 5 re f"))
	if err := d.OutlineText("1"); err != nil {
		t.Fatal(err)
	}
	// The page's own scan sees the same spent budget and would answer with the
	// same two errors, so the words of the glyph's refusal are what hold it.
	if _, err := d.Bytes(); !errors.Is(err, ErrOutlineTooLarge) || !errors.Is(err, reader.ErrOverBudget) ||
		!strings.Contains(err.Error(), "a Type 3 glyph passed the document's budget") {
		t.Fatalf("a Type 3 glyph the budget stopped: err=%v", err)
	}
}
