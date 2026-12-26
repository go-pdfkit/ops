// Copyright (c) 2026, the go-pdfkit/ops authors
// All rights reserved.
//
// SPDX-License-Identifier: BSD-3-Clause

package ops

import (
	"fmt"
	"strings"
	"testing"

	"github.com/go-pdfkit/extract"
	"github.com/go-pdfkit/reader"
)

// placedPage is one page with the media box given: F1 states its widths, and
// extra adds whatever else the resources are to hold.
func placedPage(t *testing.T, media [4]int, body string, extra func(*reader.Writer, reader.Dict)) []byte {
	t.Helper()
	w := reader.NewWriter("1.7")
	pagesRef := w.Reserve()
	widths := make(reader.Array, 0, 224)
	for i := 32; i < 256; i++ {
		widths = append(widths, reader.Integer(500))
	}
	fonts := reader.Dict{"F1": w.Add(reader.Dict{
		"Type": reader.Name("Font"), "Subtype": reader.Name("Type1"),
		"BaseFont": reader.Name("Helvetica"), "FirstChar": reader.Integer(32),
		"LastChar": reader.Integer(255), "Widths": widths,
		"Encoding": reader.Name("WinAnsiEncoding"),
	})}
	res := reader.Dict{"Font": fonts}
	if extra != nil {
		extra(w, res)
	}
	page := w.Add(reader.Dict{
		"Type": reader.Name("Page"), "Parent": pagesRef,
		"Contents":  w.Add(&reader.Stream{Dict: reader.Dict{}, Raw: []byte(body)}),
		"Resources": res,
	})
	box := reader.Array{}
	for _, v := range media {
		box = append(box, reader.Integer(v))
	}
	w.Put(pagesRef, reader.Dict{
		"Type": reader.Name("Pages"), "Kids": reader.Array{page}, "Count": reader.Integer(1),
		"MediaBox": box,
	})
	root := w.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef})
	out, err := w.Finish(reader.Dict{"Root": root})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var smallPage = [4]int{0, 0, 100, 200}

// apart is a line no region of these tests comes near: what is to be kept.
const apart = " BT /F1 10 Tf 20 20 Td (public) Tj ET"

// redactPlaced redacts one region and gives back the saved file, or the refusal.
func redactPlaced(t *testing.T, pdf []byte, x0, y0, x1, y1 float64) ([]byte, error) {
	t.Helper()
	d, err := Open(pdf)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Redact(Redaction{Page: 1, Quads: []Quad{QuadOf(x0, y0, x1, y1)}}); err != nil {
		return nil, err
	}
	out, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return out, nil
}

// gone asserts on the saved file: the word is in none of its bytes and in no
// decoded page, and the line that was to be kept is still there.
func gone(t *testing.T, out []byte) {
	t.Helper()
	if strings.Contains(string(out), "secret") {
		t.Error("the redacted word is still in the file")
	}
	kept := false
	for _, c := range contentsOf(t, out) {
		if strings.Contains(c, "secret") {
			t.Errorf("a page still holds the redacted word: %q", c)
		}
		kept = kept || strings.Contains(c, "public")
	}
	if !kept {
		t.Error("the line that was to be kept is gone too")
	}
}

// ⛔⛔ ops#133. Text that does not run left to right and upright was looked for
// where it was not, and Redact answered nil with the words still in the file.
// Each case names a region at the FAR END of where the text really is, which the
// upright box of its run does not reach, and a region around all of it.
func TestTextIsFoundWhereItIsReallyDrawn(t *testing.T) {
	const at = "BT /F1 10 Tf %s Tm (secret) Tj ET"
	tm := func(m string) string { return fmt.Sprintf(at, m) }
	for _, c := range []struct {
		name       string
		body       string
		end, whole [4]float64
	}{
		{"90 degrees", tm("0 1 -1 0 50 100"), [4]float64{40, 122, 50, 128}, [4]float64{39, 99, 51, 131}},
		{"180 degrees", tm("-1 0 0 -1 60 100"), [4]float64{31, 92, 40, 98}, [4]float64{29, 89, 61, 101}},
		{"270 degrees", tm("0 -1 1 0 50 150"), [4]float64{52, 122, 58, 128}, [4]float64{49, 119, 61, 151}},
		{"45 degrees", tm("0.7071 0.7071 -0.7071 0.7071 30 100"), [4]float64{44, 118, 48, 124}, [4]float64{22, 99, 52, 129}},
		{"skew", tm("1 1 0 1 20 100"), [4]float64{42, 134, 48, 138}, [4]float64{19, 99, 51, 141}},
		{"mirrored", tm("-1 0 0 1 60 100"), [4]float64{31, 102, 40, 108}, [4]float64{29, 99, 61, 111}},
		{"turned by cm", "q 0 1 -1 0 50 100 cm BT /F1 10 Tf (secret) Tj ET Q", [4]float64{40, 122, 50, 128}, [4]float64{39, 99, 51, 131}},
		{"turned by cm in the text's frame", "q 1 0 0 1 50 100 cm q 0 1 -1 0 0 0 cm BT /F1 10 Tf (secret) Tj ET Q Q", [4]float64{40, 122, 50, 128}, [4]float64{39, 99, 51, 131}},
		{"stretched", "BT /F1 1 Tf 10 0 0 1 2 100 Tm (secret) Tj ET", [4]float64{22, 100.2, 30, 100.8}, [4]float64{1, 99, 33, 102}},
		{"negative size", "BT /F1 -10 Tf 60 100 Td (secret) Tj ET", [4]float64{31, 92, 40, 98}, [4]float64{29, 89, 61, 101}},
		{"negative horizontal scale", "BT /F1 10 Tf -100 Tz 60 100 Td (secret) Tj ET", [4]float64{31, 102, 40, 108}, [4]float64{29, 99, 61, 111}},
	} {
		t.Run(c.name, func(t *testing.T) {
			pdf := placedPage(t, smallPage, c.body+apart, nil)
			if out, err := redactPlaced(t, pdf, c.end[0], c.end[1], c.end[2], c.end[3]); err == nil {
				gone(t, out)
				t.Error("part of the line was under the region, and it was not refused")
			} else if !strings.Contains(err.Error(), "reaches outside") {
				t.Errorf("the refusal says %q", err)
			}
			out, err := redactPlaced(t, pdf, c.whole[0], c.whole[1], c.whole[2], c.whole[3])
			if err != nil {
				t.Fatalf("the whole line was under the region: %v", err)
			}
			gone(t, out)
		})
	}
}

// Turned text somewhere else on the page is bounded, and is no reason to refuse.
func TestTurnedTextElsewhereDoesNotStopARedaction(t *testing.T) {
	body := "BT /F1 10 Tf 0 1 -1 0 95 20 Tm (margin) Tj ET BT /F1 10 Tf 20 100 Td (secret) Tj ET" + apart
	out, err := redactPlaced(t, placedPage(t, smallPage, body, nil), 15, 95, 60, 115)
	if err != nil {
		t.Fatal(err)
	}
	gone(t, out)
	if !strings.Contains(string(out), "margin") {
		t.Error("the turned line in the margin was removed")
	}
}

// The redaction is applied at the write too, from the same geometry.
func TestAStringOfATJAndTheQuoteOperatorsArePlaced(t *testing.T) {
	body := "BT /F1 10 Tf 12 TL 0 1 -1 0 50 100 Tm [(sec) -10 () (ret)] TJ ET " +
		"BT /F1 10 Tf 12 TL 1 0 0 1 20 172 Tm (public) ' 0 0 (public) \" 0 -12 TD (public) Tj T* ET"
	out, err := redactPlaced(t, placedPage(t, smallPage, body, nil), 39, 99, 51, 132)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range contentsOf(t, out) {
		if strings.Contains(c, "sec") || strings.Contains(c, "ret") {
			t.Errorf("a page still holds a part of the word: %q", c)
		}
	}
}

// otherFonts adds the fonts and states of which the place of a glyph is not, or
// is only roughly, known.
func otherFonts(w *reader.Writer, res reader.Dict) {
	fonts := res["Font"].(reader.Dict)
	font := func(name reader.Name, d reader.Dict) {
		d["Type"] = reader.Name("Font")
		fonts[name] = w.Add(d)
	}
	nums := func(v ...float64) reader.Array {
		out := reader.Array{}
		for _, f := range v {
			out = append(out, reader.Real(f))
		}
		return out
	}
	// No Widths: every glyph is guessed.
	font("Bare", reader.Dict{"Subtype": reader.Name("Type1"), "BaseFont": reader.Name("Helvetica")})
	type0 := func(name reader.Name, encoding reader.Object) {
		font(name, reader.Dict{"Subtype": reader.Name("Type0"), "BaseFont": reader.Name("X"), "Encoding": encoding,
			"DescendantFonts": reader.Array{w.Add(reader.Dict{"Type": reader.Name("Font"),
				"Subtype": reader.Name("CIDFontType2"), "BaseFont": reader.Name("X"), "DW": reader.Integer(500)})}})
	}
	type0("Down", reader.Name("Identity-V"))
	type0("Across", reader.Name("Identity-H"))
	type0("Program", w.Add(&reader.Stream{Dict: reader.Dict{}, Raw: []byte("x")}))
	type3 := func(name reader.Name, matrix, box reader.Array) {
		font(name, reader.Dict{"Subtype": reader.Name("Type3"), "FontMatrix": matrix, "FontBBox": box,
			"FirstChar": reader.Integer(32), "Widths": nums(500, 500), "CharProcs": reader.Dict{}})
	}
	type3("Tall", nums(0.001, 0, 0, 0.001, 0, 0), nums(0, -500, 1000, 3000))
	type3("NoBox", nums(0.001, 0, 0, 0.001, 0, 0), nums(0, 0, 0, 0))
	type3("Turned", nums(0, 0.001, -0.001, 0, 0, 0), nums(0, 0, 500, 500))
	res["ExtGState"] = reader.Dict{
		"Fonted": reader.Dict{"Font": reader.Array{fonts["F1"], reader.Integer(10)}},
		"Plain":  reader.Dict{"LW": reader.Integer(1)},
	}
}

// ⛔ A font that does not say how wide its glyphs are is read with a guess, and
// the line may reach well past where the guess ends.
func TestAGuessedWidthRefusesARegionBesideTheLine(t *testing.T) {
	pdf := placedPage(t, smallPage, "BT /Bare 10 Tf 20 100 Td (secret) Tj ( more) Tj ET"+apart, otherFonts)
	for name, r := range map[string][4]float64{
		"past the end":   {75, 95, 90, 115},
		"above the line": {15, 130, 90, 140},
	} {
		t.Run(name, func(t *testing.T) {
			out, err := redactPlaced(t, pdf, r[0], r[1], r[2], r[3])
			if name == "above the line" {
				if err != nil {
					t.Fatalf("nothing can reach there: %v", err)
				}
				if !strings.Contains(string(out), "secret") {
					t.Error("a line nowhere near the region was removed")
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "how wide") {
				t.Errorf("err = %v, want a refusal about the width", err)
			}
		})
	}
	// A cm inside a text object does not move the pen: what may have been off
	// before it still is.
	long := placedPage(t, smallPage, "BT /Bare 10 Tf 0 100 Td (WWWWWWWW) Tj 1 0 0 1 0 0 cm (i) Tj ET"+apart, otherFonts)
	if _, err := redactPlaced(t, long, 70, 95, 90, 115); err == nil || !strings.Contains(err.Error(), "how wide") {
		t.Errorf("after a cm: err = %v, want a refusal about the width", err)
	}
	// Mirrored, the guess errs to the other side.
	mirrored := placedPage(t, smallPage, "BT /Bare 10 Tf -100 Tz 80 100 Td (secret) Tj ET"+apart, otherFonts)
	if _, err := redactPlaced(t, mirrored, 25, 95, 40, 115); err == nil || !strings.Contains(err.Error(), "how wide") {
		t.Errorf("mirrored: err = %v, want a refusal about the width", err)
	}
}

// ⛔ Where the place of text cannot be bounded at all, the page is refused.
func TestTextWhosePlaceCannotBeToldRefusesThePage(t *testing.T) {
	for _, c := range []struct{ name, body, says string }{
		{"vertical writing", "BT /Down 10 Tf 80 180 Td (ab) Tj ET", "vertically"},
		{"a CMap program", "BT /Program 10 Tf 80 180 Td (ab) Tj ET", "vertically"},
		{"a font set by a graphics state", "/Fonted gs BT 80 180 Td (ab) Tj ET", "graphics state"},
		{"no such font", "BT /Nope 10 Tf 80 180 Td (ab) Tj ET", "font that cannot be read"},
		{"no font at all", "BT 80 180 Td [(ab)] TJ ET", "font that cannot be read"},
		{"no box", "BT /NoBox 10 Tf 80 180 Td ( ) Tj ET /F1 1 Tf BT /NoBox 10 Tf ( !) Tj ET", "Type 3"},
		{"a turned font matrix", "BT /Turned 10 Tf 80 180 Td ( !) Tj ET", "Type 3"},
		{"a pen moved backwards", "BT /F1 10 Tf -20 Tc 80 180 Td (ab) Tj ET", "backwards"},
		{"a flat matrix", "BT /F1 10 Tf 0 0 0 0 80 180 Tm (ab) Tj ET", "degenerate"},
		{"an enormous matrix", "BT /F1 10 Tf " + strings.Repeat("9", 300) + " 0 0 " + strings.Repeat("9", 300) + " 80 180 Tm (ab) Tj ET", "out of range"},
		{"in a form", "BT /Down 10 Tf 80 180 Td (ab) Tj ET", "vertically"},
	} {
		t.Run(c.name, func(t *testing.T) {
			body := c.body + " BT /F1 10 Tf 20 100 Td (secret) Tj ET"
			_, err := redactPlaced(t, placedPage(t, smallPage, body, otherFonts), 15, 95, 60, 115)
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Errorf("err = %v, want a refusal mentioning %q", err, c.says)
			}
		})
	}
}

// What these fonts and states say is enough when it is enough.
func TestFontsThatCanBePlacedDoNotRefuseThePage(t *testing.T) {
	body := "/Plain gs /None gs gs BT /Across 10 Tf 60 180 Td (\x00a) Tj ET " +
		"BT /F1 10 Tf 20 100 Td (secret) Tj () Tj 5 Tf cm Tm Tz ET q Q Q" + apart
	out, err := redactPlaced(t, placedPage(t, smallPage, body, otherFonts), 15, 95, 60, 115)
	if err != nil {
		t.Fatal(err)
	}
	gone(t, out)
}

// A Type 3 font's glyphs reach as far as its box says.
func TestAType3BoxIsWhatItsGlyphsReach(t *testing.T) {
	pdf := placedPage(t, smallPage, "BT /Tall 10 Tf 60 100 Td ( !) Tj ET BT /F1 10 Tf 20 100 Td (secret) Tj ET"+apart, otherFonts)
	if _, err := redactPlaced(t, pdf, 62, 118, 66, 122); err == nil || !strings.Contains(err.Error(), "how tall") {
		t.Errorf("err = %v, want a refusal: the glyphs are three times the size tall", err)
	}
}

// Text inside a form is placed by the form's own matrix and the page's.
func TestTurnedTextInAFormIsStillFound(t *testing.T) {
	form := func(w *reader.Writer, res reader.Dict) {
		res["XObject"] = reader.Dict{
			"Fm": w.Add(&reader.Stream{Dict: reader.Dict{
				"Type": reader.Name("XObject"), "Subtype": reader.Name("Form"),
				"BBox":      reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(100), reader.Integer(200)},
				"Matrix":    reader.Array{reader.Integer(0), reader.Integer(1), reader.Integer(-1), reader.Integer(0), reader.Integer(50), reader.Integer(100)},
				"Resources": reader.Dict{"Font": res["Font"]},
			}, Raw: []byte("BT /F1 10 Tf (secret) Tj ET")}),
			"Own": w.Add(&reader.Stream{Dict: reader.Dict{"Subtype": reader.Name("Form")}, Raw: []byte("")}),
			"Ps":  w.Add(&reader.Stream{Dict: reader.Dict{"Subtype": reader.Name("PS")}, Raw: []byte("")}),
		}
	}
	pdf := placedPage(t, smallPage, "/Fm Do /Own Do /Ps Do /Gone Do Do"+apart, form)
	_, err := redactPlaced(t, pdf, 40, 122, 50, 128)
	if err == nil || !strings.Contains(err.Error(), "form XObject") {
		t.Errorf("err = %v, want the form refusal", err)
	}
}

// ⛔ extract measures from the corner of the visible box and a redaction's quads
// do not: on a page whose box starts elsewhere the two have to be brought
// together, and a region measured the other way is refused rather than obeyed
// by doing nothing.
func TestAPageBoxThatDoesNotStartAtTheOrigin(t *testing.T) {
	media := [4]int{50, 50, 150, 250}
	body := "BT /F1 10 Tf 70 150 Td (secret) Tj ET BT /F1 10 Tf 70 70 Td (public) Tj ET"
	pdf := placedPage(t, media, body, nil)
	out, err := redactPlaced(t, pdf, 65, 145, 105, 165)
	if err != nil {
		t.Fatal(err)
	}
	gone(t, out)
	if _, err := redactPlaced(t, pdf, 15, 95, 55, 115); err == nil || !strings.Contains(err.Error(), "origin") {
		t.Errorf("err = %v, want a refusal about the origin", err)
	}
	picture := func(w *reader.Writer, res reader.Dict) {
		res["XObject"] = reader.Dict{"Im": w.Add(&reader.Stream{Dict: reader.Dict{
			"Type": reader.Name("XObject"), "Subtype": reader.Name("Image"),
			"Width": reader.Integer(1), "Height": reader.Integer(1),
			"ColorSpace": reader.Name("DeviceGray"), "BitsPerComponent": reader.Integer(8),
		}, Raw: []byte{0}})}
	}
	drawn := placedPage(t, media, "q 20 0 0 20 120 220 cm /Im Do Q"+" "+body, picture)
	if _, err := redactPlaced(t, drawn, 125, 225, 135, 235); err == nil || !strings.Contains(err.Error(), "picture") {
		t.Errorf("err = %v, want a refusal about the picture", err)
	}
	if _, err := redactPlaced(t, drawn, 65, 145, 105, 165); err != nil {
		t.Errorf("the picture is nowhere near: %v", err)
	}
	was := extractImages
	extractImages = func(*reader.Document, int) ([]extract.Image, error) { return nil, errTest }
	t.Cleanup(func() { extractImages = was })
	if _, err := redactPlaced(t, pdf, 65, 145, 105, 165); err == nil || !strings.Contains(err.Error(), "could not be read") {
		t.Errorf("err = %v, want the reading's failure", err)
	}
}

// The second reading of the content has failures of its own.
func TestAPageThatCannotBePlacedIsNotRedacted(t *testing.T) {
	arm := func(t *testing.T, runs []extract.Run, content []byte, cerr error) {
		was, wasContent := extractRuns, pageContent
		extractRuns = func(*reader.Document, int) ([]extract.Run, error) { return runs, nil }
		pageContent = func(*reader.Document, int) ([]byte, error) { return content, cerr }
		t.Cleanup(func() { extractRuns, pageContent = was, wasContent })
	}
	pdf := placedPage(t, smallPage, twoLines, nil)
	stray := extract.Run{Text: "secret", X: 20, Y: 100, Width: 30, Size: 10, Op: extract.Span{From: 1, To: 2}}
	t.Run("content", func(t *testing.T) {
		arm(t, nil, nil, errTest)
		if _, err := redactPlaced(t, pdf, 15, 95, 60, 115); err == nil {
			t.Fatal("redacted without the content")
		}
	})
	t.Run("a run no operator drew", func(t *testing.T) {
		arm(t, []extract.Run{stray}, []byte(twoLines), nil)
		if _, err := redactPlaced(t, pdf, 15, 95, 60, 115); err == nil || !strings.Contains(err.Error(), "not found again") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("a run with no glyphs, and one with no span", func(t *testing.T) {
		src, err := reader.Open(pdf)
		if err != nil {
			t.Fatal(err)
		}
		runs, err := extract.Runs(src, 1)
		if err != nil {
			t.Fatal(err)
		}
		got, err := placeRuns(src, 1, append(runs, extract.Run{}), nil)
		if err != nil {
			t.Fatal(err)
		}
		if got[0].Width != runs[0].Width || got[0].X != runs[0].X {
			t.Errorf("an upright run moved: %+v to %+v", runs[0], got[0])
		}
	})
}

// Placing is asked again at the write. A page whose text can no longer be
// placed by then is not written under a fill that hides nothing.
func TestAPageThatCanNoLongerBePlacedFailsTheWrite(t *testing.T) {
	d, err := Open(placedPage(t, smallPage, twoLines, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Redact(Redaction{Page: 1, Quads: []Quad{QuadOf(15, 95, 60, 115)}}); err != nil {
		t.Fatal(err)
	}
	was := extractRuns
	extractRuns = func(*reader.Document, int) ([]extract.Run, error) {
		return []extract.Run{{Text: "secret", X: 20, Y: 100, Width: 30, Size: 10, Op: extract.Span{From: 1, To: 2}}}, nil
	}
	t.Cleanup(func() { extractRuns = was })
	out, err := d.Bytes()
	if err == nil || !strings.Contains(err.Error(), "not found again") {
		t.Errorf("err = %v, want the placing's refusal", err)
	}
	if out != nil {
		t.Errorf("%d bytes were handed back with the failure", len(out))
	}
}
