package ops

import (
	"testing"

	"github.com/go-gfx/gfx/raster"
	"github.com/go-pdfkit/reader"
	"github.com/go-pdfkit/render"
)

// BlankPages draws somebody else's file, so every page is drawn under a time
// limit and a memory limit, like the other draws here.
func TestBlankPagesDrawsUnderBothLimits(t *testing.T) {
	old := ocrRender
	t.Cleanup(func() { ocrRender = old })
	var got render.Options
	ocrRender = func(d *reader.Document, i int, o render.Options) (*raster.Image, error) {
		got = o
		return old(d, i, o)
	}
	d := New()
	d.Blank(100, 100)
	pdf, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := BlankPages(pdf, BlankOptions{}); err != nil {
		t.Fatal(err)
	}
	if got.MaxDuration != maxUnlimitedDraw || got.MaxBytes != blankMaxBytes {
		t.Fatalf("drawn with MaxDuration %v, MaxBytes %d; want %v, %d",
			got.MaxDuration, got.MaxBytes, maxUnlimitedDraw, int64(blankMaxBytes))
	}
}
