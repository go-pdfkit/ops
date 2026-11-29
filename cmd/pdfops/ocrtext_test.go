package main

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-pdfkit/extract"
	"github.com/go-pdfkit/reader"
)

func writeTemp(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func readText(t *testing.T, path string, page int) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	d, err := reader.Open(b)
	if err != nil {
		t.Fatal(err)
	}
	s, err := extract.Text(d, page)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOCRTextFromJSON(t *testing.T) {
	in := wordedFixture(t, "scan", "Hello", "Bye")
	out := filepath.Join(t.TempDir(), "out.pdf")
	words := writeTemp(t, "w.json", `{"pages":[{"page":2,"words":[{"text":"searchable","box":[20,100,120,114]},{"text":"scan","box":[130,100,170,114],"angle":0}]}]}`)
	if code, _, msg := exec("ocrtext", "-words", words, in, out); code != 0 {
		t.Fatalf("code %d: %s", code, msg)
	}
	if got := readText(t, out, 2); !strings.Contains(got, "searchable scan") {
		t.Errorf("page 2 reads %q", got)
	}
	if got := readText(t, out, 1); strings.Contains(got, "searchable") {
		t.Errorf("page 1 reads %q", got)
	}
}

func TestOCRTextFromABareArrayOnAGivenPage(t *testing.T) {
	in := wordedFixture(t, "scan", "Hello", "Bye")
	out := filepath.Join(t.TempDir(), "out.pdf")
	words := writeTemp(t, "w.json", `[{"text":"alone","box":[20,100,70,114]}]`)
	if code, _, msg := exec("ocrtext", "-words", words, "-page", "2", in, out); code != 0 {
		t.Fatalf("code %d: %s", code, msg)
	}
	if got := readText(t, out, 2); !strings.Contains(got, "alone") {
		t.Errorf("page 2 reads %q", got)
	}
}

const sampleHOCR = `<?xml version="1.0"?><html><body>
<div class='ocr_page' id='page_1' title='image "x.png"; bbox 0 0 3000 4000; ppageno 0'>
 <span class='ocr_line' title="bbox 300 400 900 520; baseline 0 -10">
  <span class='ocrx_word' id='w1' title='bbox 300 400 800 520; x_wconf 95'><strong>Hel</strong>lo</span>
  <span class='ocrx_word' id='w2' title='bbox 850 400 900 520; x_wconf 90'>R&amp;D</span>
 </span>
</div></body></html>`

func TestOCRTextFromHOCRScalesPixelsToPoints(t *testing.T) {
	in := wordedFixture(t, "scan", "Hello")
	out := filepath.Join(t.TempDir(), "out.pdf")
	hocr := writeTemp(t, "p.hocr", sampleHOCR)
	if code, _, msg := exec("ocrtext", "-hocr", hocr, in, out); code != 0 {
		t.Fatalf("code %d: %s", code, msg)
	}
	if got := readText(t, out, 1); !strings.Contains(got, "Hello R&D") {
		t.Errorf("page reads %q", got)
	}
	b, _ := os.ReadFile(out)
	d, _ := reader.Open(b)
	runs, err := extract.Runs(d, 1)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range runs {
		if r.Invisible && strings.HasPrefix(r.Text, "Hello") {
			found = true
			// Pixels over ten are points; the page is 400 high, so the word's
			// box 400..520 down is 348..360 up, 12 points tall; the baseline
			// is a fifth of that above its bottom.
			if math.Abs(r.X-30) > 0.5 || math.Abs(r.Width-50) > 1 || math.Abs(r.Y-(348+0.2*12)) > 0.5 {
				t.Errorf("the word is at %+v", r)
			}
		}
	}
	if !found {
		t.Errorf("no invisible run among %+v", runs)
	}
}

func TestOCRTextRefusals(t *testing.T) {
	in := wordedFixture(t, "scan", "Hello")
	out := filepath.Join(t.TempDir(), "out.pdf")
	bad := map[string][]string{
		"neither":        {"ocrtext", in, out},
		"both":           {"ocrtext", "-words", "a", "-hocr", "b", in, out},
		"missing":        {"ocrtext", "-words", "/no/such.json", in, out},
		"json garbage":   {"ocrtext", "-words", writeTemp(t, "a", `{not json`), in, out},
		"json unknown":   {"ocrtext", "-words", writeTemp(t, "b", `[{"text":"x","bbox":[0,0,1,1]}]`), in, out},
		"json nan box":   {"ocrtext", "-words", writeTemp(t, "c", `[{"text":"x","box":[0,0,1e999,1]}]`), in, out},
		"json no page":   {"ocrtext", "-words", writeTemp(t, "d", `[{"text":"x","box":[0,0,1,1]}]`), "-page", "9", in, out},
		"json empty txt": {"ocrtext", "-words", writeTemp(t, "e", `[{"text":"","box":[0,0,1,1]}]`), in, out},
		"hocr no page":   {"ocrtext", "-hocr", writeTemp(t, "f", `<html></html>`), in, out},
		"hocr no bbox":   {"ocrtext", "-hocr", writeTemp(t, "g", `<div class="ocr_page" title="x"></div>`), in, out},
		"hocr word bbox": {"ocrtext", "-hocr", writeTemp(t, "h", `<div class="ocr_page" title="bbox 0 0 10 10"><span class="ocrx_word" title="bbox 1 2">x</span></div>`), in, out},
		"hocr 2 pages":   {"ocrtext", "-hocr", writeTemp(t, "i", `<div class="ocr_page" title="bbox 0 0 10 10"></div><div class="ocr_page" title="bbox 0 0 10 10"></div>`), in, out},
		"one arg":        {"ocrtext", "-words", writeTemp(t, "j", `[]`), in},
	}
	for name, args := range bad {
		if code, _, _ := exec(args...); code == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestOCRTextHOCRWithASlopedLine(t *testing.T) {
	pages, err := parseHOCR(`<div class="ocr_page" title="bbox 0 0 1000 1000"><span class="ocr_line" title="baseline 0.1 0"><span class="ocrx_word" title="bbox 100 100 300 140">x</span></span></div>`)
	if err != nil {
		t.Fatal(err)
	}
	ws := pages[0].inPoints([4]float64{0, 0, 1000, 1000})
	// The baseline falls to the right in the image, so the word turns clockwise.
	if len(ws) != 1 || ws[0].Angle >= 0 || math.Abs(ws[0].Angle+5.71) > 0.01 {
		t.Errorf("words = %+v", ws)
	}
}
