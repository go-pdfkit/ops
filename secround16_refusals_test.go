package ops

// Round-16 refusals, each held by a test that goes red without it.

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

// r16AnnotFile is one page whose /Annots names m indirect annotations.
func r16AnnotFile(m int) []byte {
	var f bytes.Buffer
	f.WriteString("%PDF-1.7\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n")
	f.WriteString("2 0 obj<</Type/Pages/Count 1/MediaBox[0 0 9 9]/Kids[3 0 R]>>endobj\n")
	f.WriteString("3 0 obj<</Type/Page/Parent 2 0 R/Annots 5 0 R>>endobj\n5 0 obj[")
	for i := 0; i < m; i++ {
		fmt.Fprintf(&f, "%d 0 R ", 2000+i)
	}
	f.WriteString("]endobj\n")
	for i := 0; i < m; i++ {
		fmt.Fprintf(&f, "%d 0 obj<</Subtype/Text/Contents(a)>>endobj\n", 2000+i)
	}
	f.WriteString("trailer<</Root 1 0 R>>\n")
	return f.Bytes()
}

func r16AnnotsSetup(t *testing.T, m int) (*Doc, *reader.Writer, reader.Dict, Page) {
	t.Helper()
	d, err := Open(r16AnnotFile(m))
	if err != nil {
		t.Fatal(err)
	}
	p := d.pages[0]
	src, err := p.src.Page(p.number)
	if err != nil {
		t.Fatal(err)
	}
	return d, reader.NewWriter(""), src, p
}

// A write that has run out of budget makes nothing: no array, no copies.
func TestR16AnnotsAreNotMadeOnceTheWriteIsSpent(t *testing.T) {
	d, w, src, p := r16AnnotsSetup(t, 3)
	w.SetBudget(0)
	w.Spend(1) // over: the write is spent
	if !w.Spent() {
		t.Fatal("the writer is not spent")
	}
	if out := d.copyAnnots(w, p, src, nil, newKeptAnnots()); len(out) != 0 {
		t.Fatalf("a spent write still made %d annotation(s)", len(out))
	}
}

// Past the annotation that spent the budget nothing more is made, and the
// array is not sized by the list (a list of 40000 costs no 40000 slots).
func TestR16AnnotsAreNotSizedByTheList(t *testing.T) {
	const m = 40000
	d, w, src, p := r16AnnotsSetup(t, m)
	w.SetBudget(annotBaseCost + annotEntryCost*2) // the first annotation only
	var out reader.Array
	alloc, _ := r13Alloc(func() { out = d.copyAnnots(w, p, src, nil, newKeptAnnots()) })
	if len(out) != 1 {
		t.Fatalf("made %d annotations, want exactly the one the budget paid for", len(out))
	}
	if !w.Spent() {
		t.Fatal("the writer should be spent")
	}
	if alloc > 64<<10 {
		t.Fatalf("sized or filled by the list: %d bytes allocated for %d entries", alloc, m)
	}
}

// A page that is only to be recoloured, in a document whose content passed its
// budget, is a refusal, not a page left as it was.
func TestR16RecolourPastTheContentBudgetIsRefused(t *testing.T) {
	file := r16Gen(1, [][]byte{r16Text(20 << 20)}, "", r16Font, func(int) string { return "/Contents 5 0 R" })
	d, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.RecolourText("all", 1, 0, 0); err != nil {
		t.Fatal(err)
	}
	_, err = d.Bytes()
	if err == nil {
		t.Fatal("a page whose content passed the budget was written as it was")
	}
	if !errors.Is(err, reader.ErrOverBudget) || !strings.Contains(err.Error(), "recoloured") {
		t.Fatalf("wrong refusal: %v", err)
	}
}
