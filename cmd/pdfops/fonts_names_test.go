package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// longName is a name that decodes to n bytes, each one a control byte that
// escapeText prints as \x01 (4 bytes of text per byte of name).
func longName(n int) string { return "/" + strings.Repeat("#01", n) }

// namesPDF is `fonts` fonts that all take one 100 000-byte /BaseFont by
// reference: referenced (each font its own object) or inline in one resource
// dictionary.
func namesPDF(fonts int, inline bool) []byte {
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>", "", longName(100000)}
	var res strings.Builder
	for i := 0; i < fonts; i++ {
		if inline {
			fmt.Fprintf(&res, "/F%d << /Type /Font /Subtype /Type1 /BaseFont 4 0 R >> ", i)
			continue
		}
		fmt.Fprintf(&res, "/F%d %d 0 R ", i, 5+i)
		objs = append(objs, "<< /Type /Font /Subtype /Type1 /BaseFont 4 0 R >>")
	}
	objs[2] = "<< /Type /Page /Parent 2 0 R /Resources << /Font << " + res.String() + ">> >> >>"
	return rawPDF(objs...)
}

// A name is cut to maxNameBytes, with a marker, and its bytes are charged: 1500
// fonts sharing a 100 000-byte name held 632 MiB and wrote 600 MB, 2000 inline
// ones took 10.6 s (round 4 of the review).
func TestFontsALongNameIsCutAndCharged(t *testing.T) {
	for _, inline := range []bool{false, true} {
		n := 1500
		if inline {
			n = 2000
		}
		rows, err, alloc, took := measuredWalk(t, namesPDF(n, inline))
		t.Logf("inline=%t rows=%d err=%v allocated=%d MiB took=%v", inline, len(rows), err, alloc>>20, took)
		if err != nil {
			t.Fatalf("inline=%t: %v", inline, err)
		}
		if alloc > 64<<20 || took > 3*time.Second {
			t.Errorf("inline=%t: allocated %d MiB in %v", inline, alloc>>20, took)
		}
		out := 0
		for _, r := range rows {
			out += len(r.Name)
			if !strings.Contains(r.Name, nameMarker) || len(r.Name) > 4*maxNameBytes {
				t.Errorf("inline=%t: name %d bytes %q: not cut with its marker", inline, len(r.Name), r.Name[:20])
			}
		}
		if limit := len(rows) * 4 * maxNameBytes; out > limit {
			t.Errorf("inline=%t: %d bytes of names for %d rows", inline, out, len(rows))
		}
		for _, r := range rows {
			for _, s := range r.names {
				if len(s) > maxNameBytes {
					t.Fatalf("a kept name of %d bytes", len(s))
				}
			}
		}
	}
}

// The CLI writes a bounded answer for the same files, in every format.
func TestFontsALongNameWritesABoundedAnswer(t *testing.T) {
	p := writeFontsTemp(t, "longnames.pdf", namesPDF(1500, false))
	for _, a := range [][]string{{"fonts", p}, {"fonts", "-set", p}, {"fonts", "-json", p}} {
		code, out, errOut := exec(a...)
		if code != 0 || len(out) > 4<<20 {
			t.Errorf("%v: exit %d, %d bytes written, stderr %q", a, code, len(out), errOut)
		}
	}
}

// The rows' own bytes are bounded in total: distinct names, each of the
// longest size, until the budget refuses.
func TestFontsTheOutputBytesAreBounded(t *testing.T) {
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>", ""}
	var res strings.Builder
	for i := 0; i < 40000; i++ {
		fmt.Fprintf(&res, "/F%d %d 0 R ", i, 4+i)
		objs = append(objs, fmt.Sprintf("<< /Type /Font /Subtype /Type1 /BaseFont /%s%d >>", strings.Repeat("N", 100), i))
	}
	objs[2] = "<< /Type /Page /Parent 2 0 R /Resources << /Font << " + res.String() + ">> >> >>"
	// 40000 rows of ~105 + 4 x 105 bytes pass 16 MiB.
	rows, err, alloc, took := measuredWalk(t, rawPDF(objs...))
	t.Logf("rows=%d err=%v allocated=%d MiB took=%v", len(rows), err, alloc>>20, took)
	if err == nil || !strings.Contains(err.Error(), "bytes of font names") {
		t.Errorf("err = %v, want the output byte budget", err)
	}
	if took > 10*time.Second {
		t.Errorf("took %v", took)
	}
}

// keep charges every byte it reads; show escapes a name once and keeps at most
// maxFontRows of them.
func TestFontsKeepAndShowAreBounded(t *testing.T) {
	w := &fontWalker{escaped: map[string]string{}, read: maxFontTextBytes}
	if got := w.keep(strings.Repeat("a", 500)); len(got) != maxNameBytes || !strings.HasSuffix(got, nameMarker) {
		t.Errorf("keep = %q", got)
	}
	if w.err == nil {
		t.Error("keep past the read budget set no error")
	}
	w = &fontWalker{escaped: map[string]string{}}
	if got := w.keep("short"); got != "short" || w.err != nil {
		t.Errorf("keep short = %q, %v", got, w.err)
	}
	if w.show("\x01") != `\x01` || w.show("\x01") != `\x01` || len(w.escaped) != 1 {
		t.Errorf("show did not memoize: %v", w.escaped)
	}
	if a := testing.AllocsPerRun(100, func() { w.show("\x01") }); a != 0 {
		t.Errorf("a remembered name cost %v allocations to show again", a)
	}
	for i := 0; i < maxEscapes+10; i++ {
		w.show(fmt.Sprint("n", i))
	}
	if len(w.escaped) > maxEscapes {
		t.Errorf("%d escapes kept", len(w.escaped))
	}
}
