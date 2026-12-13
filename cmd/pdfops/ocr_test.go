package main

import (
	"bytes"
	stdcontext "context"
	"errors"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	imageops "github.com/go-images/images/ops"
	"github.com/go-pdfkit/ops"
	"github.com/go-pdfkit/ops/ocrmodel"
	"github.com/go-pdfkit/reader"
	"github.com/go-pdfkit/render"
)

// scanFixture is a file whose one page is a picture of "Hello world".
func scanFixture(t *testing.T) string {
	t.Helper()
	d := ops.New()
	d.Blank(612, 792)
	if err := d.Stamp("all", ops.Stamp{Text: "Hello world", Position: ops.Center, Size: 36}); err != nil {
		t.Fatal(err)
	}
	b, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	src, err := reader.Open(b)
	if err != nil {
		t.Fatal(err)
	}
	img, err := render.Page(src, 1, render.Options{DPI: 300})
	if err != nil {
		t.Fatal(err)
	}
	var pngBytes bytes.Buffer
	// A real scan carries sensor noise, which is what keeps it from compressing
	// a thousand to one: a clean synthetic page that does is a bomb to the
	// reader's delivery ceiling (32 times the file plus 8 MiB), and is refused.
	rgba := imageops.AsRGBA(img)
	rng := rand.New(rand.NewSource(1))
	for i := 0; i+3 < len(rgba.Pix); i += 4 {
		if rgba.Pix[i] >= 0xf0 { // paper only: the ink is left as drawn
			v := 0xe0 | uint8(rng.Intn(32))
			rgba.Pix[i], rgba.Pix[i+1], rgba.Pix[i+2] = v, v, v
		}
	}
	if err := png.Encode(&pngBytes, rgba); err != nil {
		t.Fatal(err)
	}
	p := ops.New()
	if err := p.Picture(pngBytes.Bytes(), 300); err != nil {
		t.Fatal(err)
	}
	out, err := p.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return writeTemp(t, "scan.pdf", string(out))
}

// modelFile writes the pinned model to a file, from the cache or, once, from the
// network (a test is a caller that asks).
func modelFile(t *testing.T) string {
	t.Helper()
	data, err := ocrmodel.Cached(ocrmodel.Fast)
	if err != nil {
		ctx, cancel := stdcontext.WithTimeout(stdcontext.Background(), 2*time.Minute)
		defer cancel()
		if data, err = ocrmodel.Fetch(ctx, nil, ocrmodel.Fast); err != nil {
			t.Skipf("the pinned OCR model is neither cached nor fetchable: %v", err)
		}
		_ = ocrmodel.Store(ocrmodel.Fast, data)
	}
	return writeTemp(t, "eng.traineddata", string(data))
}

func TestOCRReadsAScanWithAModelFile(t *testing.T) {
	model := modelFile(t)
	in := scanFixture(t)
	out := filepath.Join(t.TempDir(), "out.pdf")
	code, stdout, msg := exec("ocr", "-model", model, in, out)
	if code != 0 {
		t.Fatalf("code %d: %s", code, msg)
	}
	if got := readText(t, out, 1); !strings.Contains(got, "Hello") || !strings.Contains(got, "world") {
		t.Errorf("the page reads %q", got)
	}
	if !strings.Contains(stdout, "page 1:") || !strings.Contains(stdout, "word(s)") {
		t.Errorf("output %q", stdout)
	}
}

func TestOCRSkipsAPageWithTextAndSaysSo(t *testing.T) {
	model := modelFile(t)
	in := wordedFixture(t, "scan", "Hello", "Bye")
	out := filepath.Join(t.TempDir(), "out.pdf")
	code, stdout, msg := exec("ocr", "-model", model, in, out)
	if code != 0 {
		t.Fatalf("code %d: %s", code, msg)
	}
	if !strings.Contains(stdout, "skipped, it already has text") {
		t.Errorf("output %q", stdout)
	}
}

func TestOCRWithoutAModelNeverReachesForTheNetwork(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", home)
	in := scanFixture(t)
	out := filepath.Join(t.TempDir(), "out.pdf")
	code, _, msg := exec("ocr", in, out)
	if code == 0 || !strings.Contains(msg, "-fetch-model") || !strings.Contains(msg, "-model") {
		t.Fatalf("code %d: %s", code, msg)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("an output was written")
	}
}

func TestOCRRefusals(t *testing.T) {
	in := scanFixture(t)
	out := filepath.Join(t.TempDir(), "out.pdf")
	junk := writeTemp(t, "junk.traineddata", "not a model")
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"language":        {[]string{"-lang", "fra", in, out}, "only eng"},
		"whitelist":       {[]string{"-whitelist", "0123456789", in, out}, "whitelist"},
		"quality":         {[]string{"-quality", "huge", in, out}, "fast or best"},
		"both":            {[]string{"-model", junk, "-fetch-model", in, out}, "together"},
		"missing model":   {[]string{"-model", filepath.Join(t.TempDir(), "none"), in, out}, "no such file"},
		"not a model":     {[]string{"-model", junk, in, out}, ""},
		"missing arg":     {[]string{"-model", junk, in}, ""},
		"unreadable page": {[]string{"-model", junk, "-pages", "x", in, out}, ""},
	} {
		code, _, msg := exec(append([]string{"ocr"}, tc.args...)...)
		if code == 0 || !strings.Contains(msg, tc.want) {
			t.Errorf("%s: code %d: %q, want %q", name, code, msg, tc.want)
		}
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a refusal wrote an output")
	}
}

func TestOCRRefusalsSayWhatWentWrong(t *testing.T) {
	model := modelFile(t)
	in := scanFixture(t)
	out := filepath.Join(t.TempDir(), "out.pdf")
	// The wrong number of arguments says what is expected.
	if code, _, msg := exec("ocr", "-model", model, in); code == 0 || !strings.Contains(msg, "expected <in.pdf> <out.pdf>") {
		t.Errorf("missing output: %d %q", code, msg)
	}
	// An input that is not there.
	if code, _, msg := exec("ocr", "-model", model, filepath.Join(t.TempDir(), "none.pdf"), out); code == 0 || !strings.Contains(msg, "no such file") {
		t.Errorf("missing input: %d %q", code, msg)
	}
	// A model file over the size limit is refused by its size.
	big := filepath.Join(t.TempDir(), "big.traineddata")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(ocrmodel.MaxBytes + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if code, _, msg := exec("ocr", "-model", big, in, out); code == 0 || !strings.Contains(msg, "larger than") {
		t.Errorf("oversize model: %d %q", code, msg)
	}
	// A model file that cannot be read says so.
	if os.Geteuid() != 0 {
		locked := writeTemp(t, "locked.traineddata", "x")
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		if code, _, msg := exec("ocr", "-model", locked, in, out); code == 0 || !strings.Contains(msg, "permission denied") {
			t.Errorf("unreadable model: %d %q", code, msg)
		}
	}
	// A cache that cannot be looked at is an error, not an empty cache.
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("HOME", "")
	if code, _, msg := exec("ocr", in, out); code == 0 || !strings.Contains(msg, "HOME") {
		t.Errorf("no cache directory: %d %q", code, msg)
	}
}

func TestOCRFetchModelFetchesOnceAndKeepsOnlyThePinnedBytes(t *testing.T) {
	good, err := os.ReadFile(modelFile(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	in := scanFixture(t)
	out := filepath.Join(t.TempDir(), "out.pdf")
	calls := 0
	defer func(old func(stdcontext.Context, ocrmodel.Quality) ([]byte, error)) { fetchModel = old }(fetchModel)

	// The network fails: the verb says so.
	fetchModel = func(stdcontext.Context, ocrmodel.Quality) ([]byte, error) {
		calls++
		return nil, errors.New("the network is down")
	}
	if code, _, msg := exec("ocr", "-fetch-model", in, out); code == 0 || !strings.Contains(msg, "the network is down") {
		t.Errorf("a failed fetch: %d %q", code, msg)
	}
	// The server sends other bytes: they are not kept.
	fetchModel = func(stdcontext.Context, ocrmodel.Quality) ([]byte, error) {
		calls++
		return []byte("not the model"), nil
	}
	if code, _, msg := exec("ocr", "-fetch-model", in, out); code == 0 || !strings.Contains(msg, "pinned model") {
		t.Errorf("wrong bytes: %d %q", code, msg)
	}
	if _, err := ocrmodel.Cached(ocrmodel.Fast); !errors.Is(err, ocrmodel.ErrAbsent) {
		t.Errorf("wrong bytes were kept: %v", err)
	}
	// The pinned bytes: fetched, kept, used.
	fetchModel = func(stdcontext.Context, ocrmodel.Quality) ([]byte, error) {
		calls++
		return good, nil
	}
	code, stdout, msg := exec("ocr", "-fetch-model", in, out)
	if code != 0 || !strings.Contains(stdout, "fetching ") {
		t.Fatalf("a good fetch: %d %q %q", code, stdout, msg)
	}
	if _, err := ocrmodel.Cached(ocrmodel.Fast); err != nil {
		t.Errorf("the model was not kept: %v", err)
	}
	// A second run finds it in the cache and does not fetch.
	before := calls
	if code, _, msg := exec("ocr", "-fetch-model", in, out); code != 0 || calls != before {
		t.Errorf("a cached model: %d %q, %d fetches", code, msg, calls-before)
	}
}

func TestOCRDefaultFetchGoesThroughTheVerifiedFetch(t *testing.T) {
	ctx, cancel := stdcontext.WithCancel(stdcontext.Background())
	cancel()
	if _, err := fetchModel(ctx, ocrmodel.Fast); err == nil {
		t.Error("a cancelled context fetched a model")
	}
}

func TestReportOCRSaysEachWarning(t *testing.T) {
	var out bytes.Buffer
	reportOCR(&context{out: &out}, &ops.OCRResult{
		Pages:    []ops.OCRPage{{Page: 1, Words: 3, DPI: 300}, {Page: 2}, {Page: 3, Skipped: "it has text"}},
		Warnings: []ops.OCRWarning{{Page: 2, Kind: ops.OCRPageError, Message: "boom"}},
	})
	for _, want := range []string{"page 1: 3 word(s) at 300 dpi", "page 2: no words found", "page 3: skipped, it has text", "warning: page 2: page-error: boom", "1 page(s) read, 3 word(s), 1 warning(s)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("%q lacks %q", out.String(), want)
		}
	}
}

func TestOCRBadPagesAndDPIAreRefusedBeforeAnyWork(t *testing.T) {
	model := modelFile(t)
	in := scanFixture(t)
	out := filepath.Join(t.TempDir(), "out.pdf")
	for name, args := range map[string][]string{
		"page range": {"-pages", "7"},
		"dpi":        {"-dpi", "5"},
	} {
		code, _, _ := exec(append(append([]string{"ocr", "-model", model}, args...), in, out)...)
		if code == 0 {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestOCRWorkflowNodeWithoutAModelSaysSo(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", home)
	wf := writeTemp(t, "wf.json", `{"version":1,"nodes":[`+
		`{"id":"in","type":"PDFInputNode","position":{"x":0,"y":0},"controls":{}},`+
		`{"id":"o","type":"OCRNode","position":{"x":0,"y":0},"controls":{"language":"eng"}},`+
		`{"id":"out","type":"DownloadNode","position":{"x":0,"y":0},"controls":{}}],`+
		`"connections":[{"id":"1","source":"in","sourceOutput":"pdf","target":"o","targetInput":"pdf"},`+
		`{"id":"2","source":"o","sourceOutput":"pdf","target":"out","targetInput":"pdf"}]}`)
	out := filepath.Join(t.TempDir(), "out.pdf")
	code, _, msg := exec("workflow", "run", "-o", out, wf, scanFixture(t))
	if code == 0 || !strings.Contains(msg, "-fetch-model") {
		t.Fatalf("code %d: %s", code, msg)
	}
}

func TestOCRWorkflowNodeReadsAScan(t *testing.T) {
	model := modelFile(t)
	wf := writeTemp(t, "wf.json", `{"version":1,"nodes":[`+
		`{"id":"in","type":"PDFInputNode","position":{"x":0,"y":0},"controls":{}},`+
		`{"id":"o","type":"OCRNode","position":{"x":0,"y":0},"controls":{"language":"eng","resolution":"3.0","binarize":"false","whitelist":""}},`+
		`{"id":"out","type":"DownloadNode","position":{"x":0,"y":0},"controls":{}}],`+
		`"connections":[{"id":"1","source":"in","sourceOutput":"pdf","target":"o","targetInput":"pdf"},`+
		`{"id":"2","source":"o","sourceOutput":"pdf","target":"out","targetInput":"pdf"}]}`)
	out := filepath.Join(t.TempDir(), "out.pdf")
	code, _, msg := exec("workflow", "run", "-model", model, "-o", out, wf, scanFixture(t))
	if code != 0 {
		t.Fatalf("code %d: %s", code, msg)
	}
	if got := readText(t, out, 1); !strings.Contains(got, "Hello") {
		t.Errorf("the page reads %q", got)
	}
}
