package ops

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/go-pdfkit/reader"
)

// Bounds on what AddInvisibleText accepts. The words come from a recogniser,
// which is to say from the content of a scan somebody else made, so each of
// these is a limit on what a hostile or merely confused page can make this
// package allocate.
const (
	// MaxInvisibleWords is the most words one page may carry.
	MaxInvisibleWords = 100000
	// MaxInvisibleWordRunes is the most characters one word may have.
	MaxInvisibleWordRunes = 4096
	// maxInvisibleCoord bounds every coordinate. Far beyond any page, far
	// below where a float64 product loses the digits a content stream prints.
	maxInvisibleCoord = 1e7
	// maxInvisibleAngle bounds the baseline angle, in degrees.
	maxInvisibleAngle = 36000
	// glyphlessName is the font's name in a page's resources.
	glyphlessName = "PdfopsGL"
	// minInvisibleSide is the smallest width or height of a word's box, in user
	// units. A thousandth of a point is far below a pixel of any scan, and well
	// above where a content stream's numbers stop being plain decimals.
	minInvisibleSide = 1e-3
	// minInvisibleTz and maxInvisibleTz bound the horizontal scaling, in percent.
	minInvisibleTz = 0.01
	maxInvisibleTz = 1e6
)

// invisibleScale is the horizontal scaling, in percent, that makes n codes of
// half an em, at a font size of the box's height, as wide as the box.
func invisibleScale(box [4]float64, n int) float64 {
	return 100 * (box[2] - box[0]) / (0.5 * (box[3] - box[1]) * float64(n))
}

// A Word is one recognised word to be made searchable.
//
// Box is the word's rectangle in the page's own user space, y upwards:
// left, bottom, right, top. Text is in LOGICAL order, the order it is read in,
// whatever its script: a right-to-left word is given as it is typed, and the
// viewer's selection and search work on that order.
//
// Angle is the baseline's angle in degrees anticlockwise, 0 for text that runs
// left to right along the page. A rotated word's Box is the rectangle BEFORE
// the turn: it is turned about its bottom left corner, so its width is the
// length of the word along the baseline and its height the height of its line.
type Word struct {
	Text  string
	Box   [4]float64
	Angle float64
}

// AddInvisibleText makes a scanned page searchable: it draws the words over
// the page in text rendering mode 3, which paints nothing, so the page looks
// exactly as it did and a viewer can find, select and copy the text.
//
// The design is Tesseract's (src/api/pdfrenderer.cpp, "GlyphLessFont"): ONE
// Type0 font for the whole file, over a TrueType CIDFont of a single empty
// glyph, with every code mapped to that glyph, and a ToUnicode CMap that says
// what each code means. The words are placed by a text matrix and squeezed or
// stretched to their boxes by horizontal scaling, so no per-language font is
// ever needed.
//
// The page's own content is left exactly as it is, wrapped in a save and a
// restore. Apply this LAST: a page that is afterwards tiled onto another by
// nup, poster or divide is drawn from its own content and loses the words.
// Calls add to the page; page counts from one.
func (d *Doc) AddInvisibleText(page int, words []Word) error {
	if err := d.check(page); err != nil {
		return err
	}
	p := &d.pages[page-1]
	if p.src == nil || p.blank || p.tiles != nil || p.picture != nil {
		return fmt.Errorf("ops: invisible text goes on a page read from a file, and page %d is not one", page)
	}
	if len(words) > MaxInvisibleWords || len(p.invisible)+len(words) > MaxInvisibleWords {
		return fmt.Errorf("ops: more than %d words on one page", MaxInvisibleWords)
	}
	for i, w := range words {
		if err := checkWord(w); err != nil {
			return fmt.Errorf("ops: word %d: %w", i+1, err)
		}
	}
	// ⛔ A page's list is APPENDED to in place only when this document made it:
	// pages are copied between documents (Append) and a copy shares the backing
	// array, so another document's list is cloned first. Recopying on every call
	// made n calls on one page cost n squared.
	if p.invisibleOwner != d {
		p.invisible = slices.Clone(p.invisible)
		p.invisibleOwner = d
	}
	p.invisible = append(p.invisible, words...)
	return nil
}

// PageBox is the area of a page a viewer shows, in the page's own user space:
// left, bottom, right, top. It is what a recogniser's pixel coordinates are to
// be scaled onto. Page counts from one.
func (d *Doc) PageBox(page int) ([4]float64, error) {
	if err := d.check(page); err != nil {
		return [4]float64{}, err
	}
	p := d.pages[page-1]
	if p.src == nil {
		return [4]float64{0, 0, p.size[0], p.size[1]}, nil
	}
	return d.sourceBox(p), nil
}

func checkWord(w Word) error {
	if !utf8.ValidString(w.Text) {
		return fmt.Errorf("the text is not valid UTF-8")
	}
	if strings.TrimSpace(w.Text) == "" {
		return fmt.Errorf("the text is empty")
	}
	if utf8.RuneCountInString(w.Text) > MaxInvisibleWordRunes {
		return fmt.Errorf("more than %d characters", MaxInvisibleWordRunes)
	}
	for _, r := range w.Text {
		if unicode.IsControl(r) || r == 0xFFFE || r == 0xFFFF {
			return fmt.Errorf("the text holds the control or non-character U+%04X", r)
		}
	}
	for _, v := range w.Box {
		if math.IsNaN(v) || math.Abs(v) > maxInvisibleCoord {
			return fmt.Errorf("the box %v is not finite and within %g", w.Box, maxInvisibleCoord)
		}
	}
	if !(w.Box[2]-w.Box[0] >= minInvisibleSide) || !(w.Box[3]-w.Box[1] >= minInvisibleSide) {
		return fmt.Errorf("the box %v has no width or no height, or one under %g user units", w.Box, minInvisibleSide)
	}
	// The horizontal scaling that fits the word to its box. Outside this range
	// the number is either 0, which a viewer reads as "no text", or so far from
	// anything a page has that it is not a recognised word.
	n := utf8.RuneCountInString(w.Text)
	tz := invisibleScale(w.Box, n)
	if !(tz >= minInvisibleTz) || !(tz <= maxInvisibleTz) {
		return fmt.Errorf("the box %v fits %d characters at a horizontal scaling of %g%%, outside %g%% to %g%%",
			w.Box, n, tz, minInvisibleTz, maxInvisibleTz)
	}
	if math.IsNaN(w.Angle) || math.Abs(w.Angle) > maxInvisibleAngle {
		return fmt.Errorf("the angle %v is not finite and within %d degrees", w.Angle, maxInvisibleAngle)
	}
	return nil
}

// glyphless is the code table of one write. Every character the document's
// invisible words use has a two-byte code. A character of the Basic
// Multilingual Plane is its own code; one beyond it takes a code of the private
// use area that no BMP character of the document uses, so that a viewer's
// ToUnicode lookup answers it with the surrogate PAIR from a single code, which
// is the one thing a code of two bytes cannot be.
type glyphless struct {
	codes map[rune]uint16
	ref   reader.Ref // the Type0 font, written once, on the first page that needs it
}

// newGlyphless collects the characters of every page. It returns nil when no
// page has invisible text.
func newGlyphless(pages []Page) (*glyphless, error) {
	bmp := map[rune]bool{}
	var astral []rune
	seen := map[rune]bool{}
	for i, p := range pages {
		// ⛔ A REDACTED PAGE CANNOT CARRY RECOGNISED WORDS: they are placed from the
		// scan as it was, so the words under a redaction would sit in the file,
		// searchable, with the black box over nothing. The caller recognises the
		// page after it is redacted, or not at all.
		if len(p.invisible) > 0 && len(p.redactions) > 0 {
			return nil, fmt.Errorf("ops: page %d is redacted and also has invisible text, which would give back what the redaction took out", i+1)
		}
		for _, w := range p.invisible {
			for _, r := range w.Text {
				if seen[r] {
					continue
				}
				seen[r] = true
				if r < 0x10000 {
					bmp[r] = true
				} else {
					astral = append(astral, r)
				}
			}
		}
	}
	if len(seen) == 0 {
		return nil, nil
	}
	g := &glyphless{codes: make(map[rune]uint16, len(seen))}
	for r := range bmp {
		g.codes[r] = uint16(r)
	}
	slices.Sort(astral)
	next := 0xE000
	for _, r := range astral {
		for next < 0xFFFE && bmp[rune(next)] {
			next++
		}
		if next >= 0xFFFE {
			return nil, fmt.Errorf("ops: the invisible text uses too many distinct characters beyond the Basic Multilingual Plane")
		}
		g.codes[r] = uint16(next)
		next++
	}
	return g, nil
}

// font writes the font once and returns its reference.
func (g *glyphless) font(w *reader.Writer) reader.Ref {
	if g.ref != (reader.Ref{}) {
		return g.ref
	}
	file := w.Add(contentStream(glyphlessTrueType(), reader.Dict{"Length1": reader.Integer(len(glyphlessTrueType()))}))
	desc := w.Add(reader.Dict{
		"Type":        reader.Name("FontDescriptor"),
		"FontName":    reader.Name("GlyphLessFont"),
		"Flags":       reader.Integer(5), // fixed pitch, symbolic
		"FontBBox":    reader.Array{reader.Integer(0), reader.Integer(-200), reader.Integer(500), reader.Integer(800)},
		"ItalicAngle": reader.Integer(0),
		"Ascent":      reader.Integer(800),
		"Descent":     reader.Integer(-200),
		"CapHeight":   reader.Integer(800),
		"StemV":       reader.Integer(80),
		"FontFile2":   file,
	})
	// ⛔ EVERY CID MAPS TO GLYPH 1, NEVER 0. Tesseract's note, from the engineer
	// who designed the font: Acrobat refuses a font whose only reachable glyph is
	// .notdef ("cannot extract the font"), and is content when each entry of the
	// map is 1.
	toGID := bytes.Repeat([]byte{0, 1}, 65536)
	cidToGID := w.Add(contentStream(toGID, nil))
	cid := w.Add(reader.Dict{
		"Type":     reader.Name("Font"),
		"Subtype":  reader.Name("CIDFontType2"),
		"BaseFont": reader.Name("GlyphLessFont"),
		"CIDSystemInfo": reader.Dict{
			"Registry":   reader.String("Adobe"),
			"Ordering":   reader.String("Identity"),
			"Supplement": reader.Integer(0),
		},
		"FontDescriptor": desc,
		"DW":             reader.Integer(500),
		"CIDToGIDMap":    cidToGID,
	})
	toUni := w.Add(contentStream(g.toUnicode(), nil))
	g.ref = w.Add(reader.Dict{
		"Type":            reader.Name("Font"),
		"Subtype":         reader.Name("Type0"),
		"BaseFont":        reader.Name("GlyphLessFont"),
		"Encoding":        reader.Name("Identity-H"),
		"DescendantFonts": reader.Array{cid},
		"ToUnicode":       toUni,
	})
	return g.ref
}

// toUnicode is the ToUnicode CMap: one bfchar per code, a hundred to a block,
// which is the most the CMap syntax allows.
func (g *glyphless) toUnicode() []byte {
	type pair struct {
		code uint16
		r    rune
	}
	pairs := make([]pair, 0, len(g.codes))
	for r, c := range g.codes {
		pairs = append(pairs, pair{c, r})
	}
	slices.SortFunc(pairs, func(a, b pair) int { return int(a.code) - int(b.code) })
	var b bytes.Buffer
	b.WriteString("/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n" +
		"/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def\n" +
		"/CMapName /Adobe-Identity-UCS def\n/CMapType 2 def\n" +
		"1 begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n")
	for len(pairs) > 0 {
		n := min(len(pairs), 100)
		fmt.Fprintf(&b, "%d beginbfchar\n", n)
		for _, p := range pairs[:n] {
			fmt.Fprintf(&b, "<%04X> <", p.code)
			if p.r < 0x10000 {
				fmt.Fprintf(&b, "%04X", p.r)
			} else {
				v := p.r - 0x10000
				fmt.Fprintf(&b, "%04X%04X", 0xD800+(v>>10), 0xDC00+(v&0x3FF))
			}
			b.WriteString(">\n")
		}
		b.WriteString("endbfchar\n")
		pairs = pairs[n:]
	}
	b.WriteString("endcmap\nCMapName currentdict /CMap defineresource pop\nend\nend\n")
	return b.Bytes()
}

// invisibleContent draws the words of a page.
//
// A word is a text matrix that puts its baseline where its box says, a font
// size of the box's height, and a horizontal scaling that makes the width of
// its codes, each half an em, the width of the box. Rendering mode 3 paints
// nothing.
func (g *glyphless) invisibleContent(words []Word, font reader.Name) []byte {
	var b bytes.Buffer
	b.WriteString("q\nBT\n3 Tr\n")
	for _, w := range words {
		h := w.Box[3] - w.Box[1]
		n := utf8.RuneCountInString(w.Text)
		tz := invisibleScale(w.Box, n)
		rad := w.Angle * math.Pi / 180
		// A quarter turn is exactly 0 and 1, not 6e-17 and 1: those digits
		// would be written out in full, in every word of a rotated page.
		cos, sin := snap(math.Cos(rad)), snap(math.Sin(rad))
		// The font's descent is a fifth of the box, so the baseline is that far
		// up the word's own left edge.
		x := w.Box[0] - sin*0.2*h
		y := w.Box[1] + cos*0.2*h
		fmt.Fprintf(&b, "/%s %s Tf %s Tz %s %s %s %s %s %s Tm <",
			font, number(fixed(h)), number(fixed(tz)),
			number(cos), number(sin), number(-sin), number(cos), number(fixed(x)), number(fixed(y)))
		for _, r := range w.Text {
			fmt.Fprintf(&b, "%04X", g.codes[r])
		}
		b.WriteString("> Tj\n")
	}
	b.WriteString("ET\nQ\n")
	return b.Bytes()
}

// snap rounds away the noise of a trigonometric function: nothing is drawn
// at a precision of a millionth.
func snap(v float64) float64 { return math.Round(v*1e6)/1e6 + 0 } // + 0 turns -0 into 0

// fixed rounds to the five decimals PDF readers keep of a real: Acrobat reads
// no more, and a number such as 4.0000000000000006e-13 would otherwise be
// spelled out in thirty digits.
func fixed(v float64) float64 { return math.Round(v*1e5)/1e5 + 0 }

// glyphlessTrueType builds the font's file: a TrueType font of two glyphs, both
// empty, in a thousand units to the em, each half an em wide. Built rather than
// embedded as bytes so that every number in it can be read and changed.
func glyphlessTrueType() []byte {
	be := binary.BigEndian
	u16 := func(vs ...int) []byte {
		out := make([]byte, 0, 2*len(vs))
		for _, v := range vs {
			out = be.AppendUint16(out, uint16(v))
		}
		return out
	}
	u32 := func(vs ...uint32) []byte {
		out := make([]byte, 0, 4*len(vs))
		for _, v := range vs {
			out = be.AppendUint32(out, v)
		}
		return out
	}
	cat := func(parts ...[]byte) []byte { return slices.Concat(parts...) }

	head := cat(u32(0x00010000, 0x00010000, 0, 0x5F0F3CF5), u16(3, 1000),
		make([]byte, 16), // created, modified
		u16(0, -200, 500, 800, 0, 8, 2, 0, 0))
	hhea := cat(u32(0x00010000), u16(800, -200, 0, 500, 0, 0, 500, 1, 0, 0, 0, 0, 0, 0, 0, 2))
	maxp := cat(u32(0x00010000), u16(2, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0))
	hmtx := u16(500, 0, 500, 0)
	loca := u16(0, 0, 5) // short offsets: glyph 1 is ten bytes
	glyf := make([]byte, 10)
	post := u32(0x00030000, 0, 0, 0, 0, 0, 0, 0)

	type table struct {
		tag  string
		data []byte
	}
	tables := []table{{"glyf", glyf}, {"head", head}, {"hhea", hhea}, {"hmtx", hmtx},
		{"loca", loca}, {"maxp", maxp}, {"post", post}}
	sum := func(b []byte) uint32 {
		var s uint32
		for i := 0; i < len(b); i += 4 {
			var w [4]byte
			copy(w[:], b[i:])
			s += be.Uint32(w[:])
		}
		return s
	}
	out := cat(u32(0x00010000), u16(len(tables), 64, 2, len(tables)*16-64))
	offset := 12 + 16*len(tables)
	var body []byte
	headAt := 0
	for _, t := range tables {
		if t.tag == "head" {
			headAt = offset
		}
		out = cat(out, []byte(t.tag), u32(sum(t.data), uint32(offset), uint32(len(t.data))))
		padded := cat(t.data, make([]byte, (4-len(t.data)%4)%4))
		body = cat(body, padded)
		offset += len(padded)
	}
	out = cat(out, body)
	// The whole file adds up to this magic number once checkSumAdjustment is in.
	be.PutUint32(out[headAt+8:], 0xB1B0AFBA-sum(out))
	return out
}
