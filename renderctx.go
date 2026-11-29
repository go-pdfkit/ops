package ops

import (
	"context"
	"fmt"

	"github.com/go-gfx/gfx/raster"
	"github.com/go-pdfkit/reader"
	"github.com/go-pdfkit/render"
)

// drawContext draws one page with draw, and gives up waiting for it when ctx is
// done.
//
// The renderer takes no context, only a time limit (render.Options.MaxDuration),
// and a file can make a single drawing step cost more than the limit allows for.
// So the drawing runs in a goroutine of its own and the caller stops waiting for
// it: the context's error comes back at once, and the goroutine is ABANDONED,
// to finish by itself when the renderer's own limit ends it. A caller must
// therefore always give the renderer a limit (MaxDuration) when ctx can end
// before the drawing does, and must not rely on the document being unused
// afterwards: the abandoned drawing may still be reading it. A panic in the
// drawing comes back as an error, as it would not if it were left to crash a
// goroutine nobody waits for.
func drawContext(ctx context.Context, draw func(*reader.Document, int, render.Options) (*raster.Image, error),
	d *reader.Document, page int, opt render.Options) (*raster.Image, error) {
	// A context that has ended already starts nothing.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type drawn struct {
		img *raster.Image
		err error
	}
	done := make(chan drawn, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				done <- drawn{nil, fmt.Errorf("ops: drawing page %d panicked: %v", page, p)}
			}
		}()
		img, err := draw(d, page, opt)
		done <- drawn{img, err}
	}()
	select {
	case r := <-done:
		// A drawing that ended because the context did (its time limit is the
		// context's) reports the context's error, whichever case select took.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return r.img, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
