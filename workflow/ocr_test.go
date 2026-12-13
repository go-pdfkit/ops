package workflow

import (
	"bytes"
	"context"
	"image/png"
	"math/rand"
	"strings"
	"testing"
	"time"

	imageops "github.com/go-images/images/ops"
	"github.com/go-images/ocr/lstm"
	"github.com/go-pdfkit/extract"
	"github.com/go-pdfkit/ops"
	"github.com/go-pdfkit/ops/ocrmodel"
	"github.com/go-pdfkit/reader"
	"github.com/go-pdfkit/render"
)

func recognizer(t *testing.T) *lstm.Recognizer {
	t.Helper()
	data, err := ocrmodel.Cached(ocrmodel.Fast)
	if err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if data, err = ocrmodel.Fetch(ctx, nil, ocrmodel.Fast); err != nil {
			t.Skipf("the pinned OCR model is neither cached nor fetchable: %v", err)
		}
		if err := ocrmodel.Store(ocrmodel.Fast, data); err != nil {
			t.Logf("caching the model: %v", err)
		}
	}
	rec, err := ocrmodel.Load(data)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// scan is a file whose one page is a picture of the words "Hello world".
func scan(t *testing.T) []byte {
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
	// Paper noise, as a real scan has: a clean synthetic page compresses so far
	// that the reader's delivery ceiling (32 times the file plus 8 MiB) refuses
	// its picture.
	rgba := imageops.AsRGBA(img)
	rng := rand.New(rand.NewSource(1))
	for i := 0; i+3 < len(rgba.Pix); i += 4 {
		if rgba.Pix[i] >= 0xf0 {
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
	return out
}

func TestOCRNodeMakesAScanSearchable(t *testing.T) {
	rec := recognizer(t)
	w := line(N("mid", "OCRNode", "language", "eng", "resolution", "3.0", "binarize", "false", "whitelist", ""))
	res, err := run(t, w, in(File{"scan.pdf", scan(t)}), Options{Recognizer: rec})
	if err != nil {
		t.Fatal(err)
	}
	d, err := reader.Open(res.Files[0].Data)
	if err != nil {
		t.Fatal(err)
	}
	text, err := extract.Text(d, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "Hello") || !strings.Contains(text, "world") {
		t.Errorf("the page says %q", text)
	}
}

func TestOCRNodeRefuses(t *testing.T) {
	// A real recogniser: if a guard were removed the run would go on and succeed,
	// which fails the assertion below, instead of crashing on an empty one.
	rec := recognizer(t)
	for name, tc := range map[string]struct {
		node Node
		opt  Options
		want string
	}{
		"no model":        {N("mid", "OCRNode"), Options{}, "no OCR model"},
		"language":        {N("mid", "OCRNode", "language", "fra"), Options{Recognizer: rec}, "only eng"},
		"resolution":      {N("mid", "OCRNode", "resolution", "9"), Options{Recognizer: rec}, "outside"},
		"resolution type": {N("mid", "OCRNode", "resolution", []any{1}), Options{Recognizer: rec}, "resolution"},
		"binarize":        {N("mid", "OCRNode", "binarize", "maybe"), Options{Recognizer: rec}, "true or false"},
		"binarize type":   {N("mid", "OCRNode", "binarize", []any{1}), Options{Recognizer: rec}, "binarize"},
		"language type":   {N("mid", "OCRNode", "language", []any{1}), Options{Recognizer: rec}, "expected text"},
	} {
		_, err := run(t, line(tc.node), one(t, 1), tc.opt)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestOCRNodeReportsAPageWarningAsAnIssue(t *testing.T) {
	rec := recognizer(t)
	// A page too big for the pixel limit at the resolution asked is read at a lower
	// one, and the run says so.
	d := ops.New()
	d.Blank(1200, 1200)
	big, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	res, err := run(t, line(N("mid", "OCRNode", "resolution", "4")), in(File{"big.pdf", big}), Options{Recognizer: rec})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, i := range res.Issues {
		found = found || (i.Level == Warning && strings.Contains(i.Message, ops.OCRDPIReduced))
	}
	if !found {
		t.Errorf("%+v", res.Issues)
	}
}

func TestOCRNodeWhitelistIsReportedNotHonoured(t *testing.T) {
	issues := Check(line(N("mid", "OCRNode", "whitelist", "0123456789")))
	found := false
	for _, i := range issues {
		found = found || (i.Level == Warning && strings.Contains(i.Message, "whitelist"))
	}
	if !found {
		t.Errorf("%v", issues)
	}
}

func TestOCRNodeOnABlankPageGoesOn(t *testing.T) {
	rec := recognizer(t)
	// A page with no picture and no words is a page the recogniser reads and finds
	// nothing on: that is not a failure, so the run goes on.
	res, err := run(t, line(N("mid", "OCRNode")), one(t, 1), Options{Recognizer: rec})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 1 {
		t.Errorf("%d files", len(res.Files))
	}
}
