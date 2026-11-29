package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"math"
	"regexp"
	"strconv"
	"strings"

	ops "github.com/go-pdfkit/ops"
)

// maxWordFile bounds what ocrtext reads: a recogniser's output for a book is a
// few megabytes, and a file larger than this is not one.
const maxWordFile = 256 << 20

// runOCRText makes a scan searchable from a recogniser's word list.
//
// The words are JSON ({"pages":[{"page":1,"words":[{"text":"…","box":[l,b,r,t],
// "angle":0}]}]}, or a bare array of words for the page -page names) or hOCR,
// which is what Tesseract writes with `tesseract page.png out hocr`.
func runOCRText(c *context, args []string) error {
	fs := flags("ocrtext")
	words := fs.String("words", "", "a JSON word list: pages of words with a box in points, bottom left origin")
	hocr := fs.String("hocr", "", "an hOCR file, boxes in the recogniser's pixels, top left origin")
	page := fs.Int("page", 1, "the page a bare JSON array of words, or the first hOCR page, goes on")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "(-words <words.json> | -hocr <page.hocr>) [-page <n>] <in.pdf> <out.pdf>"); err != nil {
		return err
	}
	if (*words == "") == (*hocr == "") {
		return fmt.Errorf("ocrtext needs exactly one of -words and -hocr")
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if *words != "" {
		data, err := readBounded(*words, maxWordFile)
		if err != nil {
			return err
		}
		pages, err := parseWordJSON(data, *page)
		if err != nil {
			return err
		}
		for _, p := range pages {
			if err := d.AddInvisibleText(p.page, p.words); err != nil {
				return err
			}
		}
		return save(d, fs.Arg(1))
	}
	data, err := readBounded(*hocr, maxWordFile)
	if err != nil {
		return err
	}
	pages, err := parseHOCR(string(data))
	if err != nil {
		return err
	}
	for i, p := range pages {
		n := *page + i
		box, err := d.PageBox(n)
		if err != nil {
			return fmt.Errorf("hOCR page %d of the file goes on page %d: %w", i+1, n, err)
		}
		if err := d.AddInvisibleText(n, p.inPoints(box)); err != nil {
			return err
		}
	}
	return save(d, fs.Arg(1))
}

type jsonWord struct {
	Text  string     `json:"text"`
	Box   [4]float64 `json:"box"`
	Angle float64    `json:"angle"`
}

type pageWords struct {
	page  int
	words []ops.Word
}

func parseWordJSON(data []byte, page int) ([]pageWords, error) {
	data = bytes.TrimSpace(data)
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	convert := func(in []jsonWord) []ops.Word {
		out := make([]ops.Word, len(in))
		for i, w := range in {
			out[i] = ops.Word{Text: w.Text, Box: w.Box, Angle: w.Angle}
		}
		return out
	}
	if len(data) > 0 && data[0] == '[' {
		var ws []jsonWord
		if err := dec.Decode(&ws); err != nil {
			return nil, fmt.Errorf("the word list: %w", err)
		}
		return []pageWords{{page, convert(ws)}}, nil
	}
	var doc struct {
		Pages []struct {
			Page  int        `json:"page"`
			Words []jsonWord `json:"words"`
		} `json:"pages"`
	}
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("the word list: %w", err)
	}
	var out []pageWords
	for _, p := range doc.Pages {
		out = append(out, pageWords{p.Page, convert(p.Words)})
	}
	return out, nil
}

// An hOCR page: its own pixel box, and its words in those pixels.
type hocrPage struct {
	box   [4]float64
	words []hocrWord
}

type hocrWord struct {
	text  string
	box   [4]float64
	slope float64 // of the line's baseline, as hOCR writes it: rise over run, y downwards
}

var (
	hocrTag  = regexp.MustCompile(`(?s)<(/?)([a-zA-Z][a-zA-Z0-9]*)([^>]*)>`)
	hocrAttr = regexp.MustCompile(`(?s)\b(class|title)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
)

// Variables so that a test can lower them; nothing else changes them.
var (
	maxHOCRPages = 100000
	maxHOCRWords = 10_000_000
)

// parseHOCR reads the pages, lines and words of an hOCR document. It reads
// the three things an invisible text layer needs — the page's pixel box, a
// word's box and its line's baseline — and nothing else.
func parseHOCR(src string) ([]hocrPage, error) {
	var pages []hocrPage
	var slope float64
	var word *hocrWord
	var buf strings.Builder
	depth, total := 0, 0
	at := 0
	for _, m := range hocrTag.FindAllStringSubmatchIndex(src, -1) {
		if word != nil {
			buf.WriteString(src[at:m[0]])
		}
		at = m[1]
		closing := src[m[2]:m[3]] == "/"
		name := strings.ToLower(src[m[4]:m[5]])
		if closing {
			if word != nil && name == "span" {
				depth--
				if depth == 0 {
					word.text = strings.TrimSpace(html.UnescapeString(buf.String()))
					if word.text != "" && len(pages) > 0 {
						last := &pages[len(pages)-1]
						last.words = append(last.words, *word)
					}
					word = nil
				}
			}
			continue
		}
		var class, title string
		for _, a := range hocrAttr.FindAllStringSubmatch(src[m[6]:m[7]], -1) {
			v := a[2]
			if v == "" {
				v = a[3]
			}
			if a[1] == "class" {
				class = v
			} else {
				title = v
			}
		}
		if word != nil {
			if name == "span" {
				depth++
			}
			continue
		}
		classes := strings.Fields(class)
		has := func(c string) bool {
			for _, k := range classes {
				if k == c {
					return true
				}
			}
			return false
		}
		switch {
		case has("ocr_page"):
			if len(pages) >= maxHOCRPages {
				return nil, fmt.Errorf("hOCR: more than %d pages", maxHOCRPages)
			}
			box, ok := hocrBox(title)
			if !ok {
				return nil, fmt.Errorf("hOCR: an ocr_page has no usable bbox in %q", title)
			}
			pages = append(pages, hocrPage{box: box})
			slope = 0
		case has("ocr_line") || has("ocr_header") || has("ocr_caption") || has("ocr_textfloat"):
			slope = hocrSlope(title)
		case has("ocrx_word") && name == "span":
			box, ok := hocrBox(title)
			if !ok {
				return nil, fmt.Errorf("hOCR: an ocrx_word has no usable bbox in %q", title)
			}
			if total++; total > maxHOCRWords {
				return nil, fmt.Errorf("hOCR: more than %d words", maxHOCRWords)
			}
			word = &hocrWord{box: box, slope: slope}
			buf.Reset()
			depth = 1
		}
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("hOCR: no ocr_page in the file")
	}
	return pages, nil
}

// hocrBox reads `bbox x0 y0 x1 y1` from a title, which holds other
// properties after semicolons.
func hocrBox(title string) ([4]float64, bool) {
	for _, prop := range strings.Split(title, ";") {
		f := strings.Fields(prop)
		if len(f) != 5 || f[0] != "bbox" {
			continue
		}
		var b [4]float64
		for i := range b {
			v, err := strconv.ParseFloat(f[i+1], 64)
			if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
				return b, false
			}
			b[i] = v
		}
		return b, true
	}
	return [4]float64{}, false
}

// hocrSlope reads `baseline slope offset`, the slope being what matters here.
func hocrSlope(title string) float64 {
	for _, prop := range strings.Split(title, ";") {
		f := strings.Fields(prop)
		if len(f) == 3 && f[0] == "baseline" {
			if v, err := strconv.ParseFloat(f[1], 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
				return v
			}
		}
	}
	return 0
}

// inPoints puts an hOCR page's words on a page of the given box: scaled from
// the recogniser's pixels, with the y axis turned to point upwards.
//
// A word on a sloped line is given as the rectangle of its own baseline frame,
// which the box of an hOCR word is not — it is the axis-aligned box around the
// tilted word. The width along the baseline is taken as the box's width over
// cos(angle) and the height as its height times cos(angle), which is exact for
// a line's skew of a few degrees, the case a scan has.
func (p hocrPage) inPoints(to [4]float64) []ops.Word {
	pw, ph := p.box[2]-p.box[0], p.box[3]-p.box[1]
	if !(pw > 0) || !(ph > 0) {
		return nil
	}
	sx, sy := (to[2]-to[0])/pw, (to[3]-to[1])/ph
	out := make([]ops.Word, 0, len(p.words))
	for _, w := range p.words {
		l := to[0] + (w.box[0]-p.box[0])*sx
		r := to[0] + (w.box[2]-p.box[0])*sx
		b := to[3] - (w.box[3]-p.box[1])*sy
		t := to[3] - (w.box[1]-p.box[1])*sy
		theta := -math.Atan(w.slope) // image y points down, PDF y points up
		word := ops.Word{Text: w.text, Box: [4]float64{l, b, r, t}}
		if theta != 0 {
			cos, sin := math.Cos(theta), math.Sin(theta)
			w0, h0 := (r-l)/cos, (t-b)*cos
			// The corners of the turned rectangle, to find where its own origin
			// is relative to the box that surrounds it.
			minX := math.Min(0, math.Min(w0*cos, math.Min(-h0*sin, w0*cos-h0*sin)))
			minY := math.Min(0, math.Min(w0*sin, math.Min(h0*cos, w0*sin+h0*cos)))
			word.Box = [4]float64{l - minX, b - minY, l - minX + w0, b - minY + h0}
			word.Angle = theta * 180 / math.Pi
		}
		out = append(out, word)
	}
	return out
}
