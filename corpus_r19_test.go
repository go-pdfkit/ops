//go:build corpus

package ops

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"strings"
	"testing"
	"time"

	imageops "github.com/go-images/images/ops"
	"github.com/go-pdfkit/extract"
	"github.com/go-pdfkit/reader"
	"github.com/go-pdfkit/render"
)

// A legitimate scanned document, noise-free: a text page rendered by our own
// renderer, stored the three ways scanners store it. Run with
//   gotest -tags corpus -run TestR19Corpus -v .
// It prints which verbs accept or refuse each document.

func corpusVectorPage(t *testing.T, sparse bool) *reader.Document {
	t.Helper()
	var content bytes.Buffer
	if sparse {
		// The page the OCR fixtures use: three lines on a white sheet.
		content.WriteString("BT /F1 28 Tf\n")
		for i, l := range scanLines {
			fmt.Fprintf(&content, "1 0 0 1 72 %d Tm (%s) Tj\n", 700-60*i, l)
		}
		content.WriteString("ET\n")
	} else {
		content.WriteString("BT /F1 11 Tf 14 TL 54 740 Td\n")
		for i := 0; i < 45; i++ {
			fmt.Fprintf(&content, "(Line %d: the quick brown fox jumps over the lazy dog and keeps running far away) Tj T*\n", i)
		}
		content.WriteString("ET\n")
	}
	wr := reader.NewWriter("1.7")
	pagesRef := wr.Reserve()
	font := wr.Add(reader.Dict{"Type": reader.Name("Font"), "Subtype": reader.Name("Type1"), "BaseFont": reader.Name("Helvetica")})
	stream := wr.Add(&reader.Stream{Dict: reader.Dict{}, Raw: content.Bytes()})
	page := wr.Add(reader.Dict{"Type": reader.Name("Page"), "Parent": pagesRef, "Contents": stream,
		"Resources": reader.Dict{"Font": reader.Dict{"F1": font}}})
	wr.Put(pagesRef, reader.Dict{"Type": reader.Name("Pages"), "Kids": reader.Array{page}, "Count": reader.Integer(1),
		"MediaBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(612), reader.Integer(792)}})
	root := wr.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef})
	vec, err := wr.Finish(reader.Dict{"Root": root})
	if err != nil {
		t.Fatal(err)
	}
	src, err := reader.Open(vec)
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func corpusFlate(b []byte) []byte {
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	w.Write(b)
	w.Close()
	return z.Bytes()
}

// corpusScan builds a document of n pages, each its own image stream.
func corpusScan(t *testing.T, src *reader.Document, dpi float64, kind string, n int) []byte {
	t.Helper()
	img, err := render.Page(src, 1, render.Options{DPI: dpi})
	if err != nil {
		t.Fatal(err)
	}
	rgba := imageops.AsRGBA(img)
	w, h := rgba.Rect.Dx(), rgba.Rect.Dy()
	dict := reader.Dict{"Type": reader.Name("XObject"), "Subtype": reader.Name("Image"),
		"Width": reader.Integer(w), "Height": reader.Integer(h)}
	var raw []byte
	switch kind {
	case "flate-gray8":
		g := make([]byte, w*h)
		for i := range g {
			g[i] = byte((299*int(rgba.Pix[4*i]) + 587*int(rgba.Pix[4*i+1]) + 114*int(rgba.Pix[4*i+2])) / 1000)
		}
		dict["ColorSpace"], dict["BitsPerComponent"], dict["Filter"] = reader.Name("DeviceGray"), reader.Integer(8), reader.Name("FlateDecode")
		raw = corpusFlate(g)
	case "flate-bilevel":
		stride := (w + 7) / 8
		g := make([]byte, stride*h)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				i := 4 * (y*w + x)
				if (299*int(rgba.Pix[i])+587*int(rgba.Pix[i+1])+114*int(rgba.Pix[i+2]))/1000 >= 128 {
					g[y*stride+x/8] |= 0x80 >> (x % 8)
				}
			}
		}
		dict["ColorSpace"], dict["BitsPerComponent"], dict["Filter"] = reader.Name("DeviceGray"), reader.Integer(1), reader.Name("FlateDecode")
		raw = corpusFlate(g)
	case "dct-rgb":
		var jb bytes.Buffer
		rgb := image.NewRGBA(rgba.Rect)
		copy(rgb.Pix, rgba.Pix)
		for i := 3; i < len(rgb.Pix); i += 4 {
			rgb.Pix[i] = 255
		}
		_ = color.RGBA{}
		if err := jpeg.Encode(&jb, rgb, &jpeg.Options{Quality: 75}); err != nil {
			t.Fatal(err)
		}
		dict["ColorSpace"], dict["BitsPerComponent"], dict["Filter"] = reader.Name("DeviceRGB"), reader.Integer(8), reader.Name("DCTDecode")
		raw = jb.Bytes()
	default:
		t.Fatal(kind)
	}
	wr := reader.NewWriter("1.7")
	pagesRef := wr.Reserve()
	var kids reader.Array
	for i := 0; i < n; i++ {
		d := reader.Dict{}
		for k, v := range dict {
			d[k] = v
		}
		pic := wr.Add(&reader.Stream{Dict: d, Raw: append([]byte(nil), raw...)})
		draw := wr.Add(&reader.Stream{Dict: reader.Dict{}, Raw: []byte("q 612 0 0 792 0 0 cm /Im0 Do Q\n")})
		kids = append(kids, wr.Add(reader.Dict{"Type": reader.Name("Page"), "Parent": pagesRef, "Contents": draw,
			"Resources": reader.Dict{"XObject": reader.Dict{"Im0": pic}}}))
	}
	wr.Put(pagesRef, reader.Dict{"Type": reader.Name("Pages"), "Kids": kids, "Count": reader.Integer(n),
		"MediaBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(612), reader.Integer(792)}})
	root := wr.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef})
	out, err := wr.Finish(reader.Dict{"Root": root})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var corpusSeen = map[string]bool{}

func corpusVerdict(err error) string {
	if err == nil {
		return "ok"
	}
	s := err.Error()
	if len(s) > 200 {
		s = s[:200]
	}
	if !corpusSeen[s] {
		corpusSeen[s] = true
		fmt.Printf("REFUSAL %s\n", s)
	}
	return "REFUSED"
}

func TestR19Corpus(t *testing.T) {
	dense := corpusVectorPage(t, false)
	sparse := corpusVectorPage(t, true)
	rec := testRecognizer(t)
	type cfg struct {
		dpi    float64
		kind   string
		pages  int
		sparse bool
	}
	var cfgs []cfg
	for _, sp := range []bool{true, false} {
		for _, kind := range []string{"flate-bilevel", "flate-gray8", "dct-rgb"} {
			for _, dpi := range []float64{300, 600} {
				for _, n := range []int{1, 10, 50} {
					if dpi == 600 && n == 50 {
						continue // measured at 10
					}
					if !sp && n == 50 && dpi == 300 && kind != "flate-bilevel" {
						continue // dense gray and colour at 50 pages were measured already
					}
					cfgs = append(cfgs, cfg{dpi, kind, n, sp})
				}
			}
		}
	}
	verbs := []string{"OCR", "DropBlank", "Deskew", "Compare", "NUp", "Redact", "Text", "Images", "Render"}
	fmt.Printf("CORPUS %-14s %4s %5s %9s %s\n", "kind", "dpi", "pages", "file", strings.Join(verbs, " "))
	for _, c := range cfgs {
		src, name := dense, "dense"
		if c.sparse {
			src, name = sparse, "sparse"
		}
		b := corpusScan(t, src, c.dpi, c.kind, c.pages)
		res := map[string]string{}
		open := func() *Doc {
			d, err := Open(b)
			if err != nil {
				t.Fatal(err)
			}
			return d
		}
		if c.pages <= 10 {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			r, err := open().OCR(ctx, rec, OCROptions{})
			cancel()
			if err == nil && (r == nil || len(r.Pages) == 0) {
				err = fmt.Errorf("no pages read")
			}
			res["OCR"] = corpusVerdict(err)
		} else {
			res["OCR"] = "-"
		}
		_, err := open().DropBlank(BlankOptions{})
		res["DropBlank"] = corpusVerdict(err)
		_, err = open().Deskew(DeskewOptions{})
		res["Deskew"] = corpusVerdict(err)
		_, err = Compare(b, b)
		res["Compare"] = corpusVerdict(err)
		d := open()
		err = d.NUp(2)
		if err == nil {
			_, err = d.Bytes()
		}
		res["NUp"] = corpusVerdict(err)
		d = open()
		err = d.Redact(Redaction{Page: 1, Quads: []Quad{QuadOf(15, 95, 85, 115)}})
		if err == nil {
			_, err = d.Bytes()
		}
		res["Redact"] = corpusVerdict(err)
		rd, _ := reader.Open(b)
		err = nil
		func() {
			defer rd.HoldOperation()()
			for p := 1; p <= rd.PageCount() && err == nil; p++ {
				_, err = extract.Text(rd, p)
			}
		}()
		res["Text"] = corpusVerdict(err)
		rd, _ = reader.Open(b)
		err = nil
		func() {
			defer rd.HoldOperation()()
			for p := 1; p <= rd.PageCount() && err == nil; p++ {
				_, err = extract.Images(rd, p)
			}
		}()
		res["Images"] = corpusVerdict(err)
		rd, _ = reader.Open(b)
		err = nil
		func() {
			defer rd.HoldOperation()()
			for p := 1; p <= rd.PageCount() && err == nil; p++ {
				_, err = render.Page(rd, p, render.Options{DPI: 72})
			}
		}()
		res["Render"] = corpusVerdict(err)
		row := make([]string, len(verbs))
		for i, v := range verbs {
			row[i] = res[v]
		}
		fmt.Printf("CORPUS %-6s %-14s %4.0f %5d %9d %s\n", name, c.kind, c.dpi, c.pages, len(b), strings.Join(row, " "))
	}
}
