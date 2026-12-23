package main

import (
	"bytes"
	"compress/zlib"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

// r17TwoPages writes a two-page file: page 1 says "Hello"; page 2's content
// decodes to 24 MiB, past the reader's per-operation delivery ceiling, so the
// reader REFUSES it.
func r17TwoPages(t *testing.T) string {
	t.Helper()
	deflate := func(b []byte) []byte {
		var z bytes.Buffer
		zw := zlib.NewWriter(&z)
		zw.Write(b)
		zw.Close()
		return z.Bytes()
	}
	wr := reader.NewWriter("1.7")
	pagesRef := wr.Reserve()
	font := wr.Add(reader.Dict{"Type": reader.Name("Font"), "Subtype": reader.Name("Type1"),
		"BaseFont": reader.Name("Helvetica")})
	res := reader.Dict{"Font": reader.Dict{"F1": font}}
	hello := wr.Add(&reader.Stream{Dict: reader.Dict{}, Raw: []byte("BT /F1 12 Tf 20 100 Td (Hello) Tj ET\n")})
	big := append([]byte("BT /F1 12 Tf 20 100 Td (Secret) Tj ET\n"), bytes.Repeat([]byte(" "), 24<<20)...)
	huge := wr.Add(&reader.Stream{Dict: reader.Dict{"Filter": reader.Name("FlateDecode")}, Raw: deflate(big)})
	p1 := wr.Add(reader.Dict{"Type": reader.Name("Page"), "Parent": pagesRef, "Resources": res, "Contents": hello})
	p2 := wr.Add(reader.Dict{"Type": reader.Name("Page"), "Parent": pagesRef, "Resources": res, "Contents": huge})
	wr.Put(pagesRef, reader.Dict{"Type": reader.Name("Pages"), "Kids": reader.Array{p1, p2},
		"Count":    reader.Integer(2),
		"MediaBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(200), reader.Integer(200)}})
	root := wr.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef})
	out, err := wr.Finish(reader.Dict{"Root": root})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "two.pdf")
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// ⛔ A page the reader refused is an error with a message, never a page that
// reads as empty with exit 0. `text`, `text -layout` and `text -json` used to
// drop the error and exit 0 with some of the pages and an empty stderr.
func TestZZR17TextOfRefusedPagesIsEmptyExitZero(t *testing.T) {
	in := r17TwoPages(t)
	for _, args := range [][]string{
		{"text", in},
		{"text", "-layout", in},
		{"text", "-json", in},
		{"text", "-json", "-layout", in},
	} {
		code, _, msg := exec(args...)
		if code == 0 {
			t.Errorf("%v: exit 0 with a page the reader refused", args)
		}
		if !strings.Contains(msg, "page 2") {
			t.Errorf("%v: stderr does not name the page: %q", args, msg)
		}
	}
	// The page that CAN be read, asked for alone, still reads.
	if code, out, msg := exec("text", "-pages", "1", in); code != 0 || !strings.Contains(out, "Hello") {
		t.Errorf("page 1 alone: code %d out %q err %q", code, out, msg)
	}
}

func TestZZR17ImagesOfRefusedPageIsAnError(t *testing.T) {
	in := r17TwoPages(t)
	if code, _, msg := exec("images", "-pages", "2", in, filepath.Join(t.TempDir(), "img")); code == 0 {
		t.Errorf("images: exit 0 with a page the reader refused (err %q)", msg)
	}
}
