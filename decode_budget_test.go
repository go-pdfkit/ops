// Copyright (c) 2026, the go-pdfkit/ops authors
// All rights reserved.
//
// SPDX-License-Identifier: BSD-3-Clause

package ops

import (
	"bytes"
	"compress/zlib"
	"errors"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

func deflated(t *testing.T, body string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zlib.NewWriter(&b)
	if _, err := zw.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// twoFiles builds a document carrying two Flate-compressed files.
func twoFiles(t *testing.T, a, b string) []byte {
	t.Helper()
	w := reader.NewWriter("1.7")
	pagesRef := w.Reserve()
	page := w.Add(reader.Dict{"Type": reader.Name("Page"), "Parent": pagesRef,
		"Contents": w.Add(&reader.Stream{Dict: reader.Dict{}, Raw: []byte("page 1")})})
	w.Put(pagesRef, reader.Dict{"Type": reader.Name("Pages"), "Kids": reader.Array{page},
		"Count":    reader.Integer(1),
		"MediaBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(100), reader.Integer(200)}})
	var names reader.Array
	for _, f := range []struct{ name, body string }{{"a.bin", a}, {"b.bin", b}} {
		stream := w.Add(&reader.Stream{Dict: reader.Dict{"Type": reader.Name("EmbeddedFile"),
			"Filter": reader.Name("FlateDecode")}, Raw: deflated(t, f.body)})
		spec := w.Add(reader.Dict{"Type": reader.Name("Filespec"), "F": reader.String(f.name),
			"EF": reader.Dict{"F": stream}})
		names = append(names, reader.String(f.name), spec)
	}
	tree := w.Add(reader.Dict{"Names": names})
	root := w.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef,
		"Names": w.Add(reader.Dict{"EmbeddedFiles": tree})})
	out, err := w.Finish(reader.Dict{"Root": root})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func names(as []Attachment) []string {
	var out []string
	for _, a := range as {
		out = append(out, a.Name)
	}
	return out
}

// Every attachment is kept, so the bound is on all of them together: two files
// that each fit are not both read when they do not fit together.
func TestAttachmentsAreBoundedTogether(t *testing.T) {
	defer func(v int64) { maxAttachmentBytes = v }(maxAttachmentBytes)
	body := strings.Repeat("x", 1000)
	d, err := Open(twoFiles(t, body, body))
	if err != nil {
		t.Fatal(err)
	}
	maxAttachmentBytes = 2000
	if got := names(d.Attachments()); len(got) != 2 {
		t.Fatalf("two files that fit together: %v", got)
	}
	maxAttachmentBytes = 1999
	if got := names(d.Attachments()); len(got) != 1 || got[0] != "a.bin" {
		t.Fatalf("a bound under their sum: %v", got)
	}
	maxAttachmentBytes = 999
	if got := names(d.Attachments()); len(got) != 0 {
		t.Fatalf("a bound under one file: %v", got)
	}
}

func TestDecodeWithinWantsRoom(t *testing.T) {
	d, err := Open(withFile(t, "f", "", "abc"))
	if err != nil {
		t.Fatal(err)
	}
	src := d.pages[0].src
	st := &reader.Stream{Dict: reader.Dict{"Filter": reader.Name("FlateDecode")}, Raw: deflated(t, "abc")}
	for _, limit := range []int64{0, -5} {
		if _, _, err := decodeWithin(src, st, limit); !errors.Is(err, reader.ErrOverBudget) {
			t.Errorf("limit %d: %v", limit, err)
		}
	}
	if _, _, err := decodeWithin(src, st, 2); !errors.Is(err, reader.ErrOverBudget) {
		t.Errorf("limit under the output: %v", err)
	}
	if b, _, err := decodeWithin(src, st, 3); err != nil || string(b) != "abc" {
		t.Errorf("room for exactly the stream: %q %v", b, err)
	}
}

// The stricter of the document's limit and the caller's applies, whichever it is.
func TestDecodeWithinTakesTheStricterLimit(t *testing.T) {
	d, err := Open(withFile(t, "f", "", "abc"))
	if err != nil {
		t.Fatal(err)
	}
	src := d.pages[0].src
	was := src.DecodeBudget()
	defer src.SetDecodeBudget(was)
	st := &reader.Stream{Dict: reader.Dict{"Filter": reader.Name("FlateDecode")}, Raw: deflated(t, strings.Repeat("y", 3000))}
	for _, c := range []struct{ doc, call int64 }{{1000, 5000}, {5000, 1000}} {
		b := was
		b.Limit = c.doc
		src.SetDecodeBudget(b)
		if _, _, err := decodeWithin(src, st, c.call); !errors.Is(err, reader.ErrOverBudget) {
			t.Errorf("document %d, caller %d: %v", c.doc, c.call, err)
		}
	}
	if b, _, err := decodeWithin(src, st, 5000); err != nil || len(b) != 3000 {
		t.Errorf("both limits above the output: %d %v", len(b), err)
	}
}

// A form that inflates past what outlining may read is refused as it inflates,
// not after it is held.
func TestAnOutlinedFormIsRefusedInFlight(t *testing.T) {
	defer func(v int) { maxOutlineBytes = v }(maxOutlineBytes)
	form := func(w *reader.Writer, res reader.Dict) {
		stdFont(w, res)
		res["XObject"] = reader.Dict{"Fm": w.Add(&reader.Stream{
			Dict: reader.Dict{"Subtype": reader.Name("Form"), "Filter": reader.Name("FlateDecode"),
				"BBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(9), reader.Integer(9)}},
			Raw: deflated(t, strings.Repeat("q Q ", 5000))})}
	}
	src := buildDoc(t, 1, "/Fm Do", form, nil)
	maxOutlineBytes = 1000
	if err := outlineErr(t, src, "1"); !errors.Is(err, ErrOutlineTooLarge) {
		t.Errorf("a form over the bound: %v", err)
	}
	maxOutlineBytes = 1 << 20
	if err := outlineErr(t, src, "1"); err != nil {
		t.Errorf("the same form within the bound: %v", err)
	}
}
