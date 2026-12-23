package ops

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

// r17Fan is a tree whose every node names the next one four times: far more
// visits than maxTreeNodes, in a few hundred bytes. Object 10 is the root.
func r17Fan(leaf string) string {
	var fan strings.Builder
	const fanOut, levels = 4, 14
	for l := 0; l < levels; l++ {
		n := 10 + l
		if l == levels-1 {
			fmt.Fprintf(&fan, "%d 0 obj%s\nendobj\n", n, leaf)
			break
		}
		fmt.Fprintf(&fan, "%d 0 obj<</Kids[%s]>>endobj\n", n, strings.Repeat(fmt.Sprintf("%d 0 R ", n+1), fanOut))
	}
	return fan.String()
}

// r17Cat is a one-page file whose catalogue carries `entries`, plus extra objects.
func r17Cat(entries, extra string) []byte {
	return []byte("%PDF-1.7\n1 0 obj<</Type/Catalog/Pages 2 0 R" + entries + ">>endobj\n" +
		"2 0 obj<</Type/Pages/Count 1/Kids[3 0 R]>>endobj\n" +
		"3 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 10 10]>>endobj\n" + extra +
		"trailer<</Root 1 0 R>>\n")
}

// ⛔ A /PageLabels tree too large to read is an ERROR on the write; the labels
// were dropped without a word.
func TestZZR17PageLabelsTooLargeFailTheWrite(t *testing.T) {
	d, err := Open(r17Cat("/PageLabels 10 0 R", r17Fan("<</Nums[0 <</S/D>>]>>")))
	if err != nil {
		t.Fatal(err)
	}
	// The listing has no error to give: it reads none, and the write is where
	// the refusal is reported.
	if got := d.PageLabels(); len(got) != 0 {
		t.Errorf("the listing read labels from an unreadable tree: %q", got)
	}
	if _, werr := d.Bytes(); !errors.Is(werr, errLabelsTooMany) {
		t.Fatalf("the write dropped labels it could not read: err=%v", werr)
	}
}

// The work bound (a prefix copied into every label) is an error too.
func TestZZR17PageLabelWorkLimitFailsTheWrite(t *testing.T) {
	defer func(v int) { labelWorkLimit = v }(labelWorkLimit)
	labelWorkLimit = 8
	file := r12Labelled(50, "<</Nums[0 <</S/D/P(A-)>>]>>", "")
	d, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, werr := d.Bytes(); !errors.Is(werr, errLabelsTooMany) {
		t.Fatalf("err=%v", werr)
	}
	// Under the shipped bound the same file writes.
	labelWorkLimit = maxLabelWork
	d, err = Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, werr := d.Bytes(); werr != nil {
		t.Fatal(werr)
	}
}

// ⛔ An /EmbeddedFiles tree too large to read is an error on a rewrite, not a
// document that quietly lost the files the rest of the tree held.
func TestZZR17EmbeddedFilesTreeTooLargeIsAnError(t *testing.T) {
	file := r17Cat("/Names<</EmbeddedFiles 10 0 R>>", r17Fan("<</Names[]>>"))
	src, err := reader.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readAttachments(src); err == nil || !strings.Contains(err.Error(), "name tree") {
		t.Fatalf("err=%v", err)
	}
	d, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, werr := d.Bytes(); werr == nil {
		t.Fatal("a rewrite of a tree it could not read succeeded")
	}
	if got := d.Attachments(); len(got) != 0 {
		t.Errorf("listing: %v", got)
	}
}

// ⛔ A name looked for in a /Dests tree the walk could not finish is not "no
// such name": it is an error, and the write fails.
func TestZZR17DestinationTreeTooLargeFailsTheWrite(t *testing.T) {
	file := r17Cat("/Names<</Dests 10 0 R>>", r17Fan("<</Names[]>>"))
	src, err := reader.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	c := destCache{}
	_, ok, lerr := lookupNamedDestination(src, "missing", c)
	if ok || !errors.Is(lerr, errDestinationsTooMany) {
		t.Fatalf("ok=%v err=%v", ok, lerr)
	}
	// Built ONCE: the second lookup is answered by the same index.
	first := c.of(src)
	if _, _, err := lookupNamedDestination(src, "other", c); !errors.Is(err, errDestinationsTooMany) {
		t.Fatalf("err=%v", err)
	}
	if c.of(src) != first || len(c) != 1 {
		t.Errorf("the index was rebuilt: %d entries", len(c))
	}

	d, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if out, st := d.remapDestination(nil, src, reader.String("missing"), nil); out != nil || st != destUnusable {
		t.Fatalf("out=%v status=%v", out, st)
	}
	if !errors.Is(d.redactErr, errDestinationsTooMany) {
		t.Errorf("the write will not fail: %v", d.redactErr)
	}
}

// A name that is found is found even in a tree that ran out of budget; a name
// in the old /Dests dictionary too; and an absent name in a complete tree is
// simply absent, with no error.
func TestZZR17DestinationLookupFindsAndAbsence(t *testing.T) {
	file := r17Cat("/Names<</Dests<</Names[(here)[3 0 R/Fit]]>>>>/Dests<</old[3 0 R/Fit]>>", "")
	src, err := reader.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	c := destCache{}
	for _, name := range []string{"here", "old"} {
		if o, ok, err := lookupNamedDestination(src, name, c); !ok || err != nil || o == nil {
			t.Errorf("%s: ok=%v err=%v", name, ok, err)
		}
	}
	if _, ok, err := lookupNamedDestination(src, "absent", c); ok || err != nil {
		t.Errorf("absent: ok=%v err=%v", ok, err)
	}
	// A first repeated name wins.
	dup := r17Cat("/Names<</Dests<</Names[(x)[3 0 R/Fit](x)[3 0 R/XYZ]]>>>>", "")
	src2, err := reader.Open(dup)
	if err != nil {
		t.Fatal(err)
	}
	o, ok, _ := lookupNamedDestination(src2, "x", destCache{})
	arr, _ := reader.ToArray(o)
	if !ok || len(arr) != 2 {
		t.Errorf("the first of a repeated name must win: %v", o)
	}
}
