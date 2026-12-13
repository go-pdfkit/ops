package ops

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

// r17Inked: n pages, each with its OWN content stream that paints the whole
// page black and is padded to `decoded` bytes.
func r17Inked(n, decoded int) []byte {
	streams := make([][]byte, n)
	for i := range streams {
		s := []byte(fmt.Sprintf("0 0 9 9 re f %% %d\n", i))
		streams[i] = append(s, bytes.Repeat([]byte(" "), decoded)...)
	}
	return r16Gen(n, streams, "", "", func(i int) string { return fmt.Sprintf("/Contents %d 0 R", 5+i) })
}

// r17OneHuge: n solid-black pages, the second one's content padded past the
// delivery ceiling (32 x file + 8 MiB) while the file stays small.
func r17OneHuge(n int) []byte {
	streams := make([][]byte, n)
	for i := range streams {
		pad := 4 << 10
		if i == 1 {
			pad = 12 << 20
		}
		s := []byte(fmt.Sprintf("0 0 9 9 re f %% %d\n", i))
		streams[i] = append(s, bytes.Repeat([]byte(" "), pad)...)
	}
	return r16Gen(n, streams, "", "", func(i int) string { return fmt.Sprintf("/Contents %d 0 R", 5+i) })
}

// ⛔ A page the reader's budget refused is NOT a blank page. Unrefused, nothing
// is blank and nothing is dropped; refused, the answer is an ERROR, never
// "blank".
func TestZZR17RefusedPageReadsAsBlank(t *testing.T) {
	control := r17Inked(3, 4<<10)
	if blank, err := BlankPages(control, BlankOptions{}); err != nil || len(blank) != 0 {
		t.Fatalf("3 solid black pages: blank=%v err=%v", blank, err)
	}
	file := r17OneHuge(3)
	if blank, err := BlankPages(file, BlankOptions{}); err == nil {
		t.Fatalf("BlankPages: refused page read as blank=%v err=nil", blank)
	}

	d, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	dropped, derr := d.DropBlank(BlankOptions{})
	if derr == nil {
		t.Fatalf("pages the reader refused were read as blank: dropped=%v err=nil", dropped)
	}
	if len(dropped) != 0 {
		t.Errorf("DropBlank dropped %v while failing", dropped)
	}
}

// NUp packs each page as a form; a page it could not read must fail the write,
// not become a sheet with nothing on it.
func TestZZR17NUpPacksRefusedPagesEmpty(t *testing.T) {
	file := r17OneHuge(4)
	d, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	nerr := d.NUp(2)
	out, werr := d.Bytes()
	if nerr == nil && werr == nil {
		t.Fatalf("NUp wrote %d bytes of sheets built from a page it could not read", len(out))
	}
	if err := errors.Join(nerr, werr); !strings.Contains(err.Error(), "read") && !errors.Is(err, reader.ErrOverBudget) {
		t.Errorf("the refusal was not carried: %v", err)
	}
}

// The delivery ceiling is a bound on ONE operation. A page read again by a
// later operation (a viewer zooming) must not run out for what it was read for
// before: the same page, read through ops many times, is the same answer.
func TestZZR17CeilingIsPerOperation(t *testing.T) {
	file := r17Inked(1, 1<<20)
	d, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		blank, err := d.DropBlank(BlankOptions{})
		if err != nil || len(blank) != 0 {
			t.Fatalf("operation %d: dropped=%v err=%v", i+1, blank, err)
		}
		if _, err := d.Bytes(); err != nil {
			t.Fatalf("write %d: %v", i+1, err)
		}
	}
}

// A refused attachment is an ERROR on a rewrite, never an attachment that is
// missing from the output.
func TestZZR17RewriteDropsRefusedAttachment(t *testing.T) {
	defer func(v int64) { maxAttachmentBytes = v }(maxAttachmentBytes)
	shipped := maxAttachmentBytes
	body := strings.Repeat("x", 1000)
	in := twoFiles(t, body, body)
	d, err := Open(in)
	if err != nil {
		t.Fatal(err)
	}
	maxAttachmentBytes = 1999
	out, err := d.Bytes()
	maxAttachmentBytes = shipped
	if err == nil {
		t.Fatalf("a rewrite kept err=nil with %d bytes out; the attachment that did not fit was dropped", len(out))
	}
	if !strings.Contains(err.Error(), "attachment") {
		t.Errorf("the error does not say which: %v", err)
	}
	// Under the shipped bound both are kept.
	if out, err = d.Bytes(); err != nil {
		t.Fatal(err)
	}
	d2, err := Open(out)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(d2.Attachments()); len(got) != 2 {
		t.Errorf("both attachments should have been kept: %v", got)
	}
}
