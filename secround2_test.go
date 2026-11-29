package ops

// Security round 2: a drawing the context can end, in OCR and in Deskew.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-gfx/gfx/raster"
	"github.com/go-pdfkit/reader"
	"github.com/go-pdfkit/render"
)

// blockingRender is a renderer that never returns by itself, and reports when
// it was entered; release lets it go.
func blockingRender(t *testing.T) (entered chan struct{}, release chan struct{}) {
	t.Helper()
	// (This package has a function named close, so the channel is not closed:
	// each abandoned drawing is sent one release instead.)
	entered, release = make(chan struct{}, 8), make(chan struct{}, 8)
	old := ocrRender
	t.Cleanup(func() {
		for i := 0; i < cap(release); i++ {
			release <- struct{}{}
		}
		ocrRender = old
	})
	ocrRender = func(*reader.Document, int, render.Options) (*raster.Image, error) {
		entered <- struct{}{}
		<-release
		return nil, render.ErrTimedOut
	}
	return entered, release
}

func TestDrawContextReturnsWhenTheContextEnds(t *testing.T) {
	entered, _ := blockingRender(t)
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() {
		_, err := drawContext(ctx, ocrRender, nil, 1, render.Options{})
		got <- err
	}()
	<-entered
	cancel()
	if err := <-got; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled while the drawing is still running", err)
	}
}

func TestDrawContextReturnsTheDrawing(t *testing.T) {
	want := errors.New("boom")
	img := &raster.Image{}
	for _, werr := range []error{nil, want} {
		got, err := drawContext(context.Background(), func(*reader.Document, int, render.Options) (*raster.Image, error) {
			return img, werr
		}, nil, 3, render.Options{})
		if got != img || err != werr {
			t.Errorf("got (%v, %v), want (%v, %v)", got, err, img, werr)
		}
	}
}

func TestDrawContextTurnsAPanicIntoAnError(t *testing.T) {
	_, err := drawContext(context.Background(), func(*reader.Document, int, render.Options) (*raster.Image, error) {
		panic("bad page")
	}, nil, 7, render.Options{})
	if err == nil || !strings.Contains(err.Error(), "page 7") || !strings.Contains(err.Error(), "bad page") {
		t.Fatalf("err = %v", err)
	}
}

func TestOCRReturnsWhileADrawingIsStillRunning(t *testing.T) {
	rec := stubRecognize(t)
	entered, _ := blockingRender(t)
	d := openDoc(t, slowPage(t))
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() {
		_, err := d.OCR(ctx, rec, OCROptions{})
		got <- err
	}()
	<-entered
	cancel()
	if err := <-got; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestDeskewReturnsWhileADrawingIsStillRunning(t *testing.T) {
	entered, _ := blockingRender(t)
	d := scanned(t, 2)
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() {
		_, err := d.DeskewContext(ctx, DeskewOptions{})
		got <- err
	}()
	<-entered
	cancel()
	if err := <-got; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(entered) != 0 {
		t.Error("a second page was started after the context ended")
	}
}

func TestDeskewDoesNotStartOnAnEndedContext(t *testing.T) {
	drawn := 0
	old := ocrRender
	t.Cleanup(func() { ocrRender = old })
	ocrRender = func(*reader.Document, int, render.Options) (*raster.Image, error) {
		drawn++
		return nil, render.ErrTimedOut
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := SkewAnglesContext(ctx, mustBytes(t, scanned(t, 3)), DeskewOptions{})
	if !errors.Is(err, context.Canceled) || drawn != 0 {
		t.Fatalf("err = %v, drawn = %d", err, drawn)
	}
	// A nil context is the background one.
	if _, err := SkewAnglesContext(nil, mustBytes(t, scanned(t, 1)), DeskewOptions{}); err == nil || errors.Is(err, context.Canceled) {
		t.Errorf("nil context: err = %v (every page fails to draw here, which is an error of its own)", err)
	}
}

// A page is never given more time than the context has left, whatever the
// options say, and "no limit" still gets the context's.
func TestDeskewCapsAPageAtTheContextDeadline(t *testing.T) {
	for name, timeout := range map[string]time.Duration{"default": 0, "none": -1, "long": time.Hour} {
		var asked time.Duration
		old := ocrRender
		ocrRender = func(d *reader.Document, i int, o render.Options) (*raster.Image, error) {
			asked = o.MaxDuration
			return old(d, i, o)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		_, err := scanned(t, 1).DeskewContext(ctx, DeskewOptions{Timeout: timeout, DPI: 36})
		cancel()
		ocrRender = old
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if asked <= 0 || asked > time.Minute {
			t.Errorf("%s: the renderer was given %v under a deadline of one minute", name, asked)
		}
	}
	// With no deadline the option stands.
	var asked time.Duration
	old := ocrRender
	t.Cleanup(func() { ocrRender = old })
	ocrRender = func(d *reader.Document, i int, o render.Options) (*raster.Image, error) {
		asked = o.MaxDuration
		return old(d, i, o)
	}
	if _, err := scanned(t, 1).Deskew(DeskewOptions{Timeout: time.Hour, DPI: 36}); err != nil || asked != time.Hour {
		t.Errorf("err = %v, asked = %v", err, asked)
	}
}

// "No limit" is not a drawing the renderer is never told to stop: a context
// that ends abandons the drawing (see drawContext), and one the renderer was
// given no limit for would run for ever. The renderer is always given one.
func TestDeskewNoLimitStillGivesTheRendererALimit(t *testing.T) {
	var asked time.Duration
	old := ocrRender
	t.Cleanup(func() { ocrRender = old })
	ocrRender = func(d *reader.Document, i int, o render.Options) (*raster.Image, error) {
		asked = o.MaxDuration
		return old(d, i, o)
	}
	if _, err := scanned(t, 1).Deskew(DeskewOptions{Timeout: -1, DPI: 36}); err != nil {
		t.Fatal(err)
	}
	if asked != maxUnlimitedDraw {
		t.Errorf("the renderer was given %v for a negative Timeout, want %v", asked, maxUnlimitedDraw)
	}
}

// A drawing that ends because the context ended (the renderer's limit is the
// context's) is the context's error, not a page that could not be measured.
func TestDeskewDrawingEndedByTheContextIsTheContextsError(t *testing.T) {
	old := ocrRender
	t.Cleanup(func() { ocrRender = old })
	pdf := mustBytes(t, scanned(t, 2))
	// Repeated: which of "the drawing returned" and "the context ended" the
	// select in drawContext sees first is not fixed.
	for i := 0; i < 64; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		ocrRender = func(*reader.Document, int, render.Options) (*raster.Image, error) {
			cancel()
			return nil, render.ErrTimedOut
		}
		_, err := SkewAnglesContext(ctx, pdf, DeskewOptions{})
		// The context's own error, not a page's failure that wraps it.
		if err != context.Canceled {
			t.Fatalf("round %d: err = %v, want context.Canceled alone", i, err)
		}
	}
}

// An expired deadline is the context's error, not a page that "could not be
// measured".
func TestDeskewExpiredDeadlineIsTheContextsError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-ctx.Done()
	if _, err := scanned(t, 1).DeskewContext(ctx, DeskewOptions{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}
