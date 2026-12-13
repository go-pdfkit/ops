package ops

import (
	"bytes"
	"fmt"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// r20File is n pages sharing ONE content stream that draws ONE gray picture of
// w x h bytes of zeros, deflated twice (a 64 MiB picture is a few hundred bytes).
func r20File(n, w, h int) []byte {
	z := r16Deflate(r16Deflate(make([]byte, w*h)))
	var img bytes.Buffer
	fmt.Fprintf(&img, "7 0 obj<</Type/XObject/Subtype/Image/Width %d/Height %d/BitsPerComponent 8/ColorSpace/DeviceGray/Filter[/FlateDecode/FlateDecode]/Length %d>>stream\n", w, h, len(z))
	img.Write(z)
	img.WriteString("\nendstream endobj\n")
	content := []byte("BT /F1 9 Tf 1 0 0 1 1 1 Tm (hello) Tj ET q 9 0 0 9 0 0 cm /Im1 Do Q\n")
	res := "/Resources<</Font<</F1<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>>>/XObject<</Im1 7 0 R>>>>"
	return r16Gen(n, [][]byte{content}, img.String(), res, func(i int) string { return "/Contents 5 0 R" })
}

// r20Measure runs f and reports TotalAlloc, the peak HeapAlloc sampled every 200
// microseconds, and the wall time.
func r20Measure(f func()) (total, peak int64, wall time.Duration) {
	var stop atomic.Bool
	done := make(chan int64)
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	go func() {
		var m runtime.MemStats
		var p uint64
		for !stop.Load() {
			runtime.ReadMemStats(&m)
			if m.HeapAlloc > p {
				p = m.HeapAlloc
			}
			time.Sleep(200 * time.Microsecond)
		}
		done <- int64(p)
	}()
	start := time.Now()
	f()
	wall = time.Since(start)
	stop.Store(true)
	peak = <-done - int64(before.HeapAlloc)
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	return int64(after.TotalAlloc) - int64(before.TotalAlloc), peak, wall
}

// Open of a small file allocates a bounded multiple of the delivery ceiling,
// whatever the pages and the picture they share: Open reads the structure, and
// decodes no picture.
func TestR20OpenIsBounded(t *testing.T) {
	for _, s := range [][3]int{{1, 8192, 7680}, {40, 8192, 7680}, {400, 1024, 1024}} {
		file := r20File(s[0], s[1], s[2])
		ceiling := int64(32*len(file) + 8<<20)
		var err error
		total, _, _ := r20Measure(func() { _, err = Open(file) })
		t.Logf("pages=%d file=%d B ceiling=%d B Open: TotalAlloc=%d B (%.2fx ceiling) err=%v", s[0], len(file), ceiling, total, float64(total)/float64(ceiling), err)
		if total > 2*ceiling {
			t.Errorf("pages=%d: Open allocated %d B, past twice the delivery ceiling %d B (err=%v)", s[0], total, ceiling, err)
		}
	}
}

// The picture discount is a price, not a pass: whatever the page count or the
// picture size, a whole-document verb over a small file allocates a bounded
// multiple of the delivery ceiling. The bound is asserted on the allocated bytes
// UNCONDITIONALLY (whether the verb returned an error or not): the effect is
// what is bounded, not the error.
func TestR20PictureDiscountRatio(t *testing.T) {
	type shape struct{ n, w, h int }
	for _, s := range []shape{{1, 8192, 7680}, {40, 8192, 7680}, {40, 1024, 7168}, {400, 1024, 1024}} {
		file := r20File(s.n, s.w, s.h)
		ceiling := int64(32*len(file) + 8<<20)
		verbs := []struct {
			name string
			run  func() error
		}{
			{"dropblank", func() error {
				d, err := Open(file)
				if err != nil {
					return err
				}
				_, err = d.DropBlank(BlankOptions{})
				return err
			}},
			{"deskew", func() error {
				d, err := Open(file)
				if err != nil {
					return err
				}
				_, err = d.Deskew(DeskewOptions{})
				return err
			}},
			{"compare", func() error { _, err := Compare(file, file); return err }},
			{"write", func() error {
				d, err := Open(file)
				if err != nil {
					return err
				}
				_, err = d.Bytes()
				return err
			}},
		}
		for _, v := range verbs {
			var err error
			total, peak, wall := r20Measure(func() { err = v.run() })
			ratio := float64(total) / float64(ceiling)
			t.Logf("pages=%d picture=%dx%d file=%d B ceiling=%d B %s: TotalAlloc=%d B (%.1fx ceiling) peakHeap=%d B wall=%v err=%v",
				s.n, s.w, s.h, len(file), ceiling, v.name, total, ratio, peak, wall, err)
			if ratio > 16 {
				t.Errorf("pages=%d %dx%d %s: TotalAlloc is %.1fx the delivery ceiling (err=%v): the bound is 16x", s.n, s.w, s.h, v.name, ratio, err)
			}
		}
	}
}
