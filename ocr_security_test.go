package ops

// Security regressions of the OCR pipeline: each asserts a REFUSAL or a bound.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/go-gfx/gfx/raster"
	"github.com/go-images/ocr"
	"github.com/go-images/ocr/lstm"
	"github.com/go-pdfkit/reader"
	"github.com/go-pdfkit/render"
)

// probePDF is one page with the given boxes/extra keys and content.
func probePDF(t *testing.T, media reader.Array, extra reader.Dict, content []byte) []byte {
	t.Helper()
	wr := reader.NewWriter("1.7")
	pagesRef := wr.Reserve()
	stream := wr.Add(&reader.Stream{Dict: reader.Dict{}, Raw: content})
	pd := reader.Dict{"Type": reader.Name("Page"), "Parent": pagesRef, "Contents": stream,
		"Resources": reader.Dict{}, "MediaBox": media}
	for k, v := range extra {
		pd[k] = v
	}
	page := wr.Add(pd)
	wr.Put(pagesRef, reader.Dict{"Type": reader.Name("Pages"), "Kids": reader.Array{page}, "Count": reader.Integer(1)})
	root := wr.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef})
	out, err := wr.Finish(reader.Dict{"Root": root})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// stubRecognize makes recognition instant, so only drawing is measured.
func stubRecognize(t *testing.T) *lstm.Recognizer {
	t.Helper()
	old := ocrRecognize
	t.Cleanup(func() { ocrRecognize = old })
	ocrRecognize = func(ctx context.Context, _ *lstm.Recognizer, img image.Image, _ ocr.Options) (*ocr.Page, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return &ocr.Page{Bounds: img.Bounds()}, nil
	}
	return &lstm.Recognizer{}
}

// spyRender records the MaxDuration each page is drawn with. The renderer looks
// at its clock every 256 operations, so how soon it stops is its own to test;
// here it must be asked to, and its answer mapped.
func spyRender(t *testing.T) *time.Duration {
	t.Helper()
	asked := new(time.Duration)
	old := ocrRender
	t.Cleanup(func() { ocrRender = old })
	ocrRender = func(d *reader.Document, i int, o render.Options) (*raster.Image, error) {
		*asked = o.MaxDuration
		return old(d, i, o)
	}
	return asked
}

// slowPage is a page of 400 full-page fills (about 9 KB): drawing is the cost.
func slowPage(t *testing.T) []byte {
	t.Helper()
	var c bytes.Buffer
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&c, "%g g 0 0 612 792 re f\n", float64(i%2))
	}
	return probePDF(t, reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(612), reader.Integer(792)}, nil, c.Bytes())
}

// Drawing is inside the per-page Timeout: it ends the page with a
// recognize-timeout warning, as a slow recognition does.
func TestOCRDrawingIsInsideThePageTimeout(t *testing.T) {
	rec := stubRecognize(t)
	d := openDoc(t, slowPage(t))
	const limit = 100 * time.Millisecond
	// The renderer checks its clock every 256 operations, so how soon it stops
	// is its own to test; here it must be asked to, and its answer mapped.
	asked := spyRender(t)
	res, err := d.OCR(context.Background(), rec, OCROptions{Timeout: limit})
	if *asked <= 0 || *asked > limit {
		t.Errorf("the renderer was given %v for a page timeout of %v", *asked, limit)
	}
	if err == nil {
		t.Error("the only page timed out and no error came back")
	}
	found := false
	for _, w := range res.Warnings {
		if w.Kind == OCRRecognizeTimeout {
			found = true
		}
	}
	if !found {
		t.Errorf("no %s warning: %+v", OCRRecognizeTimeout, res.Warnings)
	}
}

// Drawing is inside the context's deadline too, even with the default timeout.
func TestOCRDrawingIsInsideTheContextDeadline(t *testing.T) {
	rec := stubRecognize(t)
	d := openDoc(t, slowPage(t))
	const limit = 100 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	asked := spyRender(t)
	_, err := d.OCR(ctx, rec, OCROptions{})
	if *asked <= 0 || *asked > limit {
		t.Errorf("the renderer was given %v under a context deadline of %v", *asked, limit)
	}
	if err == nil {
		t.Error("no error for an expired deadline")
	}
}

// A page whose time is over before it is drawn is a timeout, not a drawing.
func TestOCRPageWithNoTimeLeftIsATimeout(t *testing.T) {
	rec := stubRecognize(t)
	d := openDoc(t, slowPage(t))
	drawn := false
	old := ocrRender
	t.Cleanup(func() { ocrRender = old })
	ocrRender = func(src *reader.Document, i int, o render.Options) (*raster.Image, error) {
		drawn = true
		return old(src, i, o)
	}
	res, err := d.OCR(context.Background(), rec, OCROptions{Timeout: time.Nanosecond})
	if err == nil || drawn {
		t.Errorf("err=%v, drawn=%v: a page with no time left was drawn", err, drawn)
	}
	if len(res.Warnings) == 0 || res.Warnings[0].Kind != OCRRecognizeTimeout {
		t.Errorf("warnings: %+v", res.Warnings)
	}
}

// When the CONTEXT ends the draw, that is the caller's cancellation, not a
// page warning.
func TestOCRContextEndingTheDrawIsNotAPageWarning(t *testing.T) {
	rec := stubRecognize(t)
	d := openDoc(t, slowPage(t))
	ctx, cancel := context.WithCancel(context.Background())
	old := ocrRender
	t.Cleanup(func() { ocrRender = old })
	ocrRender = func(*reader.Document, int, render.Options) (*raster.Image, error) {
		cancel()
		return nil, render.ErrTimedOut
	}
	res, err := d.OCR(ctx, rec, OCROptions{})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("warnings: %+v", res.Warnings)
	}
}

// The page's time covers recognition too: what is left of it after the draw.
func TestOCRRecognitionSharesThePageTimeout(t *testing.T) {
	rec := stubRecognize(t)
	ocrRecognize = func(ctx context.Context, _ *lstm.Recognizer, _ image.Image, _ ocr.Options) (*ocr.Page, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	d := openDoc(t, probePDF(t, reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(100), reader.Integer(100)}, nil, []byte("0 0 10 10 re f\n")))
	res, err := d.OCR(context.Background(), rec, OCROptions{Timeout: 2 * time.Second, DPI: 36})
	if err == nil || len(res.Warnings) == 0 || res.Warnings[len(res.Warnings)-1].Kind != OCRRecognizeTimeout {
		t.Errorf("err=%v warnings=%+v", err, res.Warnings)
	}
}

func TestFirstFailureSkipsTheDPINote(t *testing.T) {
	if got := firstFailure([]OCRWarning{{Kind: OCRDPIReduced, Message: "a"}, {Kind: OCRPageError, Message: "b"}}); got != "b" {
		t.Errorf("got %q", got)
	}
	if got := firstFailure([]OCRWarning{{Kind: OCRDPIReduced, Message: "a"}}); !strings.Contains(got, "no reason") {
		t.Errorf("got %q", got)
	}
}

func TestOCRMaxPixelsHasACeiling(t *testing.T) {
	rec := stubRecognize(t)
	d := openDoc(t, probePDF(t, reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(100), reader.Integer(100)}, nil, []byte("0 0 10 10 re f\n")))
	if _, err := d.OCR(context.Background(), rec, OCROptions{MaxPixels: 1<<28 + 1}); err == nil || !strings.Contains(err.Error(), "pixel limit") {
		t.Errorf("a pixel limit over the ceiling: %v", err)
	}
	if _, err := d.OCR(context.Background(), rec, OCROptions{MaxPixels: 1 << 28, Pages: "1"}); err != nil {
		t.Errorf("the ceiling itself is refused: %v", err)
	}
}

// A page-error about a huge box says it in a few characters, not three hundred
// digits, and the "not one page" error quotes the failure, not a dpi-reduced note.
func TestOCRHugeBoxMessagesAreShort(t *testing.T) {
	rec := stubRecognize(t)
	box := reader.Array{reader.Real(0), reader.Real(0), reader.Real(1e300), reader.Real(1e300)}
	d := openDoc(t, probePDF(t, box, nil, []byte("0 0 10 10 re f\n")))
	res, err := d.OCR(context.Background(), rec, OCROptions{})
	if err == nil {
		t.Fatal("a 1e300 page was read")
	}
	if len(err.Error()) > 400 {
		t.Errorf("the error is %d characters long", len(err.Error()))
	}
	for _, w := range res.Warnings {
		if len(w.Message) > 300 {
			t.Errorf("warning %s is %d characters long", w.Kind, len(w.Message))
		}
	}
	if !strings.Contains(err.Error(), "even at") {
		t.Errorf("the error does not quote the page failure: %v", err)
	}
}

// Deskew's drawing is bounded too.
func TestSkewAnglesDrawingIsBounded(t *testing.T) {
	const limit = 100 * time.Millisecond
	start := time.Now()
	_, err := SkewAngles(slowPage(t), DeskewOptions{Timeout: limit})
	// render reads its clock every 256 operations, so the draw overshoots by up
	// to that many; the unbounded draw takes 18 s, so ten seconds still tells.
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("unbounded draw: %v, for a %v timeout", took, limit)
	}
	if err == nil || !errors.Is(err, render.ErrTimedOut) {
		t.Errorf("the timed out page is not reported as such: %v", err)
	}
}

// Hostile boxes: each must be refused (a page-error) without a large raster.
func TestOCRHostileBoxesAreRefused(t *testing.T) {
	rec := stubRecognize(t)
	num := func(vs ...float64) reader.Array {
		a := reader.Array{}
		for _, v := range vs {
			a = append(a, reader.Real(v))
		}
		return a
	}
	for name, tc := range map[string]struct {
		media reader.Array
		extra reader.Dict
	}{
		"1e7 square":    {num(0, 0, 1e7, 1e7), nil},
		"1e30 square":   {num(0, 0, 1e30, 1e30), nil},
		"1e300 square":  {num(0, 0, 1e300, 1e300), nil},
		"wide sliver":   {num(0, 0, 1e9, 0.001), nil},
		"negative huge": {num(-1e30, -1e30, 1e30, 1e30), nil},
		"crop huge":     {num(0, 0, 612, 792), reader.Dict{"CropBox": num(0, 0, 1e12, 1e12)}},
		"rot 90 sliver": {num(0, 0, 0.001, 1e9), reader.Dict{"Rotate": reader.Integer(90)}},
	} {
		d, err := Open(probePDF(t, tc.media, tc.extra, []byte("0 0 10 10 re f\n")))
		if err != nil {
			t.Logf("%s: refused at Open: %v", name, err)
			continue
		}
		start := time.Now()
		res, err := d.OCR(context.Background(), rec, OCROptions{})
		t.Logf("%s: %v err=%v", name, time.Since(start), err)
		if err == nil {
			t.Errorf("%s: ACCEPTED: %+v", name, res)
		}
	}
}

// Benign oddities must not blow up: UserUnit, Rotate that is no right angle.
func TestOCROddPagesStayBounded(t *testing.T) {
	rec := stubRecognize(t)
	a4 := reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(612), reader.Integer(792)}
	for name, extra := range map[string]reader.Dict{
		"UserUnit 1000": {"UserUnit": reader.Real(1000)},
		"Rotate 45":     {"Rotate": reader.Integer(45)},
		"Rotate huge":   {"Rotate": reader.Integer(1<<62 + 90)},
	} {
		d, err := Open(probePDF(t, a4, extra, []byte("0 0 10 10 re f\n")))
		if err != nil {
			t.Logf("%s: refused at Open: %v", name, err)
			continue
		}
		res, err := d.OCR(context.Background(), rec, OCROptions{})
		if err != nil {
			t.Logf("%s: err=%v", name, err)
			continue
		}
		var w []string
		for _, x := range res.Warnings {
			w = append(w, x.Kind)
		}
		t.Logf("%s: dpi=%g warnings=%s", name, res.Pages[0].DPI, strings.Join(w, ","))
		if res.Pages[0].DPI > 300 {
			t.Errorf("%s: drawn at %g DPI", name, res.Pages[0].DPI)
		}
	}
}
