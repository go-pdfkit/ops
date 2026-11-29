package main

import (
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

// F5: a page of no area, and words with no page, are errors and write nothing.
func TestOCRTextRefusesAnEmptyPageAndAWordWithoutOne(t *testing.T) {
	in := wordedFixture(t, "scan", "Hello", "Bye")
	cases := map[string]struct{ hocr, want string }{
		"zero page": {`<div class="ocr_page" title="bbox 0 0 0 0"><span class="ocrx_word" title="bbox 1 1 9 9">a</span></div>`, "empty bbox"},
		"flat page": {`<div class="ocr_page" title="bbox 0 0 100 0"><span class="ocrx_word" title="bbox 1 1 9 9">a</span></div>`, "empty bbox"},
		"inverted":  {`<div class="ocr_page" title="bbox 100 100 0 0"></div>`, "empty bbox"},
		"no page":   {`<span class="ocrx_word" title="bbox 1 1 9 9">a</span>`, "before any ocr_page"},
		"word first": {`<span class="ocrx_word" title="bbox 1 1 9 9">a</span>` +
			`<div class="ocr_page" title="bbox 0 0 100 100"></div>`, "before any ocr_page"},
	}
	for name, c := range cases {
		out := filepath.Join(t.TempDir(), "out.pdf")
		hocr := writeTemp(t, "a.hocr", c.hocr)
		code, _, msg := exec("ocrtext", "-hocr", hocr, in, out)
		if code == 0 || !strings.Contains(msg, c.want) {
			t.Errorf("%s: code %d, message %q, want an error naming %q", name, code, msg, c.want)
		}
		if _, err := os.Stat(out); err == nil {
			t.Errorf("%s: wrote an output file", name)
		}
	}
}

func TestParseWordJSONGathersAPageAndCountsWhileDecoding(t *testing.T) {
	got, err := parseWordJSON([]byte(`{"pages":[
		{"page":1,"words":[{"text":"a","box":[0,0,1,1]}]},
		{"page":2,"words":null},
		{"page":1,"words":[{"text":"b","box":[0,0,1,1]},{"text":"c","box":[0,0,1,1]}]}]}`), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].page != 1 || len(got[0].words) != 3 || got[1].page != 2 || len(got[1].words) != 0 {
		t.Errorf("entries naming one page were not gathered: %+v", got)
	}
	bare, err := parseWordJSON([]byte(` [{"text":"a","box":[0,0,1,1],"angle":3}]`), 7)
	if err != nil || len(bare) != 1 || bare[0].page != 7 || bare[0].words[0].Angle != 3 {
		t.Errorf("bare array: %+v, %v", bare, err)
	}

	oldP, oldW := maxJSONPages, maxJSONWords
	defer func() { maxJSONPages, maxJSONWords = oldP, oldW }()
	maxJSONPages, maxJSONWords = 2, 3
	w := `{"text":"a","box":[0,0,1,1]}`
	for name, c := range map[string]struct{ in, want string }{
		"words":   {`[` + w + `,` + w + `,` + w + `,` + w + `]`, "more than 3 words"},
		"spread":  {`{"pages":[{"page":1,"words":[` + w + `,` + w + `]},{"page":2,"words":[` + w + `,` + w + `]}]}`, "more than 3 words"},
		"pages":   {`{"pages":[{},{},{}]}`, "more than 2 pages"},
		"unknown": {`{"pages":[{"page":1,"wrods":[]}]}`, `unknown field "wrods"`},
		"top":     {`{"page":[]}`, `unknown field "page"`},
		"scalar":  {`7`, "expected an object or an array"},
		"empty":   {``, "EOF"},
		"cut":     {`[` + w + `,`, "end of JSON input"},
		"pageArr": {`{"pages":{}}`, "pages is not an array"},
		"wordArr": {`{"pages":[{"words":{}}]}`, "words is not an array"},
		"nonnum":  {`{"pages":[{"page":"x"}]}`, "string"},
	} {
		if _, err := parseWordJSON([]byte(c.in), 1); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want one naming %q", name, err, c.want)
		}
	}
	// A page's own cap: the library's, enforced while decoding.
	maxJSONWords = 1 << 30
	var big strings.Builder
	big.WriteString("[")
	for i := 0; i <= 100000; i++ {
		big.WriteString(w + ",")
	}
	big.WriteString(w + "]")
	if _, err := parseWordJSON([]byte(big.String()), 1); err == nil || !strings.Contains(err.Error(), "on one page") {
		t.Errorf("100002 words on one page: %v", err)
	}
}

// allocated is the most heap f holds above what was held before it: the heap
// is sampled while f runs, with the collector made eager, so that garbage a
// parser has already let go of is not counted as memory it needed. (Total bytes
// allocated would count it: a parser that builds a fresh match per tag
// allocates twenty times its input and holds none of it.)
func allocated(f func()) uint64 {
	defer debug.SetGCPercent(debug.SetGCPercent(10))
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	var peak uint64
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		var m runtime.MemStats
		for {
			runtime.ReadMemStats(&m)
			peak = max(peak, m.HeapAlloc)
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	f()
	close(stop)
	<-done
	if peak < base.HeapAlloc {
		return 0
	}
	return peak - base.HeapAlloc
}

// F2: the parsers hold a bounded multiple of their input. The inputs are the
// reviewer's worst cases at a size of a few MiB, under a memory limit, never the
// 32 MiB cap itself.
func TestOCRTextParsersStayWithinAMultipleOfTheirInput(t *testing.T) {
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(1 << 30))
	const size = 4 << 20
	t.Run("hocr tags", func(t *testing.T) {
		src := strings.Repeat("<a>", size/3)
		if _, err := parseHOCR(src); err == nil {
			t.Fatal("a file of tags and no page was accepted")
		}
		n := allocated(func() { parseHOCR(src) })
		t.Logf("%d bytes in, %d allocated, %.1fx", len(src), n, float64(n)/float64(len(src)))
		if n > 2*uint64(len(src)) {
			t.Errorf("%.1fx the input", float64(n)/float64(len(src)))
		}
	})
	t.Run("hocr words", func(t *testing.T) {
		src := `<div class="ocr_page" title="bbox 0 0 100 100">` +
			strings.Repeat(`<span class="ocrx_word" title="bbox 1 1 9 9">a</span>`, size/54)
		n := allocated(func() {
			if _, err := parseHOCR(src); err != nil {
				t.Error(err)
			}
		})
		t.Logf("%d bytes in, %d allocated, %.1fx", len(src), n, float64(n)/float64(len(src)))
		if n > 8*uint64(len(src)) {
			t.Errorf("%.1fx the input", float64(n)/float64(len(src)))
		}
	})
	t.Run("json empty objects", func(t *testing.T) {
		src := []byte(`{"pages":[` + strings.Repeat("{},", size/3) + `{}]}`)
		n := allocated(func() {
			if _, err := parseWordJSON(src, 1); err == nil {
				t.Error("a million pages were accepted")
			}
		})
		t.Logf("%d bytes in, %d allocated, %.1fx", len(src), n, float64(n)/float64(len(src)))
		if n > 2*uint64(len(src)) {
			t.Errorf("%.1fx the input", float64(n)/float64(len(src)))
		}
	})
	t.Run("json words", func(t *testing.T) {
		src := []byte(`[` + strings.Repeat(`{"text":"a","box":[0,0,1,1]},`, size/29) + `{"text":"a","box":[0,0,1,1]}]`)
		n := allocated(func() {
			if _, err := parseWordJSON(src, 1); err == nil {
				t.Error("more than a page of words was accepted")
			}
		})
		t.Logf("%d bytes in, %d allocated, %.1fx", len(src), n, float64(n)/float64(len(src)))
		if n > 10*uint64(len(src)) {
			t.Errorf("%.1fx the input", float64(n)/float64(len(src)))
		}
	})
}

func TestOCRTextReadsAtMost32MiB(t *testing.T) {
	if maxWordFile != 32<<20 {
		t.Errorf("maxWordFile is %d", maxWordFile)
	}
}

// Every prefix of a valid word list is cut short: it is refused, and the reason
// is the end of the input, never something the decoder made of a missing token.
func TestAWordListCutAnywhereIsRefusedAsCut(t *testing.T) {
	full := `{"pages":[{"page":1,"words":[{"text":"a","box":[0,0,1,1]}]},{"page":2,"words":null}]}`
	for n := 0; n < len(full); n++ {
		_, err := parseWordJSON([]byte(full[:n]), 1)
		if err == nil || !(strings.Contains(err.Error(), "EOF") || strings.Contains(err.Error(), "end of JSON input")) {
			t.Errorf("cut at %d (%q): %v", n, full[:n], err)
		}
	}
	if _, err := parseWordJSON([]byte(full), 1); err != nil {
		t.Fatal(err)
	}
	bare := `[{"text":"a","box":[0,0,1,1]},{"text":"b","box":[0,0,1,1]}]`
	for n := 0; n < len(bare); n++ {
		_, err := parseWordJSON([]byte(bare[:n]), 1)
		if err == nil || !(strings.Contains(err.Error(), "EOF") || strings.Contains(err.Error(), "end of JSON input")) {
			t.Errorf("bare cut at %d (%q): %v", n, bare[:n], err)
		}
	}
}

// A page's own list over the cap reports the cap, not what the decoder finds
// when it reads on from the middle of the array.
func TestAPageEntryOverTheWordCapNamesTheCap(t *testing.T) {
	oldW := maxJSONWords
	defer func() { maxJSONWords = oldW }()
	maxJSONWords = 3
	w := `{"text":"a","box":[0,0,1,1]}`
	in := `{"pages":[{"page":1,"words":[` + w + `,` + w + `,` + w + `,` + w + `]}]}`
	if _, err := parseWordJSON([]byte(in), 1); err == nil || !strings.Contains(err.Error(), "more than 3 words") {
		t.Errorf("%v", err)
	}
}

func TestAWordListOfTheWrongShapeNamesWhatItFound(t *testing.T) {
	for in, want := range map[string]string{
		`{"pages":[1]}`:             `expected "{", found 1`,
		`{"pages":[[]]}`:            `expected "{", found [`,
		`{"pages":[{"words":[1]}]}`: "cannot unmarshal",
		`{"pages":[{"page":{}}]}`:   "cannot unmarshal",
		`{"pages":[{"words":7}]}`:   "words is not an array",
		`{"pages":[{"words":}]}`:    "missing value after object key",
	} {
		if _, err := parseWordJSON([]byte(in), 1); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want one naming %q", in, err, want)
		}
	}
	if got, err := parseWordJSON([]byte(`{"pages":null}`), 1); err != nil || len(got) != 0 {
		t.Errorf("null pages: %v, %v", got, err)
	}
}

func TestOCRTextRefusesAPageWithNoBbox(t *testing.T) {
	in := wordedFixture(t, "scan", "Hello")
	out := filepath.Join(t.TempDir(), "out.pdf")
	hocr := writeTemp(t, "a.hocr", `<div class="ocr_page" title="image x.png"></div>`)
	code, _, msg := exec("ocrtext", "-hocr", hocr, in, out)
	if code == 0 || !strings.Contains(msg, "no usable bbox") {
		t.Errorf("code %d, message %q", code, msg)
	}
}
