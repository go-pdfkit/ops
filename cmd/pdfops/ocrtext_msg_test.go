package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// Each refusal is told apart by what it says, not only by a non-zero exit: a
// guard removed would leave another one to refuse, for another reason.
func TestOCRTextRefusalsSayWhy(t *testing.T) {
	in := wordedFixture(t, "scan", "Hello")
	out := filepath.Join(t.TempDir(), "out.pdf")
	okWords := writeTemp(t, "ok.json", `[{"text":"x","box":[0,0,5,5]}]`)
	hocr := func(name, body string) string { return writeTemp(t, name, body) }
	const page = `<div class="ocr_page" title="bbox 0 0 10 10">`
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"bad flag", []string{"ocrtext", "-bogus", in, out}, "bogus"},
		{"one arg", []string{"ocrtext", "-words", okWords, in}, "expected"},
		{"neither", []string{"ocrtext", in, out}, "exactly one"},
		{"both", []string{"ocrtext", "-words", okWords, "-hocr", okWords, in, out}, "exactly one"},
		{"no input", []string{"ocrtext", "-words", okWords, "/no/such.pdf", out}, "such"},
		{"no words file", []string{"ocrtext", "-words", "/no/such.json", in, out}, "such"},
		{"no hocr file", []string{"ocrtext", "-hocr", "/no/such.hocr", in, out}, "such"},
		{"bare array garbage", []string{"ocrtext", "-words", hocr("a", `[{`), in, out}, "word list"},
		{"hocr page out of range", []string{"ocrtext", "-hocr", hocr("b", page+`</div>`), "-page", "9", in, out}, "goes on page 9"},
		{"hocr word refused", []string{"ocrtext", "-hocr", hocr("c", page+`<span class="ocrx_word" title="bbox 5 5 5 5">x</span></div>`), in, out}, "word 1"},
		{"hocr word without bbox", []string{"ocrtext", "-hocr", hocr("d", page+`<span class="ocrx_word" title="x_wconf 5">x</span></div>`), in, out}, "ocrx_word"},
		{"hocr page bbox junk", []string{"ocrtext", "-hocr", hocr("e", `<div class="ocr_page" title="bbox 0 0 x 10"></div>`), in, out}, "ocr_page"},
		{"hocr page bbox NaN", []string{"ocrtext", "-hocr", hocr("f", `<div class="ocr_page" title="bbox 0 0 NaN 10"></div>`), in, out}, "ocr_page"},
		{"hocr page bbox Inf", []string{"ocrtext", "-hocr", hocr("g", `<div class="ocr_page" title="bbox 0 0 Inf 10"></div>`), in, out}, "ocr_page"},
	}
	for _, c := range cases {
		code, _, msg := exec(c.args...)
		if code == 0 || !strings.Contains(strings.ToLower(msg), c.want) {
			t.Errorf("%s: code %d, message %q, want it to say %q", c.name, code, msg, c.want)
		}
	}
}

func TestHOCRBounds(t *testing.T) {
	oldP, oldW := maxHOCRPages, maxHOCRWords
	defer func() { maxHOCRPages, maxHOCRWords = oldP, oldW }()
	maxHOCRPages, maxHOCRWords = 2, 2
	pg := `<div class="ocr_page" title="bbox 0 0 10 10">`
	w := `<span class="ocrx_word" title="bbox 1 1 2 2">x</span>`
	if _, err := parseHOCR(pg + `</div>` + pg + `</div>`); err != nil {
		t.Errorf("two pages: %v", err)
	}
	if _, err := parseHOCR(pg + `</div>` + pg + `</div>` + pg + `</div>`); err == nil {
		t.Error("three pages accepted")
	}
	if _, err := parseHOCR(pg + w + w + `</div>`); err != nil {
		t.Errorf("two words: %v", err)
	}
	if _, err := parseHOCR(pg + w + w + w + `</div>`); err == nil {
		t.Error("three words accepted")
	}
}

func TestHOCRPageWithNoAreaHasNoWords(t *testing.T) {
	p := hocrPage{box: [4]float64{0, 0, 0, 10}, words: []hocrWord{{text: "x", box: [4]float64{0, 0, 1, 1}}}}
	if ws := p.inPoints([4]float64{0, 0, 100, 100}); ws != nil {
		t.Errorf("zero-width page gave %v", ws)
	}
	p.box = [4]float64{0, 0, 10, 0}
	if ws := p.inPoints([4]float64{0, 0, 100, 100}); ws != nil {
		t.Errorf("zero-height page gave %v", ws)
	}
}

func TestHOCRNestedSpansAndLinesWithoutABaseline(t *testing.T) {
	pages, err := parseHOCR(`<div class="ocr_page" title="bbox 0 0 10 10">` +
		`<span class="ocr_line" title="bbox 0 0 10 10"><span class="ocrx_word" title="bbox 1 1 5 5"><span>He</span>llo</span></span>` +
		`<span class="ocr_line" title="baseline x 0"><span class="ocrx_word" title="bbox 1 6 5 9">b</span></span></div>`)
	if err != nil {
		t.Fatal(err)
	}
	ws := pages[0].words
	if len(ws) != 2 || ws[0].text != "Hello" || ws[1].text != "b" || ws[0].slope != 0 || ws[1].slope != 0 {
		t.Errorf("words = %+v", ws)
	}
}
