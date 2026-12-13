package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-pdfkit/reader"
)

// TestFontsSubsetTag comes first in the file on purpose: the tests below run
// names of six bytes ("[none]") through it, and if its length guard were gone
// they would crash the binary before this assertion could say why.
func TestFontsSubsetTag(t *testing.T) {
	for n, want := range map[string]bool{
		"ABCDEF+X": true, "abcdef+X": false, "ABCDEf+X": false,
		"ABC@EF+X": false, "ABC[EF+X": false, "ABCDEF-X": false, "ABCDEF": false, "": false,
	} {
		noPanic(t, fmt.Sprintf("hasSubsetTag(%q)", n), func() {
			if got := hasSubsetTag(n); got != want {
				t.Errorf("hasSubsetTag(%q) = %t, want %t", n, got, want)
			}
		})
	}
}

// TestFontsOfAnUnreadableFile is second for the same reason: the command
// tests below give the tool files that do not read.
func TestFontsOfAnUnreadableFile(t *testing.T) {
	c := &context{out: io.Discard, errOut: io.Discard}
	for name, path := range map[string]string{
		"missing": filepath.Join(t.TempDir(), "absent.pdf"),
		"garbage": writeFontsTemp(t, "garbage.pdf", []byte("not a pdf")),
	} {
		noPanic(t, name, func() {
			fonts, pages, err := c.fontsOf(path, 1, 0)
			if err == nil || fonts != nil || pages != 0 {
				t.Errorf("%s: fontsOf = %v, %d, %v; want an error and nothing else", name, fonts, pages, err)
			}
		})
	}
}

// rawPDF writes a PDF from numbered object bodies (object i+1 is objs[i]),
// with a correct cross-reference table: both our parser and poppler's accept
// it without repairing anything, so the comparison is about fonts and not
// about recovery.
func rawPDF(objs ...string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return b.Bytes()
}

func streamObj(dict, data string) string {
	return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(data), data)
}

// fontsFixture is one page that uses a font of every sort this command names:
// a subset embedded Type 1 with a /Differences encoding and a ToUnicode map,
// a Helvetica nobody embedded, a Type 0 composite font over an embedded
// TrueType, a Type 3 font whose glyph procedures draw with another font, and a
// form XObject that draws with a font of its own.
func fontsFixture() []byte { return fontsFixtureWith("/Resources << /Font << /G1 13 0 R >> >>") }

// fontsFixtureWith lets the Type 3 font's own resources be replaced: poppler
// does not look inside them, this tool does, so the oracle compares a fixture
// whose Type 3 font has none.
func fontsFixtureWith(t3res string) []byte {
	return rawPDF(
		/*1*/ "<< /Type /Catalog /Pages 2 0 R >>",
		/*2*/ "<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 /Resources << /Font << /F2 7 0 R >> /XObject << /Fm 14 0 R >> >> >>",
		/*3*/ "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Contents 15 0 R /Resources << /Font << /F1 5 0 R /F3 9 0 R /F4 12 0 R >> /XObject << /Fm 14 0 R >> >> >>",
		/*4*/ "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Contents 15 0 R >>",
		/*5*/ "<< /Type /Font /Subtype /Type1 /BaseFont /ABCDEF+Subsetty /FirstChar 65 /LastChar 65 /Widths [500] /FontDescriptor 6 0 R /ToUnicode 16 0 R /Encoding << /Type /Encoding /Differences [65 /A] >> >>",
		/*6*/ "<< /Type /FontDescriptor /FontName /ABCDEF+Subsetty /Flags 4 /FontFile 17 0 R >>",
		/*7*/ "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
		/*8*/ "<< /Type /Font /Subtype /TrueType /BaseFont /Unused-Font >>",
		/*9*/ "<< /Type /Font /Subtype /Type0 /BaseFont /GHIJKL+Composite-Identity-H /Encoding /Identity-H /DescendantFonts [10 0 R] /ToUnicode 16 0 R >>",
		/*10*/ "<< /Type /Font /Subtype /CIDFontType2 /BaseFont /GHIJKL+Composite /CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> /FontDescriptor 11 0 R >>",
		/*11*/ "<< /Type /FontDescriptor /FontName /GHIJKL+Composite /Flags 4 /FontFile2 17 0 R >>",
		/*12*/ "<< /Type /Font /Subtype /Type3 /FontBBox [0 0 1 1] /FontMatrix [1 0 0 1 0 0] /CharProcs << /a 15 0 R >> /Encoding << /Type /Encoding /Differences [97 /a] >> /FirstChar 97 /LastChar 97 /Widths [1] "+t3res+" >>",
		/*13*/ "<< /Type /Font /Subtype /TrueType /BaseFont /Courier /Encoding /MacRomanEncoding >>",
		/*14*/ streamObj("/Type /XObject /Subtype /Form /BBox [0 0 1 1] /Resources << /Font << /H1 18 0 R >> /XObject << /Fm 14 0 R >> >>", "BT /H1 1 Tf ET"),
		/*15*/ streamObj("", "BT /F1 12 Tf (A) Tj ET"),
		/*16*/ streamObj("", "/CIDInit /ProcSet findresource begin endcmap"),
		/*17*/ streamObj("", "not a font program"),
		/*18*/ "<< /Type /Font /Subtype /Type1 /BaseFont /Times-Roman >>",
	)
}

// edgeFixture is one page using every font dictionary in fonts, the encoding
// and embedding variants whose pdffonts column is not obvious from the spec.
// Objects 1-4 are the tree, 5 is a font program, 6 a ToUnicode map, 7 a CMap
// stream, 8-10 are font files of each kind; the fonts follow, numbered from 11.
func edgeFixture(fonts ...string) []byte {
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"", // the page, below
		"<< /Type /Font /Subtype /Type1 /BaseFont /Placeholder >>",
		streamObj("", "not a font program"),
		streamObj("", "/CIDInit /ProcSet findresource begin endcmap"),
		streamObj("/CMapName /Custom-Map /Type /CMap", "endcmap"),
		streamObj("/Subtype /Type1C", "x"),
		streamObj("/Subtype /OpenType", "x"),
		streamObj("/Subtype /CIDFontType0C", "x"),
	}
	var res strings.Builder
	for i, f := range fonts {
		objs = append(objs, f)
		fmt.Fprintf(&res, "/F%d %d 0 R ", i, 11+i)
	}
	objs[2] = "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 1 1] /Resources << /Font << " + res.String() + " /Inline << /Type /Font /Subtype /Type1 /BaseFont /Inlined >> >> >> >>"
	return rawPDF(objs...)
}

func descriptor(name, file string) string {
	return "<< /Type /FontDescriptor /FontName /" + name + " /Flags 32 " + file + " >>"
}

func edgeFonts() []string {
	return []string{
		"<< /Type /Font /Subtype /Type1 /BaseFont /Symbol >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /StandardEncoding >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Courier /Encoding /MacExpertEncoding >>",
		"<< /Type /Font /Subtype /TrueType /BaseFont /Arial >>",
		"<< /Type /Font /Subtype /TrueType /BaseFont /Arial-Bold /Encoding << /BaseEncoding /MacRomanEncoding >> >>",
		"<< /Type /Font /Subtype /TrueType /BaseFont /Arial-Italic /Encoding << /BaseEncoding /WinAnsiEncoding /Differences [32 /space] >> >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Palatino /Encoding << /Differences [32 /space] >> >>",
		"<< /Type /Font /Subtype /MMType1 /BaseFont /MyriadMM >>",
		"<< /Type /Font /Subtype /Type1 /FirstChar 0 /LastChar 0 /Widths [0] >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /EmbC /FontDescriptor " + descriptor("EmbC", "/FontFile3 8 0 R") + " /Encoding /WinAnsiEncoding >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /EmbOT /FontDescriptor " + descriptor("EmbOT", "/FontFile3 9 0 R") + " /Encoding /WinAnsiEncoding >>",
		"<< /Type /Font /Subtype /TrueType /BaseFont /EmbTT /FontDescriptor " + descriptor("EmbTT", "/FontFile2 5 0 R") + " /Encoding /WinAnsiEncoding >>",
		"<< /Type /Font /Subtype /TrueType /BaseFont /EmbTTOT /FontDescriptor " + descriptor("EmbTTOT", "/FontFile3 9 0 R") + " /Encoding /MacRomanEncoding >>",
		"<< /Type /Font /Subtype /Type0 /BaseFont /CidC /Encoding /Identity-V /DescendantFonts [<< /Type /Font /Subtype /CIDFontType0 /BaseFont /CidC /FontDescriptor " + descriptor("CidC", "/FontFile3 10 0 R") + " >>] >>",
		"<< /Type /Font /Subtype /Type0 /BaseFont /CidOT /Encoding 7 0 R /DescendantFonts [<< /Type /Font /Subtype /CIDFontType0 /BaseFont /CidOT /FontDescriptor " + descriptor("CidOT", "/FontFile3 9 0 R") + " >>] >>",
		"<< /Type /Font /Subtype /Type0 /BaseFont /Cid2OT /Encoding /Identity-H /ToUnicode 6 0 R /DescendantFonts [<< /Type /Font /Subtype /CIDFontType2 /BaseFont /Cid2OT /FontDescriptor " + descriptor("Cid2OT", "/FontFile3 9 0 R") + " >>] >>",
		"<< /Type /Font /Subtype /Type0 /BaseFont /CidFile /Encoding /Identity-H /DescendantFonts [<< /Type /Font /Subtype /CIDFontType0 /BaseFont /CidFile /FontDescriptor " + descriptor("CidFile", "/FontFile 5 0 R") + " >>] >>",
		"<< /Type /Font /Subtype /Type3 /FontBBox [0 0 1 1] /FontMatrix [1 0 0 1 0 0] /CharProcs << >> /Encoding /WinAnsiEncoding /FirstChar 0 /LastChar 0 /Widths [0] >>",
		"<< /Type /Font /Subtype /Type3 /Name /T3 /FontBBox [0 0 1 1] /FontMatrix [1 0 0 1 0 0] /CharProcs << >> /Encoding << /Differences [0 /a] >> /FirstChar 0 /LastChar 0 /Widths [0] >>",
	}
}

func writeFontsTemp(t *testing.T, name string, b []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFontsColumnsOfEverySort(t *testing.T) {
	path := writeFontsTemp(t, "fx.pdf", fontsFixture())
	code, out, errOut := exec("fonts", "-json", path)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	var docs []jsonFonts
	if err := json.Unmarshal([]byte(out), &docs); err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 || docs[0].Pages != 2 {
		t.Fatalf("unexpected document list: %+v", docs)
	}
	by := map[string]fontEntry{}
	for _, f := range docs[0].Fonts {
		by[f.Name] = f
	}
	want := map[string]fontEntry{
		// a subset font: tagged, embedded, with a ToUnicode map
		"ABCDEF+Subsetty": {Name: "ABCDEF+Subsetty", Type: "Type 1", Encoding: "Custom", Emb: true, Sub: true, Uni: true, Num: 5, Pages: []int{1}},
		// a font the file does not carry
		"Helvetica": {Name: "Helvetica", Type: "Type 1", Encoding: "WinAnsi", Num: 7, Pages: []int{2}},
		// a Type 0 font: the type and the embedding come from the descendant
		"GHIJKL+Composite-Identity-H": {Name: "GHIJKL+Composite-Identity-H", Type: "CID TrueType", Encoding: "Identity-H", Emb: true, Sub: true, Uni: true, Num: 9, Pages: []int{1}},
		// Type 3 has no BaseFont and counts as embedded; its resources are walked
		"[none]":      {Name: "[none]", Type: "Type 3", Encoding: "Custom", Emb: true, Num: 12, Pages: []int{1}},
		"Courier":     {Name: "Courier", Type: "TrueType", Encoding: "MacRoman", Num: 13, Pages: []int{1}},
		"Times-Roman": {Name: "Times-Roman", Type: "Type 1", Encoding: "Standard", Num: 18, Pages: []int{1, 2}},
	}
	for name, w := range want {
		g, ok := by[name]
		if !ok {
			t.Errorf("%s is not listed", name)
			continue
		}
		g.names = nil
		if fmt.Sprint(g) != fmt.Sprint(w) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, g, w)
		}
	}
	if _, ok := by["Unused-Font"]; ok {
		t.Error("a font no page reaches is listed")
	}
	if len(by) != len(want) {
		t.Errorf("%d fonts listed, want %d: %v", len(by), len(want), by)
	}
}

func TestFontsPageRange(t *testing.T) {
	path := writeFontsTemp(t, "fx.pdf", fontsFixture())
	_, out, _ := exec("fonts", "-f", "2", "-l", "2", path)
	if strings.Contains(out, "Subsetty") || !strings.Contains(out, "Helvetica") {
		t.Errorf("-f 2 -l 2 lists the wrong fonts:\n%s", out)
	}
}

func TestFontsSetIsTheScannersLine(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "b.pdf"), fontsFixture(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.pdf"), rawPDF(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 1 1] /Resources << /Font << /F 4 0 R >> >> >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /ZZZZZZ+Only >>",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "broken.pdf"), []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, _ := exec("fonts", "-set", dir)
	if code != 1 {
		t.Errorf("a file that cannot be read must show in the exit status, got %d", code)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("want one line per file, got %q", out)
	}
	if lines[0] != "a\tP1\tOnly" {
		t.Errorf("line 1 = %q", lines[0])
	}
	// The two names of the Type 0 font are both there, as the byte scanner
	// found both; the subset tags are gone; the order is sorted.
	wantB := "b\tP2\tComposite Composite-Identity-H Courier Helvetica Subsetty Times-Roman"
	if lines[1] != wantB {
		t.Errorf("line 2 = %q\n   want %q", lines[1], wantB)
	}
	if !strings.HasPrefix(lines[2], "broken\tERR ") {
		t.Errorf("line 3 = %q", lines[2])
	}
}

func TestFontsOptionsAreChecked(t *testing.T) {
	for _, args := range [][]string{{"fonts"}, {"fonts", "-json", "-set", "x.pdf"}, {"fonts", "-nope", "x.pdf"}} {
		if code, _, _ := exec(args...); code != 1 {
			t.Errorf("%v: exit %d, want 1", args, code)
		}
	}
}

// fontRowsOf is the table's rows, order forgotten: pdffonts lists a dictionary in
// file order and a parser that holds one in a map cannot, so what is compared
// is the multiset.
func fontRowsOf(table string) []string {
	var rows []string
	for i, l := range strings.Split(strings.TrimSuffix(table, "\n"), "\n") {
		if i < 2 || l == "" {
			continue
		}
		rows = append(rows, l)
	}
	sort.Strings(rows)
	return rows
}

// TestFontsMatchPdffonts is the oracle: on the same file, the same rows as
// poppler's pdffonts. It is skipped, and says so, where pdffonts is absent.
// PDFOPS_FONTS_ORACLE may name more files (a list separated by the OS path
// list separator), for a machine with a corpus.
func TestFontsMatchPdffonts(t *testing.T) {
	oracle, err := osexec.LookPath("pdffonts")
	if err != nil {
		t.Skip("SKIPPED, NOT PASSED: pdffonts (poppler) is not installed, so there is no oracle to compare the table with")
	}
	files := map[string][]byte{"fixture": fontsFixtureWith(""), "edge": edgeFixture(edgeFonts()...)}
	paths := map[string]string{}
	for name, b := range files {
		paths[name] = writeFontsTemp(t, name+".pdf", b)
	}
	if m, _ := filepath.Glob("../../testdata/*.pdf"); len(m) > 0 {
		for _, p := range m {
			paths[filepath.Base(p)] = p
		}
	}
	for _, p := range filepath.SplitList(os.Getenv("PDFOPS_FONTS_ORACLE")) {
		if p != "" {
			paths[p] = p
		}
	}
	for name, p := range paths {
		_, ours := files[name] // a file this test writes MUST be compared; a corpus file may be one poppler refuses
		ranges := [][]string{nil, {"-f", "2", "-l", "2"}}
		if name == "edge" {
			ranges = ranges[:1] // one page: poppler refuses page 2, rightly
		}
		for _, rng := range ranges {
			want := osexec.Command(oracle, append(append([]string{}, rng...), p)...)
			var stdout bytes.Buffer
			want.Stdout = &stdout
			if err := want.Run(); err != nil {
				if ours {
					t.Errorf("%s %v: pdffonts refused our own fixture (%v): NOT COMPARED", name, rng, err)
				} else {
					t.Logf("SKIPPED, NOT COMPARED: %s %v: pdffonts refused this corpus file (%v)", name, rng, err)
				}
				continue
			}
			code, got, errOut := exec(append(append([]string{"fonts"}, rng...), p)...)
			if code != 0 {
				t.Errorf("%s: exit %d: %s", name, code, errOut)
				continue
			}
			g, w := fontRowsOf(got), fontRowsOf(stdout.String())
			if strings.Join(g, "\n") != strings.Join(w, "\n") {
				t.Errorf("%s %v differs from pdffonts\n--- ours\n%s\n--- pdffonts\n%s", name, rng, strings.Join(g, "\n"), strings.Join(w, "\n"))
			}
		}
	}
}

// TestFontsHostileFilesTerminate gives the walker the documents it must not
// follow forever: a form that draws itself, a chain of forms deeper than the
// bound, a diamond ladder whose paths double at every rung, and a Type 3 font
// whose own resources use it.
func TestFontsHostileFilesTerminate(t *testing.T) {
	selfForm := rawPDF(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Resources << /XObject << /A 4 0 R >> >> >>",
		streamObj("/Subtype /Form /Resources << /XObject << /A 4 0 R >> /Font << /F 5 0 R >> >>", ""),
		"<< /Type /Font /Subtype /Type3 /Resources << /Font << /F 5 0 R >> >> >>",
	)
	var objs []string
	objs = append(objs, "<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Resources << /XObject << /A 4 0 R >> >> >>")
	const rungs = 60
	for i := 0; i < rungs; i++ { // object 4+i draws object 5+i twice, by two names
		n := 5 + i
		objs = append(objs, streamObj(fmt.Sprintf("/Subtype /Form /Resources << /XObject << /L %d 0 R /R %d 0 R >> >>", n, n), ""))
	}
	objs = append(objs, "<< /Type /Font /Subtype /Type1 /BaseFont /Deep >>")
	ladder := rawPDF(objs...)
	for name, b := range map[string][]byte{"self": selfForm, "ladder": ladder} {
		p := writeFontsTemp(t, name+".pdf", b)
		done := make(chan string, 1)
		go func() {
			code, _, errOut := exec("fonts", p)
			switch {
			case name == "ladder" && (code != 1 || !strings.Contains(errOut, "giving up")):
				// 60 rungs are deeper than the bound: a refusal, not a cutoff.
				done <- fmt.Sprintf("exit %d, want a refusal: %s", code, errOut)
			case name != "ladder" && code != 0:
				done <- fmt.Sprintf("exit %d: %s", code, errOut)
			default:
				done <- ""
			}
		}()
		select {
		case msg := <-done:
			if msg != "" {
				t.Errorf("%s: %s", name, msg)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("%s: the walk did not terminate within 30 s", name)
		}
	}
}

func TestFontsBoundsRefuse(t *testing.T) {
	b := rawPDF(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Resources << /Font << /F 4 0 R >> >> >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /X >>",
	)
	doc, err := reader.Open(b)
	if err != nil {
		t.Fatal(err)
	}
	w := &fontWalker{doc: doc, byRef: map[reader.Ref]*fontEntry{}, inline: map[string]*fontEntry{}, steps: maxFontSteps, escaped: map[string]string{}}
	w.seen = map[reader.Ref]bool{}
	w.resources(reader.Dict{}, 0)
	if w.err == nil {
		t.Error("the step budget is not enforced")
	}
}

// TestFontsBadOptionsOnARealFile gives the option errors a file that reads,
// so the refusal can only come from the options themselves.
func TestFontsBadOptionsOnARealFile(t *testing.T) {
	path := writeFontsTemp(t, "fx.pdf", fontsFixture())
	for _, args := range [][]string{{"fonts", "-nope", path}, {"fonts", "-json", "-set", path}} {
		code, out, _ := exec(args...)
		if code != 1 || out != "" {
			t.Errorf("%v: exit %d, stdout %q; want exit 1 and nothing written", args, code, out)
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestFontsJSONWriteFailureIsAnError(t *testing.T) {
	path := writeFontsTemp(t, "fx.pdf", fontsFixture())
	c := &context{out: failingWriter{}, errOut: io.Discard}
	if err := runFonts(c, []string{"-json", path}); err == nil {
		t.Error("a JSON answer that could not be written is reported as success")
	}
}

// walkerOf opens a document built from numbered objects and a walker over it.
func walkerOf(t *testing.T, objs ...string) *fontWalker {
	t.Helper()
	doc, err := reader.Open(rawPDF(objs...))
	if err != nil {
		t.Fatal(err)
	}
	return &fontWalker{doc: doc, byRef: map[reader.Ref]*fontEntry{}, inline: map[string]*fontEntry{}, seen: map[reader.Ref]bool{}, page: 1, escaped: map[string]string{}}
}

// listedNames is the Name column of every font the pages of a document use.
func listedNames(t *testing.T, objs ...string) []string {
	t.Helper()
	doc, err := reader.Open(rawPDF(objs...))
	if err != nil {
		t.Fatal(err)
	}
	fonts, err := walkFonts(doc, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range fonts {
		names = append(names, f.Name)
	}
	sort.Strings(names)
	return names
}

var fontsTree = []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>"}

func TestFontsObjIsNullWhenUnresolvable(t *testing.T) {
	// Object 4 is a reference to itself: Resolve gives up with an error.
	w := walkerOf(t, append(append([]string{}, fontsTree...), "<< /Type /Page /Parent 2 0 R >>", "4 0 R")...)
	for _, o := range []reader.Object{nil, reader.Ref{Num: 4}, reader.Ref{Num: 999}} {
		if got := w.obj(o); got != (reader.Null{}) {
			t.Errorf("obj(%v) = %#v, want Null", o, got)
		}
	}
}

func TestFontsSortedKeysOrder(t *testing.T) {
	d := reader.Dict{
		"z": reader.Name("direct"),
		"a": reader.Ref{Num: 9},
		"b": reader.Ref{Num: 2},
		"c": reader.Ref{Num: 0},
		"y": reader.Name("direct"),
		"x": reader.Name("direct"),
	}
	got := fmt.Sprint(sortedKeys(d))
	if want := "[x y z c b a]"; got != want {
		t.Errorf("sortedKeys = %s, want %s: direct entries first, then by object number, ties by key", got, want)
	}
}

// formChain is a page drawing a chain of n forms, the last of which uses the
// font /Bottom: its resources are n levels below the page's.
func formChain(n int) []string {
	objs := append(append([]string{}, fontsTree...), "<< /Type /Page /Parent 2 0 R /Resources << /XObject << /A 4 0 R >> >> >>")
	for i := 0; i < n-1; i++ {
		objs = append(objs, streamObj(fmt.Sprintf("/Subtype /Form /Resources << /XObject << /A %d 0 R >> >>", 5+i), ""))
	}
	objs = append(objs, streamObj(fmt.Sprintf("/Subtype /Form /Resources << /Font << /F %d 0 R >> >>", 4+n), ""))
	return append(objs, "<< /Type /Font /Subtype /Type1 /BaseFont /Bottom >>")
}

func TestFontsDepthBound(t *testing.T) {
	if got := listedNames(t, formChain(maxFontDepth)...); fmt.Sprint(got) != "[Bottom]" {
		t.Errorf("a font %d forms down is not listed: %v", maxFontDepth, got)
	}
	p := writeFontsTemp(t, "past.pdf", rawPDF(formChain(maxFontDepth+1)...))
	if code, _, errOut := exec("fonts", p); code != 1 || !strings.Contains(errOut, "giving up") {
		t.Errorf("a font %d forms down, past the bound: exit %d, stderr %q, want a refusal", maxFontDepth+1, code, errOut)
	}
}

// Two Type 3 fonts written in place are two objects nothing can share: each
// one's resources are walked.
func TestFontsInlineType3FontsAreEachEntered(t *testing.T) {
	t3 := func(name, inner string) string {
		return "<< /Type /Font /Subtype /Type3 /Name /" + name + " /FontBBox [0 0 1 1] /FontMatrix [1 0 0 1 0 0] /CharProcs << >> /Resources << /Font << /X " + inner + " >> >> >>"
	}
	got := listedNames(t, append(append([]string{}, fontsTree...),
		"<< /Type /Page /Parent 2 0 R /Resources << /Font << /A "+t3("Ta", "4 0 R")+" /B "+t3("Tb", "5 0 R")+" >> >> >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /InA >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /InB >>")...)
	if want := "[InA InB Ta Tb]"; fmt.Sprint(got) != want {
		t.Errorf("listed %v, want %s", got, want)
	}
}

func TestFontsAnnotationAppearances(t *testing.T) {
	got := listedNames(t, append(append([]string{}, fontsTree...),
		"<< /Type /Page /Parent 2 0 R /Annots [<< /AP << /N 4 0 R >> >> << /AP << /N << /On 5 0 R /Off 5 0 R >> >> >> 6 0 R] >>",
		streamObj("/Subtype /Form /Resources << /Font << /F 7 0 R >> >>", ""),
		streamObj("/Subtype /Form /Resources << /Font << /F 8 0 R >> >>", ""),
		"<< /AP 3 >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /AnnN >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /AnnState >>")...)
	if want := "[AnnN AnnState]"; fmt.Sprint(got) != want {
		t.Errorf("listed %v, want %s", got, want)
	}
	if got := listedNames(t, append(append([]string{}, fontsTree...), "<< /Type /Page /Parent 2 0 R /Annots 7 >>")...); len(got) != 0 {
		t.Errorf("an /Annots that is not an array lists %v", got)
	}
}

func TestFontsUnresolvableFontIsNotARow(t *testing.T) {
	got := listedNames(t, append(append([]string{}, fontsTree...),
		"<< /Type /Page /Parent 2 0 R /Resources << /Font << /F 99 0 R /G /NotADict >> >> >>")...)
	if len(got) != 0 {
		t.Errorf("a font that resolves to no dictionary is listed: %v", got)
	}
}

func TestFontsWalkerStopsAtItsError(t *testing.T) {
	objs := append(append([]string{}, fontsTree...), "<< /Type /Page /Parent 2 0 R >>", "<< /Type /Font /Subtype /Type1 /BaseFont /X >>")

	w := walkerOf(t, objs...)
	w.resources(nil, 0)
	if w.steps != 0 {
		t.Errorf("a missing resource dictionary cost %d steps of the budget", w.steps)
	}

	w = walkerOf(t, objs...)
	w.err = errors.New("earlier")
	w.resources(reader.Dict{"Font": reader.Dict{"F": reader.Ref{Num: 4}}}, 0)
	w.font(reader.Ref{Num: 4}, 0)
	if w.steps != 0 || len(w.rows) != 0 {
		t.Errorf("after an error the walk went on: %d steps, %d rows", w.steps, len(w.rows))
	}

	w = walkerOf(t, append(objs, streamObj("/Subtype /Form /Resources << >>", ""))...)
	w.err = errors.New("earlier")
	w.annotations(reader.Dict{"Annots": reader.Array{reader.Dict{"AP": reader.Dict{"N": reader.Ref{Num: 5}}}}})
	if len(w.seen) != 0 {
		t.Errorf("after an error the annotations were still entered: %v", w.seen)
	}

	w = walkerOf(t, objs...)
	w.rows = make([]*fontEntry, maxFontRows)
	w.font(reader.Ref{Num: 4}, 0)
	if w.err == nil || len(w.rows) != maxFontRows {
		t.Errorf("the row bound is not enforced: err %v, %d rows", w.err, len(w.rows))
	}
}

// noPanic runs f and turns a panic into a failed assertion naming what.
func noPanic(t *testing.T, what string, f func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("%s panicked: %v", what, r)
		}
	}()
	f()
}

func FuzzFonts(f *testing.F) {
	f.Add(fontsFixture())
	f.Add([]byte("%PDF-1.4\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		doc, err := reader.Open(b)
		if err != nil {
			return
		}
		walkFonts(doc, 1, 0)
	})
}
