package ops

// Security round 7: a blank-page scan drew every page with half an hour and no
// context, and the scan had no total, so a file of many slow pages ran for as
// many half hours. A page is now drawn for no longer than the scan has left,
// the scan has a limit of its own, and a context ends it.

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

// blankFile is a file of n empty pages.
func blankFile(t *testing.T, n int) []byte {
	t.Helper()
	d := New()
	for i := 0; i < n; i++ {
		d.Blank(100, 100)
	}
	pdf, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return pdf
}

// slowRender replaces the renderer with one that takes each for a time, and
// records the limit it was given.
func slowRender(t *testing.T, each time.Duration, asked *[]time.Duration) {
	t.Helper()
	old := ocrRender
	t.Cleanup(func() { ocrRender = old })
	ocrRender = func(d *reader.Document, i int, o render.Options) (*raster.Image, error) {
		*asked = append(*asked, o.MaxDuration)
		time.Sleep(each)
		return old(d, i, o)
	}
}

// A page is drawn for no longer than the scan has left.
func TestAPageIsDrawnForNoLongerThanTheScanHasLeft(t *testing.T) {
	var asked []time.Duration
	slowRender(t, 0, &asked)
	if _, err := BlankPages(blankFile(t, 1), BlankOptions{Timeout: 2 * time.Second}); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] > 2*time.Second || asked[0] < time.Second {
		t.Errorf("a scan of two seconds drew its page with a limit of %v", asked)
	}
}

// The scan has a limit of its own: pages that are each within their allowance
// are not all drawn once the whole has run out.
func TestTheScanEndsWhenItsTotalDoes(t *testing.T) {
	var asked []time.Duration
	slowRender(t, 40*time.Millisecond, &asked)
	start := time.Now()
	_, err := BlankPages(blankFile(t, 40), BlankOptions{Timeout: 150 * time.Millisecond})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a scan of 40 pages of 40 ms under 150 ms: %v", err)
	}
	if !strings.Contains(err.Error(), "blank-page scan stopped") {
		t.Errorf("the error does not say the scan was stopped: %v", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the scan took %v under a limit of 150 ms", took)
	}
	if len(asked) >= 40 {
		t.Errorf("all %d pages were drawn", len(asked))
	}
	// Later pages are given what is left, not the whole allowance.
	if last := asked[len(asked)-1]; last >= asked[0] {
		t.Errorf("the last page was given %v, the first %v", last, asked[0])
	}
}

// The zero value is a limit too, and a negative one means the same.
func TestTheScanHasALimitByDefault(t *testing.T) {
	for _, to := range []time.Duration{0, -time.Second} {
		var asked []time.Duration
		slowRender(t, 0, &asked)
		if _, err := BlankPages(blankFile(t, 1), BlankOptions{Timeout: to}); err != nil {
			t.Fatal(err)
		}
		if asked[0] > blankPageDraw || asked[0] <= 0 {
			t.Errorf("Timeout %v: the page's limit is %v", to, asked[0])
		}
	}
}

// A context ends the scan at once, whatever the drawing is doing.
func TestAContextEndsTheScanAtOnce(t *testing.T) {
	old := ocrRender
	t.Cleanup(func() { ocrRender = old })
	release := make(chan struct{}, 1) // the abandoned drawing is let go at the end
	t.Cleanup(func() { release <- struct{}{} })
	ocrRender = func(*reader.Document, int, render.Options) (*raster.Image, error) {
		<-release
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := BlankPagesContext(ctx, blankFile(t, 2), BlankOptions{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a drawing that never ends under a context of 50 ms: %v", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the scan waited %v on a context of 50 ms", took)
	}
}

// DropBlankContext carries the context to the scan, and a cancelled one drops
// nothing.
func TestDropBlankContextStopsAndDropsNothing(t *testing.T) {
	d := New()
	d.Blank(100, 100)
	d.Blank(100, 100)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := d.DropBlankContext(ctx, BlankOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled context: %v", err)
	}
	if len(d.pages) != 2 {
		t.Errorf("%d pages left after a scan that never finished", len(d.pages))
	}
}

// A nil context is the background, as it is for the other scans.
func TestANilContextIsTheBackground(t *testing.T) {
	//lint:ignore SA1012 the nil is what is being tested
	if _, err := BlankPagesContext(nil, blankFile(t, 1), BlankOptions{}); err != nil { //nolint:staticcheck
		t.Fatal(err)
	}
}
