package main

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

// sharedFontsPDF is pages distinct page objects that all share ONE resource
// dictionary naming fonts distinct font objects: pages x fonts (page, font)
// pairs from a file of pages+fonts objects.
func sharedFontsPDF(pages, fonts int) []byte {
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", ""}
	firstPage := 4
	firstFont := firstPage + pages
	var kids strings.Builder
	for i := 0; i < pages; i++ {
		fmt.Fprintf(&kids, "%d 0 R ", firstPage+i)
		objs = append(objs, "<< /Type /Page /Parent 2 0 R /Resources 3 0 R >>")
	}
	var res strings.Builder
	for i := 0; i < fonts; i++ {
		fmt.Fprintf(&res, "/F%d %d 0 R ", i, firstFont+i)
		objs = append(objs, "<< /Type /Font /Subtype /Type1 /BaseFont /A >>")
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids.String(), pages)
	objs[2] = "<< /Font << " + res.String() + ">> >>"
	return rawPDF(objs...)
}

// TestFontsPageReferencesAreBounded is the memory bomb of the review of #127:
// the page lists of the rows grow by one per font per page, so a file of a few
// hundred KB made them quadratic. The walk must REFUSE, and the bytes it
// allocated are measured whether or not it refused.
func TestFontsPageReferencesAreBounded(t *testing.T) {
	const pages, fonts = 3000, 3000 // 9 million pairs unbounded: >70 MiB of page numbers
	doc, err := reader.Open(sharedFontsPDF(pages, fonts))
	if err != nil {
		t.Fatal(err)
	}
	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	rows, werr := walkFonts(doc, 1, 0)
	runtime.ReadMemStats(&m1)
	alloc := m1.TotalAlloc - m0.TotalAlloc
	t.Logf("rows=%d err=%v allocated=%d MiB", len(rows), werr, alloc>>20)
	if werr == nil {
		t.Errorf("%d x %d (page, font) pairs were listed without a refusal", pages, fonts)
	}
	if alloc > 64<<20 {
		t.Errorf("the walk allocated %d MiB; the page references must be bounded in total", alloc>>20)
	}
	refs := 0
	for _, r := range rows {
		refs += len(r.Pages)
	}
	if refs > maxFontPageRefs {
		t.Errorf("%d page references kept, the bound is %d", refs, maxFontPageRefs)
	}
}

// hasAnyControl reports a control character or DEL, a newline and a tab
// included (hasControl, in objects.go, lets those two through).
func hasAnyControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			return true
		}
	}
	return false
}

func TestFontsHostileNamesNeverReachTheTerminalRaw(t *testing.T) {
	b := rawPDF(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Resources << /Font << /F 4 0 R >> >> >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /A#1B#5B2J#1B#5D0;pwned#07#0AForged#09P9#09Row#7F#C2#9B /Encoding /X#1B#5B31mEnc#0Aoding >>",
	)
	p := writeFontsTemp(t, "inj\x1b[2J.pdf", b)
	for _, args := range [][]string{{"fonts", p}, {"fonts", "-set", p}, {"fonts", p, p}, {"fonts", "-json", p}} {
		code, out, errOut := exec(args...)
		if code != 0 {
			t.Errorf("%v: exit %d: %s", args, code, errOut)
		}
		for _, s := range []string{out, errOut} {
			if strings.Contains(s, "\x1b") || strings.Contains(s, "\x07") || strings.Contains(s, "\x7f") || strings.Contains(s, "\u009b") {
				t.Errorf("%v: a control byte reached the output: %q", args, s)
			}
		}
		if args[1] != "-json" {
			// The table's own newlines and the header are the only ones: a forged
			// row would add a line, and a forged tab a column.
			want := 3 // the header, its rule and one row
			if args[1] == "-set" {
				want = 1
			} else if len(args) == 3 {
				want = 9 // two headed tables with a blank line between them
			}
			if n := strings.Count(out, "\n"); n != want {
				t.Errorf("%v: %d lines, want %d: %q", args, n, want, out)
			}
			if strings.Contains(out, "\t") && args[1] == "-set" && strings.Count(out, "\t") != 2 {
				t.Errorf("%v: a forged tab changed the columns: %q", args, out)
			}
		}
	}
}

func TestFontsEscapeText(t *testing.T) {
	for in, want := range map[string]string{
		"plain Name-1+é":                 "plain Name-1+é",
		"a\x1bb":                         `a\x1bb`,
		"a\tb\nc\x07":                    `a\x09b\x0ac\x07`,
		"\x7f":                           `\x7f`,
		"\xff":                           `\xff`,
		"\u009b":                         `\u009b`,
		"\U000e0001":                     `\U000e0001`,
		"a" + string(rune(0x202e)) + "b": "a\\u202eb",
		"":                               "",
	} {
		if got := escapeText(in); got != want {
			t.Errorf("escapeText(%q) = %q, want %q", in, got, want)
		}
	}
	if hasAnyControl(escapeText("\x1b\x07\n\t\x7f\xc2\x9b")) {
		t.Error("escapeText left a control character")
	}
}

// onePage is a document of one page with the given resources, and the objects
// numbered from 4 after it.
func onePage(resources string, objs ...string) []string {
	return append([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Resources << " + resources + " >> >>",
	}, objs...)
}

func fontRows(t *testing.T, objs ...string) []fontEntry {
	t.Helper()
	doc, err := reader.Open(rawPDF(objs...))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := walkFonts(doc, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestFontsReachedThroughPatternsAndExtGStates(t *testing.T) {
	rows := fontRows(t, onePage("/Pattern << /P 4 0 R >> /ExtGState << /G << /Font [6 0 R 12] >> /N << /LW 1 >> >>",
		streamObj("/PatternType 1 /Resources << /Font << /F 5 0 R >> >>", ""),
		"<< /Type /Font /Subtype /Type1 /BaseFont /InPattern >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /InGState >>")...)
	var names []string
	for _, r := range rows {
		names = append(names, r.Name)
	}
	if strings.Join(names, " ") != "InPattern InGState" {
		t.Errorf("fonts = %v, want [InPattern InGState]", names)
	}
}

func TestFontsDictionaryTakenFromAStream(t *testing.T) {
	rows := fontRows(t, onePage("/Font << /F 4 0 R >>", streamObj("/Type /Font /Subtype /Type1 /BaseFont /AStream", ""))...)
	if len(rows) != 1 || rows[0].Name != "AStream" {
		t.Errorf("rows = %+v, want the font whose dictionary is a stream's", rows)
	}
}

func TestFontsColumnsOfTheLessCommonSorts(t *testing.T) {
	rows := fontRows(t, onePage("/Font << /A 4 0 R /B 6 0 R /C 7 0 R >>",
		"<< /Type /Font /Subtype /Type0 /Encoding /Identity-H /DescendantFonts [5 0 R] >>",
		"<< /Type /Font /Subtype /CIDFontType2 /BaseFont /OnlyInDescendant >>",
		"<< /Type /Font /Subtype /Mystery /BaseFont /Odd >>",
		"<< /Type /Font /Subtype /TrueType /BaseFont /Embedded /FontDescriptor 8 0 R >>",
		"<< /Type /FontDescriptor /FontFile2 9 0 R >>",
		streamObj("", "x"))...)
	got := map[string]string{}
	for _, r := range rows {
		got[r.Name] = r.Type + "|" + r.Encoding
	}
	for name, want := range map[string]string{
		"OnlyInDescendant": "CID TrueType|Identity-H",
		"Odd":              "unknown|Standard",
		"Embedded":         "TrueType|WinAnsi",
	} {
		if got[name] != want {
			t.Errorf("%s: %q, want %q (all: %v)", name, got[name], want, got)
		}
	}
}

func TestFontsAPageThatCannotBeReadIsSkipped(t *testing.T) {
	rows := fontRows(t,
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 9 0 R] /Count 2 >>",
		"<< /Type /Page /Parent 2 0 R /Resources << /Font << /F 4 0 R >> >> >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Readable >>")
	if len(rows) != 1 || rows[0].Name != "Readable" {
		t.Errorf("rows = %+v, want the readable page's font only", rows)
	}
}

func TestFontsCommandLineFailuresAreEscapedAndCounted(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone\x1b[2J.pdf")
	good := writeFontsTemp(t, "ok.pdf", fontsFixture())
	if code, out, errOut := exec("fonts", missing); code != 1 || out != "" || !strings.Contains(errOut, `gone\x1b[2J.pdf`) || strings.Contains(errOut, "\x1b") {
		t.Errorf("table: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if code, out, _ := exec("fonts", "-set", missing); code != 1 || !strings.Contains(out, "\tERR ") || strings.Contains(out, "\x1b") {
		t.Errorf("-set: exit %d, stdout %q", code, out)
	}
	if code, out, _ := exec("fonts", "-json", missing); code != 1 || out != "[]\n" {
		t.Errorf("-json: exit %d, stdout %q, want an empty list", code, out)
	}
	// -f 0 means the first page, as poppler's does.
	_, want, _ := exec("fonts", good)
	if code, got, errOut := exec("fonts", "-f", "0", good); code != 0 || got != want {
		t.Errorf("-f 0: exit %d (%s), table differs from the default", code, errOut)
	}
}
