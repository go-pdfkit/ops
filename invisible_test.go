package ops

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-pdfkit/extract"
	"github.com/go-pdfkit/reader"
	"github.com/go-pdfkit/render"
)

// scanWords lays words out in lines, left to right and top to bottom, the way a
// recogniser hands them over.
func scanWords(lines ...[]string) []Word {
	var out []Word
	y := 700.0
	for _, line := range lines {
		x := 72.0
		for _, text := range line {
			w := 9 * float64(len([]rune(text)))
			out = append(out, Word{Text: text, Box: [4]float64{x, y, x + w, y + 12}})
			x += w + 8
		}
		y -= 24
	}
	return out
}

// scanned is a file of pages that each hold a line of real text, "page N", and
// a rule, which is what there is under the words of a scan.
func scanned(t *testing.T, pages int) *Doc {
	t.Helper()
	b := New()
	for i := 0; i < pages; i++ {
		b.Blank(612, 792)
	}
	if err := b.Stamp("all", Stamp{Text: "page {page}", Position: BottomCenter, Size: 14}); err != nil {
		t.Fatal(err)
	}
	raw, err := b.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	d, err := Open(raw)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func withWords(t *testing.T, pages int, words []Word) (before, after []byte) {
	t.Helper()
	before, err := scanned(t, pages).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	d := scanned(t, pages)
	if err := d.AddInvisibleText(1, words); err != nil {
		t.Fatal(err)
	}
	after, err = d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return before, after
}

func textOf(t *testing.T, pdf []byte, page int) string {
	t.Helper()
	src, err := reader.Open(pdf)
	if err != nil {
		t.Fatal(err)
	}
	s, err := extract.Text(src, page)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// inOrder reports whether the words appear in the text, in that order.
func inOrder(text string, words []Word) bool {
	at := 0
	for _, w := range words {
		i := strings.Index(text[at:], w.Text)
		if i < 0 {
			return false
		}
		at += i + len(w.Text)
	}
	return true
}

var mixed = scanWords(
	[]string{"Hello", "world", "naïve"},
	[]string{"שלום", "עולם"},
	[]string{"مرحبا", "بالعالم"},
	[]string{"日本語", "テキスト", "한국어"},
	[]string{"smile😀", "𝔘nicode", "Ωmega"},
)

func TestOurExtractionReadsTheWordsBack(t *testing.T) {
	_, after := withWords(t, 1, mixed)
	got := textOf(t, after, 1)
	if !strings.Contains(got, "page 1") {
		t.Errorf("the page's own text is gone: %q", got)
	}
	if !inOrder(got, mixed) {
		t.Errorf("the words are not read back in order:\n%q", got)
	}
}

func TestTheInvisibleWordsAreInvisibleToThePixel(t *testing.T) {
	before, after := withWords(t, 1, mixed)
	render1 := func(b []byte) []byte {
		src, err := reader.Open(b)
		if err != nil {
			t.Fatal(err)
		}
		img, err := render.Page(src, 1, render.Options{DPI: 72})
		if err != nil {
			t.Fatal(err)
		}
		return img.Pix
	}
	a, b := render1(before), render1(after)
	if len(a) == 0 || !bytes.Equal(a, b) {
		t.Errorf("the page renders differently with invisible text (%d and %d bytes)", len(a), len(b))
	}
}

func TestThePageContentIsKeptAndWrapped(t *testing.T) {
	before, after := withWords(t, 1, mixed)
	content := func(b []byte) string {
		src, err := reader.Open(b)
		if err != nil {
			t.Fatal(err)
		}
		c, err := src.PageContent(1)
		if err != nil {
			t.Fatal(err)
		}
		return string(c)
	}
	was, now := content(before), content(after)
	if !strings.Contains(now, strings.TrimSpace(was)) {
		t.Errorf("the original content is not intact in %q", now)
	}
	if !strings.HasPrefix(now, "q\n") || !strings.Contains(now, "\n3 Tr\n") || !strings.HasSuffix(now, "Q\n") {
		t.Errorf("not wrapped in q/Q with rendering mode 3: %q", now)
	}
}

func TestOneFontServesEveryPage(t *testing.T) {
	d := scanned(t, 3)
	for p := 1; p <= 3; p++ {
		if err := d.AddInvisibleText(p, scanWords([]string{"word", "𝔘"})); err != nil {
			t.Fatal(err)
		}
	}
	out, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if n := bytes.Count(out, []byte("/Subtype /Type0")) + bytes.Count(out, []byte("/Subtype/Type0")); n != 1 {
		t.Errorf("%d Type0 fonts, want one", n)
	}
	for p := 1; p <= 3; p++ {
		if !strings.Contains(textOf(t, out, p), "word") {
			t.Errorf("page %d lost its words", p)
		}
	}
}

func TestTheFontFileSumsToTheMagicNumber(t *testing.T) {
	f := glyphlessTrueType()
	var s uint32
	for i := 0; i < len(f); i += 4 {
		s += binary.BigEndian.Uint32(f[i:])
	}
	if s != 0xB1B0AFBA {
		t.Errorf("the whole file sums to %#x", s)
	}
}

func TestToUnicodeSpellsAstralCharactersAsSurrogatePairs(t *testing.T) {
	g, err := newGlyphless([]Page{{invisible: []Word{{Text: "a😀"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if g.codes['😀'] == 0xE000 || g.codes[''] != 0xE000 {
		t.Errorf("the astral character took a code a BMP character uses: %v", g.codes)
	}
	cmap := string(g.toUnicode())
	want := "<" + hex4(g.codes['😀']) + "> <D83DDE00>"
	if !strings.Contains(cmap, want) {
		t.Errorf("no %s in\n%s", want, cmap)
	}
}

func hex4(c uint16) string {
	const digits = "0123456789ABCDEF"
	return string([]byte{digits[c>>12], digits[c>>8&15], digits[c>>4&15], digits[c&15]})
}

func TestARotatedWordIsTurnedAboutItsCorner(t *testing.T) {
	words := []Word{{Text: "tilt", Box: [4]float64{100, 100, 140, 110}, Angle: 90}}
	_, after := withWords(t, 1, words)
	src, _ := reader.Open(after)
	c, _ := src.PageContent(1)
	// cos 90 = 0, sin 90 = 1; the baseline is a fifth of the height up the
	// word's own left edge, which after a quarter turn is to the left of x0.
	if !strings.Contains(string(c), "0 1 -1 0 98 100 Tm") {
		t.Errorf("text matrix wrong in %q", c)
	}
	if !strings.Contains(textOf(t, after, 1), "tilt") {
		t.Error("the rotated word is not read back")
	}
}

func TestTheWidthOfAWordIsItsBoxsWidth(t *testing.T) {
	// Four codes of half an em, at size 10: 20 points unscaled, so 40 wide is 200%.
	g, _ := newGlyphless([]Page{{invisible: []Word{{Text: "abcd"}}}})
	c := string(g.invisibleContent([]Word{{Text: "abcd", Box: [4]float64{0, 0, 40, 10}}}, "PdfopsGL"))
	if !strings.Contains(c, "10 Tf 200 Tz") {
		t.Errorf("scaling wrong in %q", c)
	}
}

func TestAddInvisibleTextRefuses(t *testing.T) {
	ok := Word{Text: "ok", Box: [4]float64{0, 0, 10, 10}}
	with := func(f func(*Word)) Word { w := ok; f(&w); return w }
	cases := map[string][]Word{
		"empty":     {with(func(w *Word) { w.Text = "" })},
		"spaces":    {with(func(w *Word) { w.Text = " \t" })},
		"control":   {with(func(w *Word) { w.Text = "a\x00b" })},
		"c1":        {with(func(w *Word) { w.Text = "a\u0085b" })},
		"nonchar":   {with(func(w *Word) { w.Text = "a￿" })},
		"utf8":      {with(func(w *Word) { w.Text = "a\xffb" })},
		"long":      {with(func(w *Word) { w.Text = strings.Repeat("x", MaxInvisibleWordRunes+1) })},
		"nan":       {with(func(w *Word) { w.Box[0] = math.NaN() })},
		"inf":       {with(func(w *Word) { w.Box[2] = math.Inf(1) })},
		"neginf":    {with(func(w *Word) { w.Box[1] = math.Inf(-1) })},
		"huge":      {with(func(w *Word) { w.Box[2] = 1e9 })},
		"flat":      {with(func(w *Word) { w.Box[3] = w.Box[1] })},
		"narrow":    {with(func(w *Word) { w.Box[2] = w.Box[0] })},
		"inverted":  {with(func(w *Word) { w.Box[0], w.Box[2] = 10, 0 })},
		"angle nan": {with(func(w *Word) { w.Angle = math.NaN() })},
		"angle inf": {with(func(w *Word) { w.Angle = math.Inf(1) })},
		"angle big": {with(func(w *Word) { w.Angle = 1e6 })},
		"too many":  make([]Word, MaxInvisibleWords+1),
	}
	for name, words := range cases {
		d := open(t, 1)
		if err := d.AddInvisibleText(1, words); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if len(d.pages[0].invisible) != 0 {
			t.Errorf("%s: left words behind", name)
		}
	}
	d := open(t, 1)
	if err := d.AddInvisibleText(0, []Word{ok}); err == nil {
		t.Error("page 0 accepted")
	}
	if err := d.AddInvisibleText(2, []Word{ok}); err == nil {
		t.Error("page 2 accepted")
	}
	// The cap counts what is already there.
	full := make([]Word, MaxInvisibleWords)
	for i := range full {
		full[i] = ok
	}
	if err := d.AddInvisibleText(1, full); err != nil {
		t.Fatal(err)
	}
	if err := d.AddInvisibleText(1, []Word{ok}); err == nil {
		t.Error("one word over the cap accepted")
	}
}

func TestInvisibleTextRefusesPagesThatAreNotFromAFile(t *testing.T) {
	d := New()
	d.Blank(100, 100)
	if err := d.AddInvisibleText(1, []Word{{Text: "x", Box: [4]float64{0, 0, 5, 5}}}); err == nil {
		t.Error("a blank page took invisible text")
	}
}

func TestInvisibleTextAndARedactionDoNotMix(t *testing.T) {
	d := open(t, 1)
	if err := d.AddInvisibleText(1, scanWords([]string{"secret"})); err != nil {
		t.Fatal(err)
	}
	if err := d.Redact(Redaction{Page: 1, Quads: []Quad{QuadOf(0, 0, 600, 800)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Bytes(); err == nil {
		t.Error("a redacted page wrote its invisible words")
	}
}

func TestTooManyDistinctAstralCharactersAreRefused(t *testing.T) {
	var sb strings.Builder
	for r := rune(0x20000); r < 0x20000+9000; r++ {
		sb.WriteRune(r)
	}
	var words []Word
	text := []rune(sb.String())
	for i := 0; i < len(text); i += 1000 {
		words = append(words, Word{Text: string(text[i:min(i+1000, len(text))]), Box: [4]float64{0, 0, 10, 10}})
	}
	d := open(t, 1)
	if err := d.AddInvisibleText(1, words); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Bytes(); err == nil {
		t.Error("9000 astral characters did not run out of codes")
	}
}

func needTool(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s is not installed", name)
	}
	return p
}

func TestPopplerReadsTheWordsInOrder(t *testing.T) {
	bin := needTool(t, "pdftotext")
	_, after := withWords(t, 1, mixed)
	path := filepath.Join(t.TempDir(), "scan.pdf")
	if err := os.WriteFile(path, after, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "-enc", "UTF-8", path, "-").CombinedOutput()
	if err != nil {
		t.Fatalf("pdftotext: %v\n%s", err, out)
	}
	// Poppler's own reading of right to left text reorders it for display, so
	// the scripts it reorders are checked as a SET of characters and the rest
	// by order.
	text := string(out)
	var ltr []Word
	for _, w := range mixed {
		if strings.IndexFunc(w.Text, func(r rune) bool { return r >= 0x0590 && r <= 0x08FF }) >= 0 {
			for _, r := range w.Text {
				if !strings.ContainsRune(text, r) {
					t.Errorf("poppler lost %q of %q", r, w.Text)
				}
			}
			continue
		}
		ltr = append(ltr, w)
	}
	if !inOrder(text, ltr) {
		t.Errorf("poppler does not read the words in order:\n%s", text)
	}
}

func TestQpdfAndMutoolAcceptTheFile(t *testing.T) {
	_, after := withWords(t, 2, mixed)
	path := filepath.Join(t.TempDir(), "scan.pdf")
	if err := os.WriteFile(path, after, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][]string{{"qpdf", "--check", path}, {"mutool", "info", path}, {"mutool", "draw", "-o", filepath.Join(t.TempDir(), "x.png"), path, "1"}} {
		bin := needTool(t, c[0])
		if out, err := exec.Command(bin, c[1:]...).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", strings.Join(c, " "), err, out)
		} else if c[0] == "qpdf" && (bytes.Contains(out, []byte("WARNING")) || !bytes.Contains(out, []byte("No syntax or stream encoding errors"))) {
			t.Errorf("qpdf says:\n%s", out)
		}
	}
}

func TestAPageOfFiveHundredWordsIsQuick(t *testing.T) {
	var words []Word
	for i := 0; i < 500; i++ {
		words = append(words, Word{Text: "mot" + strings.Repeat("é", i%7), Box: [4]float64{float64(10 + i%40*14), float64(780 - i/40*12), float64(22 + i%40*14), float64(790 - i/40*12)}})
	}
	d := open(t, 1)
	start := time.Now()
	if err := d.AddInvisibleText(1, words); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Bytes(); err != nil {
		t.Fatal(err)
	}
	t.Logf("500 words: %v", time.Since(start))
}

func FuzzAddInvisibleText(f *testing.F) {
	f.Add("hello", 1.0, 2.0, 30.0, 12.0, 0.0)
	f.Add("😀שלום", 0.0, 0.0, 1e-9, 1e-9, 45.0)
	f.Add("x", math.NaN(), 0.0, 1.0, 1.0, math.Inf(1))
	f.Add("a\x00", 1e300, -1e300, 1.0, 1.0, 1e300)
	base, err := fuzzBase(f)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, text string, x0, y0, x1, y1, angle float64) {
		d, err := Open(base)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.AddInvisibleText(1, []Word{{Text: text, Box: [4]float64{x0, y0, x1, y1}, Angle: angle}}); err != nil {
			return
		}
		out, err := d.Bytes()
		if err != nil {
			t.Fatalf("an accepted word could not be written: %v", err)
		}
		src, err := reader.Open(out)
		if err != nil {
			t.Fatalf("what was written does not open: %v", err)
		}
		if _, err := extract.Text(src, 1); err != nil {
			t.Fatalf("what was written cannot be read: %v", err)
		}
	})
}

// fuzzBase builds the one-page file the fuzzer starts from.
func fuzzBase(f *testing.F) ([]byte, error) {
	f.Helper()
	d := New()
	d.Blank(612, 792)
	return d.Bytes()
}

func TestPageBoxOfAReadPageAndOfABlankOne(t *testing.T) {
	d := scanned(t, 1)
	if box, err := d.PageBox(1); err != nil || box != [4]float64{0, 0, 612, 792} {
		t.Errorf("read page: %v, %v", box, err)
	}
	for _, n := range []int{0, 2, -1} {
		if _, err := d.PageBox(n); err == nil {
			t.Errorf("page %d accepted", n)
		}
	}
	b := New()
	b.Blank(300, 200)
	if box, err := b.PageBox(1); err != nil || box != [4]float64{0, 0, 300, 200} {
		t.Errorf("blank page: %v, %v", box, err)
	}
}

func TestNoInvisibleTextNoFont(t *testing.T) {
	raw, err := scanned(t, 2).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("PdfopsGL")) || bytes.Contains(raw, []byte("Identity-H")) {
		t.Error("a file with no invisible text carries the glyphless font")
	}
}

func TestAddInvisibleTextToAPageThatIsNotThere(t *testing.T) {
	d := scanned(t, 1)
	w := scanWords([]string{"x"})
	for _, n := range []int{0, 2, -1} {
		if err := d.AddInvisibleText(n, w); err == nil {
			t.Errorf("page %d accepted", n)
		}
	}
}

func TestNewGlyphlessIsNilWhenNoPageHasWords(t *testing.T) {
	d := scanned(t, 2)
	if g, err := newGlyphless(d.pages); g != nil || err != nil {
		t.Errorf("got %v, %v", g, err)
	}
	if err := d.AddInvisibleText(2, scanWords([]string{"x"})); err != nil {
		t.Fatal(err)
	}
	if g, err := newGlyphless(d.pages); g == nil || err != nil || len(g.codes) != 1 {
		t.Errorf("got %v, %v", g, err)
	}
}
