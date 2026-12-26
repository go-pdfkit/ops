// Copyright (c) 2026, the go-pdfkit/ops authors
// All rights reserved.
//
// SPDX-License-Identifier: BSD-3-Clause

package ops

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/go-pdfkit/extract"
	"github.com/go-pdfkit/reader"
)

// ⛔⛔ WHERE THE TEXT REALLY IS. An [extract.Run] says where a string starts, how
// far the pen moved and how tall the text is, and nothing about the DIRECTION.
// Read as an upright box, which is what a redaction did, a turned, skewed,
// mirrored or unevenly scaled line is looked for where it is not: the region
// over it touched nothing, Redact answered nil, and the words stayed in the
// file under the black box (ops#133).
//
// So the content is walked a second time here, for the one thing a run lacks:
// the linear part of the text matrix and the transform in force at each
// text-showing operator. With it a run is the parallelogram it is drawn in, and
// the box the refusals and the removal compare is that parallelogram's. Where
// the place cannot be bounded this way, the answer is a refusal.

// Bounds on a glyph whose width the font does not state, in em. The widest and
// the narrowest glyphs of the standard 14 faces are inside them.
const (
	widestGuessed    = 1.1
	narrowestGuessed = 0.19
)

// maxDrawings bounds the different transforms one string may be drawn under.
const maxDrawings = 64

// linear is the part of a transform that turns, stretches and skews.
type linear struct{ a, b, c, d float64 }

// then is m applied first and n after it.
func (m linear) then(n linear) linear {
	return linear{
		a: m.a*n.a + m.b*n.c, b: m.a*n.b + m.b*n.d,
		c: m.c*n.a + m.d*n.c, d: m.c*n.b + m.d*n.d,
	}
}

// scale is the factor extract multiplies a run's size by.
func (m linear) scale() float64 {
	return math.Sqrt(math.Sqrt((m.a*m.a + m.b*m.b) * (m.c*m.c + m.d*m.d)))
}

// upright says that a box along the page's axes, scaled by one number, is
// exactly what m draws.
func (m linear) upright() bool { return m.b == 0 && m.c == 0 && m.a > 0 && m.a == m.d }

// fontPlace is what a font says about where its glyphs land.
type fontPlace struct {
	// unknown is why nothing does, and empty when something does.
	unknown string
	// left, right, low and high are how far a glyph may be drawn outside the
	// box its advance and size make, in units of the size.
	left, right, low, high float64
	// wide is the widest a guessed glyph may be, in units of the size.
	wide float64
}

// shown is one string of one text-showing operator.
type shown struct {
	op     extract.Span
	part   int
	inForm bool
}

// drawnAt is how one drawing of a shown string was transformed.
type drawnAt struct {
	m    linear
	th   float64 // horizontal scaling, which signs the advances
	line int     // which stretch of pen movement it belongs to
	font fontPlace
}

// placeState is the graphics state the walk keeps.
type placeState struct {
	ctm  linear
	th   float64
	font *fontPlace
}

type placer struct {
	src    *reader.Document
	tm     linear
	line   int
	places map[shown][]drawnAt
}

func (w *placer) dict(from reader.Dict, key reader.Name) (reader.Dict, bool) {
	return resolveDict(w.src, from.Get(key))
}

func (w *placer) numbersOf(o reader.Object) []float64 {
	arr, _ := resolveArray(w.src, o)
	out := make([]float64, 0, len(arr))
	for _, v := range arr {
		r, err := w.src.Resolve(v)
		if f, ok := reader.ToFloat(r); ok && err == nil {
			out = append(out, f)
		}
	}
	return out
}

func (w *placer) name(o reader.Object) string {
	r, _ := w.src.Resolve(o)
	n, _ := reader.ToName(r)
	return string(n)
}

// font reads what a font of the resources says about place, and nil when the
// resources hold no such font.
func (w *placer) font(resources reader.Dict, name reader.Name) *fontPlace {
	fonts, _ := w.dict(resources, "Font")
	d, ok := w.dict(fonts, name)
	if !ok {
		return nil
	}
	f := &fontPlace{wide: widestGuessed}
	switch w.name(d.Get("Subtype")) {
	case "Type0":
		// A CMap named -H writes from left to right. One named -V writes down
		// the page, and one carried as a stream says which only inside its
		// program: neither has a place this can bound.
		if !strings.HasSuffix(w.name(d.Get("Encoding")), "-H") {
			f.unknown = "a composite font that may write vertically"
		}
		// Under another CMap than Identity a code may be one byte where it is
		// read as two, so one "glyph" may be two.
		f.wide = 2 * widestGuessed
	case "Type3":
		m, box := w.numbersOf(d.Get("FontMatrix")), w.numbersOf(d.Get("FontBBox"))
		if len(m) < 6 || len(box) < 4 || m[1] != 0 || m[2] != 0 || (box[0] == box[2] || box[1] == box[3]) {
			f.unknown = "a Type 3 font whose glyphs have no box this can place"
			return f
		}
		x0, x1 := box[0]*m[0]+m[4], box[2]*m[0]+m[4]
		y0, y1 := box[1]*m[3]+m[5], box[3]*m[3]+m[5]
		f.left, f.right = min(x0, x1, 0), max(x0, x1, 0)
		f.low, f.high = min(y0, y1, 0), max(y0, y1, 1)-1
	}
	return f
}

// show records one string of the operator being walked.
func (w *placer) show(g placeState, op extract.Span, part, depth int, s []byte) error {
	if len(s) == 0 {
		return nil
	}
	if g.font == nil {
		return fmt.Errorf("text is shown in a font that cannot be read")
	}
	k := shown{op: op, part: part, inForm: depth > 0}
	p := drawnAt{m: w.tm.then(g.ctm), th: g.th, line: w.line, font: *g.font}
	for _, have := range w.places[k] {
		if have.m == p.m && have.th == p.th && have.font == p.font {
			return nil
		}
	}
	// Every run of the string is compared with every drawing kept, so an
	// unbounded number of them is a quadratic amount of work. Drawings that
	// differ only in where they are do not count: they are one.
	if len(w.places[k]) >= maxDrawings {
		return fmt.Errorf("one string is drawn under too many different transforms")
	}
	w.places[k] = append(w.places[k], p)
	return nil
}

// walk follows a content stream the way extract does, keeping only what turns,
// stretches or moves text to another line. extract has walked the same stream
// within its budgets before this is called.
func (w *placer) walk(content []byte, resources reader.Dict, g placeState, depth int) error {
	// The same ceilings as extract's, so that both see the same operators.
	const deepestForm, deepestSave = 12, 256
	if depth > deepestForm {
		return nil
	}
	identity := linear{a: 1, d: 1}
	scan := w.src.ContentScanner(content)
	var stack []placeState
	ignored := 0
	for {
		op, more := scan.Next()
		if !more {
			return scan.Err()
		}
		var n []float64
		for _, o := range op.Operands {
			if f, ok := reader.ToFloat(o); ok {
				n = append(n, f)
			}
		}
		span := extract.Span{From: op.Start, To: op.End}
		switch op.Operator {
		case "q":
			if len(stack) >= deepestSave {
				ignored++
			} else {
				stack = append(stack, g)
			}
		case "Q":
			if ignored > 0 {
				ignored--
			} else if len(stack) > 0 {
				g, stack = stack[len(stack)-1], stack[:len(stack)-1]
			}
		case "cm":
			if len(n) >= 6 {
				// The pen does not move: inside a text object the line goes on.
				g.ctm = linear{n[0], n[1], n[2], n[3]}.then(g.ctm)
			}
		case "BT", "ET":
			w.tm = identity
			w.line++
		case "Tm":
			if len(n) >= 6 {
				w.tm = linear{n[0], n[1], n[2], n[3]}
				w.line++
			}
		case "Td", "TD", "T*":
			w.line++
		case "Tz":
			if len(n) >= 1 {
				g.th = n[0] / 100
			}
		case "Tf":
			if len(op.Operands) >= 2 {
				if name, ok := reader.ToName(op.Operands[0]); ok {
					g.font = w.font(resources, name)
				}
			}
		case "gs":
			if len(op.Operands) >= 1 {
				name, _ := reader.ToName(op.Operands[0])
				states, _ := w.dict(resources, "ExtGState")
				if d, ok := w.dict(states, name); ok {
					if _, sets := resolveArray(w.src, d.Get("Font")); sets {
						return fmt.Errorf("a graphics state sets the font, which is not followed")
					}
				}
			}
		case "Tj", "'", "\"":
			if op.Operator != "Tj" {
				w.line++
			}
			for _, o := range op.Operands {
				if s, ok := reader.ToString(o); ok {
					if err := w.show(g, span, 0, depth, s); err != nil {
						return err
					}
					break
				}
			}
		case "TJ":
			part := 0
			for _, o := range op.Operands {
				arr, _ := reader.ToArray(o)
				for _, item := range arr {
					if s, ok := reader.ToString(item); ok {
						if err := w.show(g, span, part, depth, s); err != nil {
							return err
						}
						part++
					}
				}
			}
		case "Do":
			if err := w.form(op.Operands, resources, g, depth); err != nil {
				return err
			}
		}
	}
}

// form walks the form XObject a Do names, if it names one.
func (w *placer) form(operands []reader.Object, resources reader.Dict, g placeState, depth int) error {
	if len(operands) == 0 {
		return nil
	}
	name, _ := reader.ToName(operands[0])
	xobjects, _ := w.dict(resources, "XObject")
	r, err := w.src.Resolve(xobjects.Get(name))
	if err != nil {
		return err
	}
	stream, ok := reader.ToStream(r)
	if !ok || w.name(stream.Dict.Get("Subtype")) != "Form" {
		return nil
	}
	// Charged to the document's delivery ceiling, like extract's own decoding.
	dec := w.src.DecodeStreamRecoveringLimit(stream, 0)
	if dec.Recovered {
		return dec.Cause
	}
	if dec.Image != "" {
		return nil
	}
	data := dec.Data
	if m := w.numbersOf(stream.Dict.Get("Matrix")); len(m) >= 6 {
		g.ctm = linear{m[0], m[1], m[2], m[3]}.then(g.ctm)
	}
	if own, ok := w.dict(stream.Dict, "Resources"); ok {
		resources = own
	}
	w.line++
	err = w.walk(data, resources, g, depth+1)
	w.line++
	return err
}

// extent is a rectangle along the page's axes.
type extent struct{ x0, y0, x1, y1 float64 }

var noExtent = extent{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}

// spanning grows b to hold the parallelogram m draws over [u0,u1]×[v0,v1] of
// text space, from the origin (x, y).
func (b extent) spanning(m linear, x, y, u0, u1, v0, v1 float64) extent {
	for _, u := range []float64{u0, u1} {
		for _, v := range []float64{v0, v1} {
			px, py := x+m.a*u+m.c*v, y+m.b*u+m.d*v
			b = extent{min(b.x0, px), min(b.y0, py), max(b.x1, px), max(b.y1, py)}
		}
	}
	return b
}

func (b extent) meets(quads []Quad, dx, dy float64) bool {
	return overlaps(b.x0+dx, b.y0+dy, b.x1+dx, b.y1+dy, quads)
}

func (b extent) finite() bool {
	for _, v := range []float64{b.x0, b.y0, b.x1, b.y1} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

// originPage reads the page pageOrigin measures. A variable, so that a test can
// have a page be reported unreadable with a box still in hand.
var originPage = (*reader.Document).Page

// pageOrigin is the corner extract measures from: that of the CropBox, or else
// of the MediaBox. A redaction's quads, its fill and the annotations are in the
// page's own coordinates, which do not.
func pageOrigin(src *reader.Document, page int) (x, y float64) {
	d, err := originPage(src, page)
	if err != nil {
		return 0, 0
	}
	w := placer{src: src}
	for _, key := range []reader.Name{"CropBox", "MediaBox"} {
		if b := w.numbersOf(d.Get(key)); len(b) >= 4 {
			return min(b[0], b[2]), min(b[1], b[3])
		}
	}
	return 0, 0
}

// placeRuns gives each run the box it is really drawn in, in the page's own
// coordinates, or says why the region cannot be compared with it.
func placeRuns(src *reader.Document, page int, runs []extract.Run, quads []Quad) ([]extract.Run, error) {
	refuse := func(why string) ([]extract.Run, error) {
		return nil, fmt.Errorf("ops: page %d cannot be redacted, because where its text is "+
			"cannot be told well enough: %s", page, why)
	}
	content, err := pageContent(src, page)
	if err != nil {
		return nil, fmt.Errorf("ops: page %d could not be read to redact it: %w", page, err)
	}
	// An error here would have been extract's first: it reads the same page.
	d, _ := src.Page(page)
	resources, _ := resolveDict(src, d.Get("Resources"))
	w := placer{src: src, tm: linear{a: 1, d: 1}, places: map[shown][]drawnAt{}}
	if err := w.walk(content, resources, placeState{ctm: linear{a: 1, d: 1}, th: 1}, 0); err != nil {
		return refuse(err.Error())
	}
	ox, oy := pageOrigin(src, page)
	out := make([]extract.Run, len(runs))
	line, before, after := -1, 0.0, 0.0 // how far the pen of this line may be off
	wasInForm := false
	for i, run := range runs {
		out[i] = run
		if run.Op.Empty() {
			continue // unremovableText refuses it
		}
		places := w.places[shown{run.Op, run.Part, run.InForm}]
		if len(places) == 0 {
			return refuse("a run was drawn by an operator that is not found again")
		}
		// Two forms may hold a string at the same place in their streams, and
		// share what is kept of it: inside and just after a form the line is
		// not known to be a new one, and the pen is left as far off as it was.
		if places[0].line != line && !run.InForm && !wasInForm {
			before, after = 0, 0
		}
		line, wasInForm = places[0].line, run.InForm
		real, reach := noExtent, noExtent
		more, less := 0.0, 0.0
		for _, p := range places {
			if p.font.unknown != "" {
				return refuse(p.font.unknown)
			}
			s := p.m.scale()
			if s == 0 {
				return refuse("its text matrix is degenerate")
			}
			size, em := run.Size/s, math.Abs(run.Size/s*p.th)
			// The pen's extremes: the net width alone is wrong for a string whose
			// advances are not all one way.
			lo, hi, pen := 0.0, 0.0, 0.0
			over, under := 0.0, 0.0
			for _, g := range run.Glyphs {
				if g.Advance*size*p.th < 0 {
					return refuse("its character spacing moves the pen backwards")
				}
				pen += g.Advance
				lo, hi = min(lo, pen), max(hi, pen)
				if g.Guessed {
					over += max(0, p.font.wide*em-math.Abs(g.Advance))
					under += max(0, math.Abs(g.Advance)-narrowestGuessed*em)
				}
			}
			if len(run.Glyphs) == 0 {
				lo, hi = min(0, run.Width/s), max(0, run.Width/s)
			}
			x, y := run.X, run.Y
			if p.m.upright() && lo == 0 && run.Width >= 0 && size >= 0 {
				// Exactly the box extract gave.
				real = extent{min(real.x0, x), min(real.y0, y), max(real.x1, x+run.Width), max(real.y1, y+run.Size)}
			} else {
				real = real.spanning(p.m, x, y, lo, hi, 0, size)
			}
			left, right := before, after+over
			if size*p.th < 0 {
				left, right = right, left
			}
			t := math.Abs(size)
			reach = reach.spanning(p.m, x, y,
				lo-left+p.font.left*em, hi+right+p.font.right*em,
				min(0, size)+p.font.low*t, max(0, size)+p.font.high*t)
			more, less = max(more, over), max(less, under)
		}
		before, after = before+less, after+more
		if !real.finite() || !reach.finite() {
			return refuse("its transform is out of range")
		}
		touched := real.meets(quads, ox, oy)
		if !touched && reach.meets(quads, ox, oy) {
			return refuse(fmt.Sprintf("the region is beside %q, whose font does not say how wide "+
				"or how tall it is, so it may reach into the region", summarise(run.Text)))
		}
		// The quads are in page coordinates. A caller that measured them from the
		// corner of the visible box instead must not be answered with nil.
		if !touched && real.meets(quads, 0, 0) {
			return refuse("the page's box does not start at the origin and the region meets " +
				"text only when measured from that box")
		}
		out[i].X, out[i].Y = real.x0+ox, real.y0+oy
		out[i].Width, out[i].Size = real.x1-real.x0, real.y1-real.y0
	}
	return out, nil
}

// glyphRuns is extract.Runs with each code's advance, which is what says how far
// a run really reaches.
func glyphRuns(src *reader.Document, page int) ([]extract.Run, error) {
	return extract.RunsWith(context.Background(), src, page, extract.Options{Glyphs: true})
}

// unplacedPictures refuses a picture near the region of a page whose box does
// not start at the origin: the pictures are measured from the corner of that
// box and the region from the page's own, and the samples destroyed would not
// be the ones under the region.
func unplacedPictures(src *reader.Document, page int, quads []Quad) error {
	ox, oy := pageOrigin(src, page)
	if ox == 0 && oy == 0 {
		return nil
	}
	images, err := extractImages(src, page)
	if err != nil {
		return fmt.Errorf("ops: page %d could not be read to redact it: %w", page, err)
	}
	for _, im := range images {
		b := extent{im.X, im.Y, im.X + im.DrawnWidth, im.Y + im.DrawnHeight}
		if b.meets(quads, 0, 0) || b.meets(quads, ox, oy) {
			return fmt.Errorf("ops: page %d has a picture near the region and a box that does not "+
				"start at the origin, and which samples the region covers is not worked out "+
				"for such a page", page)
		}
	}
	return nil
}
