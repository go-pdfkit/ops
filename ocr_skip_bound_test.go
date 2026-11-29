package ops

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/go-pdfkit/reader"
)

func swapExtract(t *testing.T, f func(context.Context, *reader.Document, int) (string, error)) {
	t.Helper()
	old := ocrExtract
	t.Cleanup(func() { ocrExtract = old })
	ocrExtract = f
}

// Reading a page's existing text is inside the page's time: an extraction that
// would run forever is ended by the page timeout and reported as a timeout, not
// hung on and not mistaken for a page that has text or has none.
func TestOCRSkipIsInsideThePageTimeout(t *testing.T) {
	rec := stubRecognize(t)
	d := openDoc(t, slowPage(t))
	swapExtract(t, func(ctx context.Context, _ *reader.Document, _ int) (string, error) {
		<-ctx.Done() // a page whose text is made never to finish
		return "", ctx.Err()
	})
	start := time.Now()
	res, err := d.OCR(context.Background(), rec, OCROptions{Timeout: 50 * time.Millisecond})
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the run took %v for a 50 ms page timeout", took)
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
	if len(res.Pages) != 1 || res.Pages[0].Skipped != "" {
		t.Errorf("a timed-out page is not a skipped one: %+v", res.Pages)
	}
}

// The context's own deadline reaches the extraction, and a cancelled run is the
// run's error.
func TestOCRSkipIsInsideTheContext(t *testing.T) {
	rec := stubRecognize(t)
	d := openDoc(t, slowPage(t))
	var got context.Context
	swapExtract(t, func(ctx context.Context, _ *reader.Document, _ int) (string, error) {
		got = ctx
		<-ctx.Done()
		return "", ctx.Err()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := d.OCR(ctx, rec, OCROptions{Timeout: time.Hour})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the context's", err)
	}
	if dl, ok := got.Deadline(); !ok || time.Until(dl) > time.Hour {
		t.Errorf("the extraction was given no deadline: %v %v", dl, ok)
	}
}

// What the extraction used is not left for drawing: the renderer is given the
// page's time less what reading the text took.
func TestOCRDrawingGetsWhatReadingTheTextLeft(t *testing.T) {
	rec := stubRecognize(t)
	d := openDoc(t, slowPage(t))
	const timeout = 400 * time.Millisecond
	swapExtract(t, func(context.Context, *reader.Document, int) (string, error) {
		time.Sleep(150 * time.Millisecond)
		return "", nil
	})
	asked := spyRender(t)
	_, _ = d.OCR(context.Background(), rec, OCROptions{Timeout: timeout})
	if *asked <= 0 || *asked > timeout-150*time.Millisecond {
		t.Errorf("the renderer was given %v of a %v page after 150 ms spent reading its text", *asked, timeout)
	}
}

// A reading that finishes just after the page's time is over leaves nothing to
// draw with, and the page is refused as a timeout rather than drawn without a
// limit: a zero budget would mean "no limit" to the renderer.
func TestOCRPageWhoseTimeWentOnReadingIsNotDrawn(t *testing.T) {
	rec := stubRecognize(t)
	d := openDoc(t, slowPage(t))
	swapExtract(t, func(context.Context, *reader.Document, int) (string, error) {
		time.Sleep(60 * time.Millisecond)
		return "", nil
	})
	asked := spyRender(t)
	res, err := d.OCR(context.Background(), rec, OCROptions{Timeout: 20 * time.Millisecond})
	if err == nil {
		t.Error("a page whose time went on reading came back without an error")
	}
	if *asked != 0 {
		t.Errorf("the renderer was asked to draw with %v after the page's time was over", *asked)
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
