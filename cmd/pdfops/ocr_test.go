package main

import (
	"bytes"
	stdcontext "context"
	"image/png"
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
	if err := png.Encode(&pngBytes, imageops.AsRGBA(img)); err != nil {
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
