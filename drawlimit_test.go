package ops

import (
	"context"
	"testing"
	"time"

	"github.com/go-gfx/gfx/raster"
	"github.com/go-pdfkit/reader"
	"github.com/go-pdfkit/render"
)

// The renderer reads a zero MaxDuration as its own 30 s default, so an OCR
// run documented as having no limit (Timeout < 0, no context deadline) must
// still hand it the ceiling, as deskew and blank do, and never zero.
func TestOCRWithNoLimitGivesTheRendererTheCeiling(t *testing.T) {
	for _, c := range []struct {
		name string
		opt  time.Duration
		want time.Duration
	}{
		{"negative", -1, maxUnlimitedDraw},
		{"unset", 0, defaultOCRTimeout},
	} {
		rec := stubRecognize(t)
		d := openDoc(t, slowPage(t))
		var got render.Options
		old := ocrRender
		ocrRender = func(src *reader.Document, i int, o render.Options) (*raster.Image, error) {
			got = o
			return old(src, i, o)
		}
		_, err := d.OCR(context.Background(), rec, OCROptions{Timeout: c.opt})
		ocrRender = old
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		// Unset is the five-minute default less the time already spent.
		if c.opt < 0 && got.MaxDuration != c.want || c.opt == 0 && (got.MaxDuration <= 0 || got.MaxDuration > c.want) {
			t.Errorf("%s: the renderer was given MaxDuration %v, want %v", c.name, got.MaxDuration, c.want)
		}
	}
}

func TestDrawLimit(t *testing.T) {
	if drawLimit(time.Second) != time.Second || drawLimit(0) != maxUnlimitedDraw || drawLimit(-1) != maxUnlimitedDraw {
		t.Error("drawLimit does not map positive to itself and zero or negative to the ceiling")
	}
}
