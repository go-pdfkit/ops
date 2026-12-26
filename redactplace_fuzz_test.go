package ops

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// FuzzRedactWhereTextIsDrawn places a word under any text matrix and asks for
// the point at the middle of it, as the specification places it (9.4.4), to be
// redacted. Redact may refuse. It may not answer nil and keep the word.
func FuzzRedactWhereTextIsDrawn(f *testing.F) {
	f.Add(int8(8), int8(0), int8(0), int8(8), int16(800), int16(1600))
	f.Add(int8(0), int8(8), int8(-8), int8(0), int16(800), int16(1600))
	f.Add(int8(-8), int8(0), int8(0), int8(-8), int16(3200), int16(1600))
	f.Add(int8(6), int8(6), int8(-6), int8(6), int16(800), int16(800))
	f.Add(int8(8), int8(0), int8(8), int8(8), int16(800), int16(1600))
	f.Add(int8(-8), int8(0), int8(0), int8(8), int16(3200), int16(1600))
	f.Add(int8(8), int8(0), int8(0), int8(0), int16(800), int16(1600))
	f.Fuzz(func(t *testing.T, a, b, c, d int8, e, g int16) {
		num := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
		ma, mb := float64(a)/8, float64(b)/8
		mc, md := float64(c)/8, float64(d)/8
		me, mf := float64(e)/16, float64(g)/16
		pdf := placedPage(t, [4]int{-3000, -3000, 3000, 3000},
			fmt.Sprintf("BT /F1 10 Tf %s %s %s %s %s %s Tm (secret) Tj ET",
				num(ma), num(mb), num(mc), num(md), num(me), num(mf)), nil)
		// Six glyphs of 500 at 10 points are 30 along the baseline.
		x, y := me+15*ma+2.5*mc, mf+15*mb+2.5*md
		out, err := redactPlaced(t, pdf, x-1, y-1, x+1, y+1)
		if err != nil {
			return
		}
		if strings.Contains(string(out), "secret") {
			t.Fatal("nil, and the word is still in the file")
		}
		for _, s := range contentsOf(t, out) {
			if strings.Contains(s, "secret") {
				t.Fatalf("nil, and a page still holds the word: %q", s)
			}
		}
	})
}

// FuzzPlaceAnyContent gives the placement of text any content stream: it must
// answer, with a refusal or a file, and what it saves must open again.
func FuzzPlaceAnyContent(f *testing.F) {
	for _, s := range []string{
		"BT /F1 10 Tf 0 1 -1 0 50 100 Tm (secret) Tj ET",
		"q 0 1 -1 0 0 0 cm BT /F1 10 Tf 2 Tc 3 Tw 50 Tz 4 TL (a) ' 1 2 (b) \" T* [(c) -900 (d)] TJ ET Q",
		"BT /F1 10 Tf 5 Ts 1 2 Td 3 4 TD (a) Tj ET /Nope Do",
		"q q q Q BT /None 1e9 Tf (a) Tj ET",
		"BT /F1 10 Tf 999999999999 0 0 0 0 0 Tm (a) Tj ET",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		if len(body) > 1<<14 {
			return
		}
		pdf := placedPage(t, [4]int{0, 0, 200, 200}, string(body), nil)
		out, err := redactPlaced(t, pdf, 30, 110, 60, 140)
		if err != nil {
			return
		}
		if _, err := Open(out); err != nil {
			t.Fatalf("the redacted file does not open: %v", err)
		}
	})
}
