package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math"
	"regexp"
	"strconv"
	"strings"

	ops "github.com/go-pdfkit/ops"
)

// maxWordFile bounds what ocrtext reads: a recogniser's output for a book is a
// few megabytes, and a file larger than this is not one. Parsing holds a few
// times the input (see TestOCRTextParsersStayWithinAMultipleOfTheirInput), so the bound is
// what bounds the process.
const maxWordFile = 32 << 20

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

// Variables so that a test can lower them; nothing else changes them.
var (
	maxJSONPages = 100000
	maxJSONWords = 1_000_000 // over the whole file
)

// parseWordJSON reads the word list TOKEN BY TOKEN and counts as it goes, so
// that a file of millions of empty objects is refused when the count is passed
// rather than after a slice of them has been built. Words naming the same page
// are gathered under it, in the order they came, so that the library is called
// once per page.
func parseWordJSON(data []byte, page int) ([]pageWords, error) {
	p := &wordJSON{dec: json.NewDecoder(bytes.NewReader(data)), at: map[int]int{}}
	p.dec.DisallowUnknownFields()
	if err := p.parse(page); err != nil {
		return nil, fmt.Errorf("the word list: %w", err)
	}
	return p.out, nil
}

type wordJSON struct {
	dec   *json.Decoder
	out   []pageWords
	at    map[int]int // page number -> index in out
	total int
}

func (p *wordJSON) delim(want json.Delim) error {
	tok, err := p.dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != want {
		return fmt.Errorf("expected %q, found %v", want, tok)
	}
	return nil
}

func (p *wordJSON) add(page int, ws []ops.Word) {
	i, ok := p.at[page]
	if !ok {
		i = len(p.out)
		p.at[page] = i
		p.out = append(p.out, pageWords{page: page})
	}
	p.out[i].words = append(p.out[i].words, ws...)
}

func (p *wordJSON) parse(page int) error {
	tok, err := p.dec.Token()
	if err != nil {
		return err
	}
	d, ok := tok.(json.Delim)
	switch {
	case ok && d == '[':
		ws, err := p.words()
		if err != nil {
			return err
		}
		p.add(page, ws)
		return nil
	case ok && d == '{':
	default:
		return fmt.Errorf("expected an object or an array of words, found %v", tok)
	}
	for p.dec.More() {
		key, err := p.dec.Token()
		if err != nil {
			return err
		}
		if key != "pages" {
			return fmt.Errorf("json: unknown field %q", key)
		}
		if err := p.pages(); err != nil {
			return err
		}
	}
	return p.delim('}')
}

// pages reads the array of {"page": n, "words": [...]}.
func (p *wordJSON) pages() error {
	tok, err := p.dec.Token()
	if err != nil || tok == nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return fmt.Errorf("pages is not an array")
	}
	entries := 0
	for p.dec.More() {
		if entries++; entries > maxJSONPages {
			return fmt.Errorf("more than %d pages", maxJSONPages)
		}
		if err := p.entry(); err != nil {
			return err
		}
	}
	return p.delim(']')
}

// entry reads one {"page": n, "words": [...]}.
func (p *wordJSON) entry() error {
	if err := p.delim('{'); err != nil {
		return err
	}
	n := 0
	var ws []ops.Word
	for p.dec.More() {
		key, err := p.dec.Token()
		if err != nil {
			return err
		}
		switch key {
		case "page":
			if err := p.dec.Decode(&n); err != nil {
				return err
			}
		case "words":
			open, err := p.dec.Token()
			if err == nil && open == nil {
				continue // null: no words
			}
			// A token that could not be read is nil too, so it lands here with its error.
			if d, ok := open.(json.Delim); !ok || d != '[' {
				return errors.Join(err, fmt.Errorf("words is not an array"))
			}
			if ws, err = p.words(); err != nil {
				return err
			}
		default:
			return fmt.Errorf("json: unknown field %q", key)
		}
	}
	// An error here discards everything gathered, so the entry may be added first.
	p.add(n, ws)
	return p.delim('}')
}

// words reads the words of an array whose '[' has been read.
func (p *wordJSON) words() ([]ops.Word, error) {
	var out []ops.Word
	for p.dec.More() {
		var w jsonWord
		if err := p.dec.Decode(&w); err != nil {
			return nil, err
		}
		if p.total++; p.total > maxJSONWords {
			return nil, fmt.Errorf("more than %d words", maxJSONWords)
		}
		if len(out) >= ops.MaxInvisibleWords {
			return nil, fmt.Errorf("more than %d words on one page", ops.MaxInvisibleWords)
		}
		out = append(out, ops.Word{Text: w.Text, Box: w.Box, Angle: w.Angle})
	}
	// The closing bracket is read last; on an error the words are never used.
	return out, p.delim(']')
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
	// ⛔ ONE TAG AT A TIME: FindAllStringSubmatchIndex builds the index of every
	// tag of the file before the first is looked at, which for a file of nothing
	// but tags was fifty times its size. Each match here is garbage as soon as it
	// is read.
	for {
		m := hocrTag.FindStringSubmatchIndex(src[at:])
		if m == nil {
			break
		}
		for i := range m {
			m[i] += at
		}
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
					if word.text != "" {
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
			// ⛔ A page of no area cannot be scaled onto: its words would be
			// dropped and the command would exit 0 having written nothing.
			if !(box[2] > box[0]) || !(box[3] > box[1]) {
				return nil, fmt.Errorf("hOCR: an ocr_page has an empty bbox in %q", title)
			}
			pages = append(pages, hocrPage{box: box})
			slope = 0
		case has("ocr_line") || has("ocr_header") || has("ocr_caption") || has("ocr_textfloat"):
			slope = hocrSlope(title)
		case has("ocrx_word") && name == "span":
			if len(pages) == 0 {
				return nil, fmt.Errorf("hOCR: an ocrx_word comes before any ocr_page, so no page is known to place it on")
			}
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
