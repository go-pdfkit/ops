package ops

import (
	"bytes"
	"compress/zlib"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/go-pdfkit/extract"
	"github.com/go-pdfkit/reader"
)

// r18Holds reports whether the file holds the word raw or inside any Flate
// stream found by scanning for zlib headers.
func r18Holds(out []byte, word string) (raw, inflated bool) {
	raw = bytes.Contains(out, []byte(word))
	for i := 0; i+2 < len(out); i++ {
		if out[i] != 0x78 {
			continue
		}
		zr, err := zlib.NewReader(bytes.NewReader(out[i:]))
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(zr, 1<<20))
		if bytes.Contains(b, []byte(word)) {
			inflated = true
		}
	}
	return
}

// r18Leaks says in which of three views a written file still holds "secret".
func r18Leaks(t *testing.T, out []byte) []string {
	t.Helper()
	var where []string
	raw, inflated := r18Holds(out, "secret")
	if raw {
		where = append(where, "raw")
	}
	if inflated {
		where = append(where, "inflated")
	}
	if rd, err := reader.Open(out); err == nil {
		text := ""
		for p := 1; p <= rd.PageCount(); p++ {
			s, _ := extract.Text(rd, p)
			text += s
		}
		if strings.Contains(text, "secret") {
			where = append(where, "extract.Text")
		}
	}
	return where
}

func r18Other(t *testing.T) *Doc {
	t.Helper()
	o, err := Open(secretPage(t, "BT /F1 10 Tf 20 180 Td (mark) Tj ET", nil))
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// r18Verbs holds, for every exported method of *Doc that can carry a page's
// content into the output, a closure that applies it to a document whose
// page has a pending redaction. A verb that refuses is fine; one that
// writes must not write the redacted words.
func r18Verbs(t *testing.T) map[string]func(d *Doc) error {
	box := [4]float64{0, 0, 100, 100}
	return map[string]func(d *Doc) error{
		"NUp":           func(d *Doc) error { return d.NUp(2) },
		"Booklet":       func(d *Doc) error { return d.Booklet() },
		"Poster":        func(d *Doc) error { return d.Poster(2, 2) },
		"Divide":        func(d *Doc) error { return d.Divide(2, 1) },
		"Overlay":       func(d *Doc) error { return d.Overlay(r18Other(t)) },
		"Underlay":      func(d *Doc) error { return d.Underlay(r18Other(t)) },
		"OnePage":       func(d *Doc) error { return d.OnePage() },
		"Interleave":    func(d *Doc) error { return d.Interleave(r18Other(t)) },
		"DuplexCollate": func(d *Doc) error { return d.DuplexCollate(1, false) },
		"Append":        func(d *Doc) error { d.Append(r18Other(t)); return nil },
		"Stamp":         func(d *Doc) error { return d.Stamp("1", Stamp{Text: "DRAFT"}) },
		"Watermark":     func(d *Doc) error { return d.Watermark("1", "DRAFT") },
		"PageNumbers":   func(d *Doc) error { return d.PageNumbers("1", "{n}") },
		"Bates":         func(d *Doc) error { return d.Bates("1", "X", 1, 4) },
		"Turn":          func(d *Doc) error { return d.Turn("1", 15) },
		"Rotate":        func(d *Doc) error { return d.Rotate("1", 90) },
		"SetRotation":   func(d *Doc) error { return d.SetRotation("1", 90) },
		"Crop":          func(d *Doc) error { return d.Crop("1", box) },
		"Resize":        func(d *Doc) error { return d.Resize("1", box) },
		"Select":        func(d *Doc) error { return d.Select("1") },
		"Reverse":       func(d *Doc) error { d.Reverse(); return nil },
		"Move":          func(d *Doc) error { return d.Move(1, 1) },
		"InsertBlank":   func(d *Doc) error { return d.InsertBlank(0) },
		"Compress":      func(d *Doc) error { d.Compress(); return nil },
		"Sanitize":      func(d *Doc) error { d.Sanitize(); return nil },
		"Flatten":       func(d *Doc) error { d.Flatten(); return nil },
		"Mark":          func(d *Doc) error { return d.Mark(Markup{Page: 1, Quads: []Quad{{}}}) },
		"AddNotes":      func(d *Doc) error { return d.AddNotes(Note{Page: 1, Contents: "n"}) },
		"AddFreeText":   func(d *Doc) error { return d.AddFreeText(FreeText{Page: 1, X1: 50, Y1: 20, Text: "n"}) },
		"AddShapes":     func(d *Doc) error { return d.AddShapes(Shape{Page: 1, X1: 5, Y1: 5}) },
		"AddInvisibleText": func(d *Doc) error {
			return d.AddInvisibleText(1, []Word{{Text: "w", Box: [4]float64{1, 1, 9, 9}}})
		},
		"Place":        func(d *Doc) error { return d.Place("1", Placement{Data: []byte("x")}) },
		"Picture":      func(d *Doc) error { return d.Picture([]byte("x"), 72) },
		"RecolourText": func(d *Doc) error { return d.RecolourText("1", 1, 0, 0) },
		"ReplaceText": func(d *Doc) error {
			return d.ReplaceText(TextEdit{Page: 1, Now: "x"})
		},
		"OutlineText": func(d *Doc) error { return d.OutlineText("1") },
		"SetOutline":  func(d *Doc) error { d.SetOutline([]Bookmark{{Title: "t", Page: 1}}); return nil },
		"Split": func(d *Doc) error {
			parts, err := d.Split(1)
			if err != nil {
				return err
			}
			return r18Each(t, parts)
		},
		"SplitAt": func(d *Doc) error {
			parts, err := d.SplitAt(1)
			if err != nil {
				return err
			}
			return r18Each(t, parts)
		},
		"Delete":    func(d *Doc) error { return d.Delete("2") },
		"Encrypt":   func(d *Doc) error { d.Encrypt(reader.Encryption{}); return nil },
		"DropBlank": func(d *Doc) error { _, err := d.DropBlank(BlankOptions{}); return err },
		"Deskew":    func(d *Doc) error { _, err := d.Deskew(DeskewOptions{}); return err },
	}
}

// r18Each writes every part and fails the test on a leak, since a verb that
// returns new documents hands the caller their bytes, not d's.
func r18Each(t *testing.T, parts []*Doc) error {
	t.Helper()
	for i, p := range parts {
		out, err := p.Bytes()
		if err != nil {
			continue
		}
		if w := r18Leaks(t, out); len(w) > 0 {
			t.Errorf("part %d leaks in %v", i, w)
		}
	}
	return nil
}

// r18Exempt names every other exported method of *Doc, and why it cannot
// carry a redacted page's content into a file.
var r18Exempt = map[string]string{
	"Redact":            "the verb under test, applied first",
	"Bytes":             "the write, run after every verb",
	"PageCount":         "reads a count",
	"Version":           "reads the header version",
	"SetVersion":        "sets the header version",
	"Info":              "reads the info dictionary",
	"SetInfo":           "writes the info dictionary, never page content",
	"ClearInfo":         "drops the info dictionary",
	"Rotation":          "reads a page's /Rotate",
	"PageBox":           "reads a page's box",
	"Layers":            "reads layer names",
	"SetLayerVisible":   "toggles an optional content group, no page content",
	"AddLayer":          "adds an optional content group, no page content",
	"DropLayer":         "drops an optional content group, no page content",
	"Links":             "reads link annotations",
	"Attachments":       "reads attachments",
	"Attach":            "adds an embedded file, not a page",
	"Detach":            "drops an embedded file",
	"Blank":             "sets the size of future blank pages",
	"RemoveAnnotations": "drops annotations, writes no content",
	"DropOutlines":      "drops the outline",
	"OutlineSkipped":    "reads a counter",
	"UnreachedText":     "reads a counter",
	"SetPageLabels":     "writes the page-label tree",
	"PageLabels":        "reads the labels",
	"SetMaxPixels":      "sets a limit",
	"Decrypt":           "clears the encryption request",
	"Protection":        "reads the protection",
	"Repaired":          "reads whether the source was repaired",
	"AddFields":         "adds form fields, no page content",
	"ContentsPage":      "makes a new page from the caller's bookmarks, not from a source page",
	"DeskewContext":     "the same code path as Deskew",
	"OCR":               "refuses a page with redactions (ocr.go), covered by its own test",
}

func TestR18EveryVerbOverARedactedPageWritesNoSecret(t *testing.T) {
	verbs := r18Verbs(t)
	typ := reflect.TypeOf(&Doc{})
	for i := 0; i < typ.NumMethod(); i++ {
		name := typ.Method(i).Name
		_, tested := verbs[name]
		_, exempt := r18Exempt[name]
		if tested == exempt {
			t.Errorf("Doc.%s must be in exactly one of r18Verbs and r18Exempt (tested=%v exempt=%v)", name, tested, exempt)
		}
	}
	for name := range verbs {
		if _, ok := typ.MethodByName(name); !ok {
			t.Errorf("r18Verbs names %q, which is not a Doc method", name)
		}
	}
	for name := range r18Exempt {
		if _, ok := typ.MethodByName(name); !ok {
			t.Errorf("r18Exempt names %q, which is not a Doc method", name)
		}
	}
	wrote := 0
	for name, verb := range verbs {
		d, err := Open(secretPage(t, twoLines, nil))
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Redact(overSecret()); err != nil {
			t.Fatalf("%s: redact: %v", name, err)
		}
		if err := verb(d); err != nil {
			continue
		}
		out, err := d.Bytes()
		if err != nil {
			continue
		}
		wrote++
		if w := r18Leaks(t, out); len(w) > 0 {
			t.Errorf("Redact then %s writes \"secret\" in %v", name, w)
		}
	}
	// The composing verbs must really write: a refusal everywhere would
	// pass this test and prove nothing.
	if wrote < 20 {
		t.Errorf("only %d verbs wrote a file; the table is not testing the write", wrote)
	}
}

// The detector must see a leak when there is one: with no redaction the
// same composing verb keeps the word.
func TestR18DetectorSeesTheWordWithoutARedaction(t *testing.T) {
	d, err := Open(secretPage(t, twoLines, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.NUp(2); err != nil {
		t.Fatal(err)
	}
	out, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if len(r18Leaks(t, out)) == 0 {
		t.Fatal("the detector found no \"secret\" in an unredacted NUp: it cannot see leaks")
	}
}

// What a composed page keeps must still be the page: the public words stay.
func TestR18ComposedRedactedPageKeepsThePublicWords(t *testing.T) {
	for name, verb := range map[string]func(d *Doc) error{
		"NUp":     func(d *Doc) error { return d.NUp(2) },
		"Overlay": func(d *Doc) error { return d.Overlay(r18Other(t)) },
		"Divide":  func(d *Doc) error { return d.Divide(1, 1) },
	} {
		d, err := Open(secretPage(t, twoLines, nil))
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Redact(overSecret()); err != nil {
			t.Fatal(err)
		}
		if err := verb(d); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out, err := d.Bytes()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		rd, err := reader.Open(out)
		if err != nil {
			t.Fatal(err)
		}
		text, _ := extract.Text(rd, 1)
		if !strings.Contains(text, "public") {
			t.Errorf("%s: the public line is gone: %q", name, text)
		}
	}
}

// ⛔ The picture under a redaction, in a composed page: written blanked, and
// when the write cannot plan it (the reader refuses every decode after Redact
// succeeded), no file at all.
func TestR18ComposedRedactedPictureIsBlankedOrRefused(t *testing.T) {
	samples := string(bytes.Repeat([]byte{0xAA}, 64))
	build := func(refuse bool) *Doc {
		d, err := Open(r17Picture(t, 0, false))
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Redact(Redaction{Page: 1, Quads: []Quad{QuadOf(0, 0, 200, 200)}}); err != nil {
			t.Fatal(err)
		}
		if refuse {
			// On the sources the tiles are read from: NUp makes the composed
			// pages' own source a new document.
			refuseAll(d)
		}
		if err := d.NUp(2); err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := build(false)
	out, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if raw, inflated := r18Holds(out, samples); raw || inflated {
		t.Errorf("the original picture samples survive NUp: raw=%v inflated=%v", raw, inflated)
	}
	d = build(true)
	out, err = d.Bytes()
	if err == nil {
		t.Fatalf("a composed redacted picture the reader refuses was written with err=nil (%d bytes)", len(out))
	} else if out != nil {
		t.Errorf("%d bytes were returned beside the error", len(out))
	}
}

// A recolouring or an outlining of a composed page is applied, and when the
// page's content cannot be read the write fails rather than writing a blank
// sheet.
func TestR18ComposedRewritesAreAppliedOrRefused(t *testing.T) {
	was := pageContent
	t.Cleanup(func() { pageContent = was })
	fail := func(*reader.Document, int) ([]byte, error) { return nil, errTest }

	for name, rewrite := range map[string]func(d *Doc) error{
		"recolour": func(d *Doc) error { return d.RecolourText("1", 1, 0, 0) },
		"outline":  func(d *Doc) error { return d.OutlineText("1") },
	} {
		for _, unreadable := range []bool{false, true} {
			pageContent = was
			d, err := Open(secretPage(t, twoLines, nil))
			if err != nil {
				t.Fatal(err)
			}
			if err := rewrite(d); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if err := d.NUp(2); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if unreadable {
				pageContent = fail
			}
			out, err := d.Bytes()
			pageContent = was
			if unreadable && err == nil {
				t.Errorf("%s then NUp with an unreadable page: written with err=nil (%d bytes)", name, len(out))
			}
			if !unreadable && err != nil {
				t.Errorf("%s then NUp: %v", name, err)
			}
		}
	}
}
