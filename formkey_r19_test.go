package ops

import (
	"strings"
	"testing"

	"github.com/go-pdfkit/extract"
	"github.com/go-pdfkit/reader"
)

// r19Secrets counts the "secret" words a NUp of the page twice shows, after
// the page is selected twice and the second copy only is redacted (or not).
func r19Secrets(t *testing.T, redact bool) int {
	t.Helper()
	d, err := Open(secretPage(t, twoLines, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Select("1,1"); err != nil {
		t.Fatal(err)
	}
	if redact {
		r := overSecret()
		r.Page = 2
		if err := d.Redact(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.NUp(2); err != nil {
		t.Fatal(err)
	}
	out, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	rd, err := reader.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	text, err := extract.Text(rd, 1)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(text, "secret")
}

// The form cache is keyed by the page's source and number: a redacted copy of
// a page must never be served the form of an unredacted copy of the same page
// (formKey refuses a page with a pending rewrite).
func TestR19ARedactedCopyDoesNotShareTheFormOfAnUnredactedOne(t *testing.T) {
	if n := r19Secrets(t, false); n != 2 {
		t.Fatalf("control: the unredacted pair shows the word %d times, want 2", n)
	}
	if n := r19Secrets(t, true); n != 1 {
		t.Errorf("one copy redacted, one not: the word shows %d times, want 1", n)
	}
}
