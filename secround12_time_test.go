// Copyright (c) 2026, the go-pdfkit/ops authors
// All rights reserved.
//
// SPDX-License-Identifier: BSD-3-Clause

package ops

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"github.com/go-gfx/gfx/raster"
	"github.com/go-pdfkit/reader"
	"github.com/go-pdfkit/render"
)

// A chunk length near 2^32 is refused, not added to a position: on a 32-bit
// build i+12+n wraps and passes the check.
func TestR12PNGChunkLengthNearTheTop(t *testing.T) {
	good := pngWith(t, "pHYs", phys(47244, 47244, 1))
	for _, n := range []uint32{0xFFFFFFFF, 0xFFFFFFF4, 0xFFFFFFF0, 1 << 31} {
		broken := append([]byte{}, good...)
		binary.BigEndian.PutUint32(broken[8:], n)
		if _, _, ok := pngDPI(broken); ok {
			t.Errorf("a chunk of %d bytes was read", n)
		}
	}
}

// A name tree whose budget is spent stops at its next kid, in both walks.
func TestR12NameTreesStopWhenTheBudgetIsSpent(t *testing.T) {
	src, err := reader.Open(simple(t, 1))
	if err != nil {
		t.Fatal(err)
	}
	leaf := func(k string) reader.Dict {
		return reader.Dict{"Names": reader.Array{reader.String(k), reader.Integer(1)}}
	}
	tree := reader.Dict{"Kids": reader.Array{leaf("a"), leaf("b")}}

	budget := 1 // the root takes it
	if _, ok := searchNameTree(src, tree, "b", 0, &budget); ok {
		t.Error("searchNameTree went on past its budget")
	}
	budget = 1
	n := 0
	walkNameTree(src, tree, 0, &budget, func(string, reader.Object) { n++ })
	if n != 0 {
		t.Errorf("walkNameTree visited %d entries past its budget", n)
	}
	// With room, both find what is there.
	budget = 100
	if _, ok := searchNameTree(src, tree, "b", 0, &budget); !ok {
		t.Error("searchNameTree lost a name within its budget")
	}
}

// Drawing time is bounded for the whole call, not per page.
func TestR12TotalDrawTimeIsBounded(t *testing.T) {
	oldTotal, oldRender := maxTotalDraw, ocrRender
	defer func() { maxTotalDraw, ocrRender = oldTotal, oldRender }()
	maxTotalDraw = 60 * time.Millisecond
	calls := 0
	var longest time.Duration
	ocrRender = func(src *reader.Document, i int, o render.Options) (*raster.Image, error) {
		calls++
		longest = max(longest, o.MaxDuration)
		time.Sleep(20 * time.Millisecond)
		return &raster.Image{W: 4, H: 4, Pix: make([]uint8, 64)}, nil
	}
	pdf := simple(t, 40)

	if _, err := BlankPages(pdf, BlankOptions{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("BlankPages: %v", err)
	}
	if calls >= 40 || longest > maxTotalDraw {
		t.Fatalf("BlankPages drew %d pages, a page was given %v", calls, longest)
	}

	calls, longest = 0, 0
	if _, err := SkewAnglesContext(context.Background(), pdf, DeskewOptions{Timeout: -1}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("SkewAngles: %v", err)
	}
	if calls >= 40 || longest > maxTotalDraw {
		t.Fatalf("SkewAngles drew %d pages, a page was given %v", calls, longest)
	}

	// A context that ends sooner keeps its own end.
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	calls = 0
	if _, err := BlankPagesContext(ctx, pdf, BlankOptions{}); !errors.Is(err, context.DeadlineExceeded) || calls > 2 {
		t.Fatalf("BlankPagesContext: %v after %d draws", err, calls)
	}
	// And a nil one is the background.
	maxTotalDraw = time.Hour
	if _, err := BlankPagesContext(nil, simple(t, 1), BlankOptions{}); err != nil { //nolint:staticcheck
		t.Fatalf("a nil context: %v", err)
	}
}

// A draw cut short by the deadline is reported as the deadline, not as a fault
// of the page; any other failure names its page.
func TestR12PageErrorKeepsTheContextsEnd(t *testing.T) {
	boom := errors.New("boom")
	ctx, cancel := context.WithCancel(context.Background())
	if err := pageError(ctx, 3, boom); err == nil || err.Error() != "page 3: boom" || !errors.Is(err, boom) {
		t.Fatalf("a live context: %v", err)
	}
	cancel()
	if err := pageError(ctx, 3, boom); err != context.Canceled {
		t.Fatalf("an ended context: %v", err)
	}
}

func TestR12OCRTotalDrawTimeIsBounded(t *testing.T) {
	old := maxTotalDraw
	defer func() { maxTotalDraw = old }()
	maxTotalDraw = time.Nanosecond
	d := openDoc(t, scanPDF(t, scanLines, 0, 0))
	if _, err := d.OCR(context.Background(), testRecognizer(t), OCROptions{}); err == nil {
		t.Fatal("OCR ran past the total")
	}
}

// Outlining a write is over by one time, whatever the pages and sources.
func TestR12OutliningHasATimeLimit(t *testing.T) {
	oldClock, oldMax := outlineClock, maxOutlineTime
	defer func() { outlineClock, maxOutlineTime = oldClock, oldMax }()
	now := time.Unix(1_000_000, 0)
	outlineClock = func() time.Time { return now }
	maxOutlineTime = time.Minute
	o := &outliner{end: &outlineTime{at: now.Add(maxOutlineTime)}}
	if err := o.charge(1); err != nil {
		t.Fatal(err)
	}
	now = now.Add(maxOutlineTime + time.Second)
	if err := o.charge(1); !errors.Is(err, ErrOutlineTooLarge) {
		t.Fatalf("after the time: %v", err)
	}
}
