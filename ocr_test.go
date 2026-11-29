// Copyright (c) 2026, the go-pdfkit/ops authors
// All rights reserved.
//
// SPDX-License-Identifier: BSD-3-Clause

package ops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/go-gfx/gfx/raster"
	imageops "github.com/go-images/images/ops"
	"github.com/go-images/ocr"
	"github.com/go-images/ocr/lstm"
	"github.com/go-pdfkit/extract"
	"github.com/go-pdfkit/ops/ocrmodel"
	"github.com/go-pdfkit/reader"
	"github.com/go-pdfkit/render"
)

// forward is the display model written the other way round from mapOCRWords: a
// point of the page's user space, relative to the lower left corner of its box, to
// the pixel it lands on when the page is drawn W x H, turned rot clockwise.
func forward(xr, yr, bw, bh float64, rot, w, h int) (px, py float64) {
	var u, v float64
	dw, dh := bw, bh
	switch rot {
	case 0:
		u, v = xr, yr
	case 90:
		u, v = yr, bw-xr
		dw, dh = bh, bw
	case 180:
		u, v = bw-xr, bh-yr
	case 270:
		u, v = bh-yr, xr
		dw, dh = bh, bw
	}
	return u * float64(w) / dw, (dh - v) * float64(h) / dh
}

// toDisplay takes a user-space point (whole page, MediaBox at the origin) to the
// displayed page, y up.
func toDisplay(x, y, bw, bh float64, rot int) (u, v float64) {
	switch rot {
	case 90:
		return y, bw - x
	case 180:
		return bw - x, bh - y
	case 270:
		return bh - y, x
	}
	return x, y
}

func TestMapOCRWordsInvertsTheDisplay(t *testing.T) {
	box := [4]float64{10, 20, 10 + 400, 20 + 600} // a CropBox that is not at the origin
	bw, bh := 400.0, 600.0
	for _, rot := range []int{0, 90, 180, 270} {
		for _, user := range [][2]float64{{50, 70}, {300, 500}, {1, 1}} {
			w, h := 800, 1200
			if rot == 90 || rot == 270 {
				w, h = 1200, 800
			}
			// The word: origin at the user point, 40 x 12 points when it is upright
			// on the DISPLAY, so it is that size in the pixels whatever rot is.
			px, py := forward(user[0], user[1], bw, bh, rot, w, h)
			sx := float64(map[bool]int{true: 600, false: 400}[rot == 90 || rot == 270]) / float64(w)
			wordW, wordH := 40.0, 12.0
			in := []ocr.Word{{
				Text: "ab",
				Box:  image.Rect(int(math.Round(px)), int(math.Round(py-wordH/sx)), int(math.Round(px+wordW/sx)), int(math.Round(py))),
			}}
			out, dropped := mapOCRWords(in, 0, w, h, box, rot)
			if dropped != 0 || len(out) != 1 {
				t.Fatalf("rot %d user %v: %d words, %d dropped", rot, user, len(out), dropped)
			}
			g := out[0]
			if math.Abs(g.Box[0]-(box[0]+user[0])) > 1 || math.Abs(g.Box[1]-(box[1]+user[1])) > 1 {
				t.Errorf("rot %d: origin (%.2f, %.2f), want (%.2f, %.2f)", rot, g.Box[0], g.Box[1], box[0]+user[0], box[1]+user[1])
			}
			if gw, gh := g.Box[2]-g.Box[0], g.Box[3]-g.Box[1]; math.Abs(gw-wordW) > 1 || math.Abs(gh-wordH) > 1 {
				t.Errorf("rot %d: size %.2f x %.2f, want %g x %g", rot, gw, gh, wordW, wordH)
			}
			if g.Angle != float64(rot) {
				t.Errorf("rot %d: angle %g", rot, g.Angle)
			}
		}
	}
}

func TestMapOCRWordsUnturnsASkewedPage(t *testing.T) {
	// A word whose origin is at pixel (300, 500) of the ORIGINAL 800x1000 image,
	// on a page that was tilted 2 degrees (text rising to the right) and turned
	// back by the recogniser: the recogniser reports it where the turn put it.
	const w, h, a = 800, 1000, 2.0
	s, c := math.Sincos(a * math.Pi / 180)
	ox, oy := 300.0, 500.0
	dx, dy := ox-w/2, oy-h/2
	tx, ty := w/2+dx*c-dy*s, h/2+dx*s+dy*c // original to turned, y down
	in := []ocr.Word{{Text: "x", Box: image.Rect(int(math.Round(tx)), int(math.Round(ty))-20, int(math.Round(tx))+60, int(math.Round(ty)))}}
	out, _ := mapOCRWords(in, a, w, h, [4]float64{0, 0, 400, 500}, 0)
	if len(out) != 1 {
		t.Fatal("dropped")
	}
	wantX, wantY := ox*0.5, 500-oy*0.5
	if math.Abs(out[0].Box[0]-wantX) > 0.6 || math.Abs(out[0].Box[1]-wantY) > 0.6 {
		t.Errorf("origin (%.2f, %.2f), want (%.2f, %.2f)", out[0].Box[0], out[0].Box[1], wantX, wantY)
	}
	if out[0].Angle != a {
		t.Errorf("angle %g, want %g", out[0].Angle, a)
	}
	// Under the threshold the page was not turned and the word is not either.
	out, _ = mapOCRWords(in, 0.1, w, h, [4]float64{0, 0, 400, 500}, 0)
	if out[0].Angle != 0 || math.Abs(out[0].Box[0]-float64(in[0].Box.Min.X)*0.5) > 1e-9 {
		t.Errorf("a tilt under the threshold moved a word: %+v", out[0])
	}
}

func TestMapOCRWordsDropsWhatIsNotAWord(t *testing.T) {
	in := []ocr.Word{
		{Text: "ok", Box: image.Rect(10, 10, 50, 30)},
		{Text: "", Box: image.Rect(10, 10, 50, 30)},
		{Text: "flat", Box: image.Rect(10, 10, 10, 30)},
		{Text: "ok2", Box: image.Rect(60, 10, 100, 30)},
	}
	out, dropped := mapOCRWords(in, 0, 100, 100, [4]float64{0, 0, 100, 100}, 0)
	if len(out) != 2 || dropped != 2 {
		t.Errorf("%d kept, %d dropped", len(out), dropped)
	}
	if o, d := mapOCRWords(in, 0, 0, 0, [4]float64{0, 0, 1, 1}, 0); o != nil || d != len(in) {
		t.Errorf("an empty image kept %d", len(o))
	}
}

// scanPDF is one page that is only a picture, which is what a scan is, with the
// text drawn the way a page drawn by hand would: the picture is the text rendered
// at 300 DPI by our own renderer from a fixture with real glyphs.
func scanPDF(t *testing.T, lines []string, rotate int, userUnit float64) []byte {
	t.Helper()
	var content bytes.Buffer
	content.WriteString("BT /F1 28 Tf\n")
	y := 700.0
	for _, l := range lines {
		fmt.Fprintf(&content, "1 0 0 1 72 %.0f Tm (%s) Tj\n", y, l)
		y -= 60
	}
	content.WriteString("ET\n")
	wr := reader.NewWriter("1.7")
	pagesRef := wr.Reserve()
	font := wr.Add(reader.Dict{"Type": reader.Name("Font"), "Subtype": reader.Name("Type1"), "BaseFont": reader.Name("Helvetica")})
	stream := wr.Add(&reader.Stream{Dict: reader.Dict{}, Raw: content.Bytes()})
	page := wr.Add(reader.Dict{
		"Type": reader.Name("Page"), "Parent": pagesRef, "Contents": stream,
		"Resources": reader.Dict{"Font": reader.Dict{"F1": font}},
	})
	wr.Put(pagesRef, reader.Dict{
		"Type": reader.Name("Pages"), "Kids": reader.Array{page}, "Count": reader.Integer(1),
		"MediaBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(612), reader.Integer(792)},
	})
	root := wr.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef})
	vec, err := wr.Finish(reader.Dict{"Root": root})
	if err != nil {
		t.Fatal(err)
	}
	src, err := reader.Open(vec)
	if err != nil {
		t.Fatal(err)
	}
	img, err := render.Page(src, 1, render.Options{DPI: 300})
	if err != nil {
		t.Fatal(err)
	}
	rgba := imageops.AsRGBA(img)
	w, h := rgba.Rect.Dx(), rgba.Rect.Dy()
	gray := make([]byte, w*h)
	for i := range gray {
		gray[i] = byte((299*int(rgba.Pix[4*i]) + 587*int(rgba.Pix[4*i+1]) + 114*int(rgba.Pix[4*i+2])) / 1000)
	}

	// The picture shows the page upright. /Rotate turns the display, so to keep
	// it upright the picture is placed turned the other way, by the matrix this
	// fixture writes out: image corner -> display point -> user point.
	const dw, dh = 612.0, 792.0
	bw, bh := dw, dh
	if rotate == 90 || rotate == 270 {
		bw, bh = dh, dw
	}
	user := func(u, v float64) (float64, float64) {
		switch rotate {
		case 90:
			return bw - v, u
		case 180:
			return bw - u, bh - v
		case 270:
			return v, bh - u
		}
		return u, v
	}
	e, f := user(0, 0)
	x1, y1 := user(dw, 0)
	x2, y2 := user(0, dh)

	wr = reader.NewWriter("1.7")
	pagesRef = wr.Reserve()
	pic := wr.Add(&reader.Stream{Dict: reader.Dict{
		"Type": reader.Name("XObject"), "Subtype": reader.Name("Image"),
		"Width": reader.Integer(w), "Height": reader.Integer(h),
		"ColorSpace": reader.Name("DeviceGray"), "BitsPerComponent": reader.Integer(8),
	}, Raw: gray})
	cm := fmt.Sprintf("q %g %g %g %g %g %g cm /Im0 Do Q\n", x1-e, y1-f, x2-e, y2-f, e, f)
	draw := wr.Add(&reader.Stream{Dict: reader.Dict{}, Raw: []byte(cm)})
	pd := reader.Dict{
		"Type": reader.Name("Page"), "Parent": pagesRef, "Contents": draw,
		"Resources": reader.Dict{"XObject": reader.Dict{"Im0": pic}},
	}
	if rotate != 0 {
		pd["Rotate"] = reader.Integer(rotate)
	}
	if userUnit != 0 {
		pd["UserUnit"] = reader.Real(userUnit)
	}
	page = wr.Add(pd)
	wr.Put(pagesRef, reader.Dict{
		"Type": reader.Name("Pages"), "Kids": reader.Array{page}, "Count": reader.Integer(1),
		"MediaBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Real(bw), reader.Real(bh)},
	})
	root = wr.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef})
	out, err := wr.Finish(reader.Dict{"Root": root})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// testRecognizer gives the pinned fast model, from the cache or, once, from the
// network. A test that cannot get it says so and stops: it cannot run without.
func testRecognizer(t *testing.T) *lstm.Recognizer {
	t.Helper()
	data, err := ocrmodel.Cached(ocrmodel.Fast)
	if err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if data, err = ocrmodel.Fetch(ctx, nil, ocrmodel.Fast); err != nil {
			t.Skipf("the pinned OCR model is neither cached nor fetchable: %v", err)
		}
		if err := ocrmodel.Store(ocrmodel.Fast, data); err != nil {
			t.Logf("caching the model: %v", err)
		}
	}
	rec, err := ocrmodel.Load(data)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func openDoc(t *testing.T, pdf []byte) *Doc {
	t.Helper()
	d, err := Open(pdf)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

var scanLines = []string{"Hello world", "The quick brown fox", "jumps over the lazy dog"}

func TestOCRMakesAScanSearchable(t *testing.T) {
	rec := testRecognizer(t)
	d := openDoc(t, scanPDF(t, scanLines, 0, 0))
	if got := textOf(t, mustBytes(t, d), 1); strings.TrimSpace(got) != "" {
		t.Fatalf("the fixture already has text: %q", got)
	}
	res, err := d.OCR(context.Background(), rec, OCROptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 0 || res.Pages[0].Words == 0 {
		t.Fatalf("%+v", res)
	}
	got := textOf(t, mustBytes(t, d), 1)
	for _, want := range []string{"Hello", "world", "quick", "brown", "jumps", "lazy"} {
		if !strings.Contains(got, want) {
			t.Errorf("the PDF's text %q lacks %q", got, want)
		}
	}
}

func TestOCRSkipsAPageThatHasText(t *testing.T) {
	rec := testRecognizer(t)
	d := scanned(t, 1) // "page 1" in real text
	res, err := d.OCR(context.Background(), rec, OCROptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Pages[0].Skipped == "" || res.Pages[0].Words != 0 {
		t.Fatalf("%+v", res.Pages[0])
	}
}

func TestOCRPutsTheWordsOnTheRightGlyphs(t *testing.T) {
	rec := testRecognizer(t)
	for _, tc := range []struct {
		name   string
		rotate int
		unit   float64
	}{{"upright", 0, 0}, {"rotate90", 90, 0}, {"rotate180", 180, 0}, {"rotate270", 270, 0}, {"userunit", 0, 2}} {
		t.Run(tc.name, func(t *testing.T) {
			d := openDoc(t, scanPDF(t, scanLines, tc.rotate, tc.unit))
			res, err := d.OCR(context.Background(), rec, OCROptions{})
			if err != nil || res.Pages[0].Words < 6 {
				t.Fatalf("%v %+v", err, res)
			}
			// Each word's origin, taken back to the displayed page by the
			// display model written in this file, must be where the fixture drew
			// the glyphs: line k has its baseline at 700-60k, from x=72.
			src, err := reader.Open(mustBytes(t, d))
			if err != nil {
				t.Fatal(err)
			}
			runs, err := extract.Runs(src, 1)
			if err != nil {
				t.Fatal(err)
			}
			bw, bh := 612.0, 792.0
			if tc.rotate == 90 || tc.rotate == 270 {
				bw, bh = bh, bw
			}
			hit := 0
			for _, r := range runs {
				if !r.Invisible {
					continue
				}
				line, ok := map[string]int{"Hello": 0, "The": 1, "jumps": 2}[strings.TrimSpace(r.Text)]
				if !ok {
					continue
				}
				// The text origin sits a fifth of the line's height above the
				// box's bottom (AddInvisibleText's allowance for descenders), and
				// the first glyph has a side bearing: so a few points of slack.
				u, v := toDisplay(r.X, r.Y, bw, bh, tc.rotate)
				if math.Abs(u-72) < 6 && math.Abs(v-(700-60*float64(line))) < 8 {
					hit++
				}
			}
			if hit != 3 {
				t.Errorf("%d of the 3 first words sit on their glyphs", hit)
			}
		})
	}
}

func TestOCRWarnsPerPage(t *testing.T) {
	rec := testRecognizer(t)
	d := openDoc(t, scanPDF(t, scanLines, 0, 0))
	// A timeout that cannot be met is a recognize-timeout, and the run goes on.
	res, err := d.OCR(context.Background(), rec, OCROptions{Timeout: time.Nanosecond})
	if err == nil {
		t.Fatalf("every page failing must be an error: %+v", res)
	}
	if len(res.Warnings) != 1 || res.Warnings[0].Kind != OCRRecognizeTimeout || res.Warnings[0].Page != 1 {
		t.Fatalf("%+v", res.Warnings)
	}
	// A cancelled context stops the run and says so.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := openDoc(t, scanPDF(t, scanLines, 0, 0)).OCR(ctx, rec, OCROptions{}); err == nil {
		t.Error("a cancelled run reported success")
	}
}

func TestOCRPageTheDocumentMadeItselfIsAPageError(t *testing.T) {
	rec := testRecognizer(t)
	b := New()
	b.Blank(200, 200)
	res, err := b.OCR(context.Background(), rec, OCROptions{Force: true})
	if err == nil || len(res.Warnings) == 0 || res.Warnings[0].Kind != OCRPageError {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestOCRLowersTheDPIToFitThePixelLimit(t *testing.T) {
	rec := testRecognizer(t)
	d := openDoc(t, scanPDF(t, scanLines, 0, 0))
	res, err := d.OCR(context.Background(), rec, OCROptions{DPI: 300, MaxPixels: 1_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if res.Pages[0].DPI >= 300 || res.Pages[0].DPI < 100 {
		t.Errorf("DPI %g", res.Pages[0].DPI)
	}
	found := false
	for _, w := range res.Warnings {
		found = found || w.Kind == OCRDPIReduced
	}
	if !found {
		t.Errorf("no dpi-reduced warning: %+v", res.Warnings)
	}
}

func TestOCRRefuses(t *testing.T) {
	d := scanned(t, 1)
	for name, f := range map[string]func() (*OCRResult, error){
		"no recogniser": func() (*OCRResult, error) { return d.OCR(context.Background(), nil, OCROptions{}) },
	} {
		if _, err := f(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	rec := testRecognizer(t)
	for name, o := range map[string]OCROptions{
		"dpi 10":       {DPI: 10},
		"dpi 5000":     {DPI: 5000},
		"dpi NaN":      {DPI: math.NaN()},
		"pixels < 0":   {MaxPixels: -1},
		"bad range":    {Pages: "9"},
		"bad range v2": {Pages: "x"},
	} {
		if _, err := d.OCR(context.Background(), rec, o); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestOCRForceReadsAPageThatHasText(t *testing.T) {
	rec := testRecognizer(t)
	res, err := scanned(t, 1).OCR(context.Background(), rec, OCROptions{Force: true})
	if err != nil || res.Pages[0].Skipped != "" {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestOCRStopsOnACancelledContextEvenWhereEveryPageIsSkipped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// The page has text, so it would be skipped without ever touching the context.
	_, err := scanned(t, 1).OCR(ctx, testRecognizer(t), OCROptions{})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
}

func TestOCRReportsTheContextAndNotAPageFailureWhenItEndsMidPage(t *testing.T) {
	rec := testRecognizer(t)
	d := openDoc(t, scanPDF(t, scanLines, 0, 0))
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	// Drawing and reading a page takes far longer than that.
	_, err := d.OCR(ctx, rec, OCROptions{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%v", err)
	}
}

func TestOCRRefusesARedactedPage(t *testing.T) {
	rec := testRecognizer(t)
	d := openDoc(t, scanPDF(t, scanLines, 0, 0))
	if err := d.Redact(Redaction{Page: 1, Quads: []Quad{QuadOf(0, 0, 100, 100)}}); err != nil {
		t.Fatal(err)
	}
	res, err := d.OCR(context.Background(), rec, OCROptions{})
	if err == nil || len(res.Warnings) != 1 || res.Warnings[0].Kind != OCRPageError || !strings.Contains(res.Warnings[0].Message, "redacted") {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestOCRSaysAPageTooBigEvenAtTheLowestDPI(t *testing.T) {
	rec := testRecognizer(t)
	d := openDoc(t, scanPDF(t, scanLines, 0, 0))
	res, err := d.OCR(context.Background(), rec, OCROptions{MaxPixels: 1000})
	if err == nil || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0].Message, "even at") {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestOCRSaysWhichStepFailed(t *testing.T) {
	rec := testRecognizer(t)
	// A document with no pages cannot be written, and that is what the run says.
	if _, err := New().OCR(context.Background(), rec, OCROptions{}); err == nil || !strings.Contains(err.Error(), "no pages") {
		t.Errorf("an empty document: %v", err)
	}
	boom := errors.New("boom")
	pdf := scanPDF(t, scanLines, 0, 0)

	defer func(o func([]byte) (*reader.Document, error)) { ocrOpen = o }(ocrOpen)
	ocrOpen = func([]byte) (*reader.Document, error) { return nil, boom }
	if _, err := openDoc(t, pdf).OCR(context.Background(), rec, OCROptions{}); !errors.Is(err, boom) {
		t.Errorf("reading the document back: %v", err)
	}
	ocrOpen = reader.Open

	// Text that cannot be read is not a page without text: it is left alone, and
	// the page says why.
	defer func(o func(context.Context, *reader.Document, int) (string, error)) { ocrExtract = o }(ocrExtract)
	ocrExtract = func(context.Context, *reader.Document, int) (string, error) { return "", boom }
	res, err := openDoc(t, pdf).OCR(context.Background(), rec, OCROptions{})
	if err != nil || !strings.Contains(res.Pages[0].Skipped, "boom") {
		t.Errorf("unreadable text: %v %+v", err, res)
	}
	ocrExtract = extract.TextContext

	// A page that cannot be drawn is a page error, and with no other page it is
	// the run's.
	realRender := ocrRender
	defer func() { ocrRender = realRender }()
	ocrRender = func(d *reader.Document, i int, o render.Options) (*raster.Image, error) { return nil, boom }
	res, err = openDoc(t, pdf).OCR(context.Background(), rec, OCROptions{})
	if err == nil || len(res.Warnings) != 1 || res.Warnings[0].Kind != OCRPageError || !strings.Contains(res.Warnings[0].Message, "boom") {
		t.Errorf("a page that cannot be drawn: %v %+v", err, res)
	}
}

func TestOCRBinarizedStillReadsTheWords(t *testing.T) {
	d := openDoc(t, scanPDF(t, scanLines, 0, 0))
	res, err := d.OCR(context.Background(), testRecognizer(t), OCROptions{Binarize: true})
	if err != nil || res.Pages[0].Words == 0 || !strings.Contains(textOf(t, mustBytes(t, d), 1), "quick") {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestOCRReadsAPageOnceHoweverOftenItIsAsked(t *testing.T) {
	res, err := scanned(t, 1).OCR(context.Background(), testRecognizer(t), OCROptions{Pages: "1,1"})
	if err != nil || len(res.Pages) != 1 {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestOCRSaysAPageThatCannotTakeTheWordsItRead(t *testing.T) {
	rec := testRecognizer(t)
	d := openDoc(t, scanPDF(t, scanLines, 0, 0))
	// The page already carries as many invisible words as one page may.
	ok := Word{Text: "ok", Box: [4]float64{0, 0, 5, 5}}
	full := make([]Word, MaxInvisibleWords)
	for i := range full {
		full[i] = ok
	}
	if err := d.AddInvisibleText(1, full); err != nil {
		t.Fatal(err)
	}
	res, err := d.OCR(context.Background(), rec, OCROptions{Force: true})
	if err == nil || len(res.Warnings) != 1 || res.Warnings[0].Kind != OCRDrawError {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestOCRKeepsWhatItCanOfAPageWhoseWordsAreNotAllUsable(t *testing.T) {
	rec := testRecognizer(t)
	d := openDoc(t, scanPDF(t, scanLines, 0, 0))
	defer func(o func(context.Context, *lstm.Recognizer, image.Image, ocr.Options) (*ocr.Page, error)) {
		ocrRecognize = o
	}(ocrRecognize)
	boom := errors.New("boom")
	ocrRecognize = func(context.Context, *lstm.Recognizer, image.Image, ocr.Options) (*ocr.Page, error) {
		return nil, boom
	}
	res, err := d.OCR(context.Background(), rec, OCROptions{})
	if err == nil || len(res.Warnings) != 1 || res.Warnings[0].Kind != OCRRecognizeError {
		t.Fatalf("a recogniser that fails: %v %+v", err, res)
	}
	ocrRecognize = func(context.Context, *lstm.Recognizer, image.Image, ocr.Options) (*ocr.Page, error) {
		return &ocr.Page{Words: []ocr.Word{
			{Text: "good", Box: image.Rect(100, 100, 300, 160)},
			{Text: "", Box: image.Rect(100, 100, 300, 160)},
		}}, nil
	}
	res, err = openDoc(t, scanPDF(t, scanLines, 0, 0)).OCR(context.Background(), rec, OCROptions{})
	if err != nil || res.Pages[0].Words != 1 || res.Pages[0].Dropped != 1 || len(res.Warnings) != 1 || res.Warnings[0].Kind != OCRDrawError {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestPageTextBreaksLinesAndBlocks(t *testing.T) {
	p := &ocr.Page{Words: []ocr.Word{
		{Text: "a", Block: 0, Line: 0}, {Text: "b", Block: 0, Line: 0},
		{Text: "c", Block: 0, Line: 1},
		{Text: "d", Block: 1, Line: 0},
	}}
	if got, want := pageText(p), "a b\nc\n\nd"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestMapOCRWordsStopsAtTheCapOfWordsAPageMayCarry(t *testing.T) {
	in := make([]ocr.Word, MaxInvisibleWords+3)
	for i := range in {
		in[i] = ocr.Word{Text: "ok", Box: image.Rect(10, 10, 50, 30)}
	}
	out, dropped := mapOCRWords(in, 0, 100, 100, [4]float64{0, 0, 100, 100}, 0)
	if len(out) != MaxInvisibleWords || dropped != 3 {
		t.Errorf("%d kept, %d dropped", len(out), dropped)
	}
}

func TestBinarizeIsBentoPDFs(t *testing.T) {
	p := []byte{0, 128, 129, 255}
	binarize(p)
	if !bytes.Equal(p, []byte{0, 0, 255, 255}) {
		t.Errorf("%v", p)
	}
}
