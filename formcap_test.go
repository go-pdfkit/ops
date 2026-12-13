package ops

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

// formWithFields is a one-page file whose form holds n fields, each one a widget
// on the page.
func formWithFields(n int) []byte {
	var b strings.Builder
	var refs strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&refs, "%d 0 R ", 10+i)
	}
	b.WriteString("%PDF-1.7\n1 0 obj<</Type/Catalog/Pages 2 0 R/AcroForm<</Fields[" + refs.String() + "]>>>>endobj\n")
	b.WriteString("2 0 obj<</Type/Pages/Count 1/Kids[3 0 R]>>endobj\n")
	b.WriteString("3 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 10 10]/Annots[" + refs.String() + "]>>endobj\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "%d 0 obj<</Type/Annot/Subtype/Widget/FT/Tx/T(f%d)/Rect[0 0 1 1]/P 3 0 R>>endobj\n", 10+i, i)
	}
	b.WriteString("trailer<</Root 1 0 R>>\n")
	return []byte(b.String())
}

func formFieldCount(t *testing.T, out []byte) int {
	t.Helper()
	src, err := reader.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	cat, _ := src.Catalog()
	form, ok := src.GetDict(cat, "AcroForm")
	if !ok {
		return 0
	}
	fields, _ := reader.ToArray(resolve(src, form.Get("Fields")))
	return len(fields)
}

// ⛔ A form with more fields than the walk may visit is an ERROR on the write: it
// was rewritten with the first 65536 and every widget still on the page.
func TestFormPastTheFieldCapFailsTheWrite(t *testing.T) {
	d, err := Open(formWithFields(maxTreeNodes + 1))
	if err != nil {
		t.Fatal(err)
	}
	if _, werr := d.Bytes(); !errors.Is(werr, errFormTooLarge) {
		t.Fatalf("the write truncated the form without an error: err=%v", werr)
	}
}

// A form of exactly the cap keeps every field.
func TestFormAtTheFieldCapKeepsEveryField(t *testing.T) {
	d, err := Open(formWithFields(maxTreeNodes))
	if err != nil {
		t.Fatal(err)
	}
	out, werr := d.Bytes()
	if werr != nil {
		t.Fatal(werr)
	}
	if got := formFieldCount(t, out); got != maxTreeNodes {
		t.Fatalf("kept %d fields of %d", got, maxTreeNodes)
	}
}
