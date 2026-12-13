// Copyright (c) 2026, the go-pdfkit/ops authors
// All rights reserved.
//
// SPDX-License-Identifier: BSD-3-Clause

package ops

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"

	imageops "github.com/go-images/images/ops"
	"github.com/go-images/ocr"
	"github.com/go-images/ocr/lstm"
	"github.com/go-pdfkit/extract"
	"github.com/go-pdfkit/reader"
	"github.com/go-pdfkit/render"
)

// OCR: a scanned PDF in, a searchable PDF out.
//
// # What this is parity with
//
// BentoPDF's ocr-pdf, read at src/js/utils/ocr.ts (github.com/alam00000/bentopdf,
// main, 2026-11-29). It draws each page at a resolution, optionally binarises it
// (a pixel brighter than 128 on 0.299 R + 0.587 G + 0.114 B becomes white, the
// rest black), recognises it with Tesseract in automatic page segmentation mode
// under a five minute limit per page, and draws the words over the ORIGINAL page
// in invisible text. A page that cannot be read does not stop the others: it
// comes back with a warning of one of four kinds — recognize-timeout,
// recognize-error, draw-error, page-error — and the document is written anyway.
// All of that is here, under the same four names.
//
// The differences, each deliberate:
//
//   - The resolution is in DPI (BentoPDF's is a scale of 1 to 4 on 72 DPI, so its
//     default of 3 is 216 DPI). The default is 300, which is what Tesseract's own
//     documentation recommends, and 216/72 = 3 is the same thing said in its units.
//   - The recogniser is go-images/ocr, pure Go, with a Tesseract LSTM model.
//   - There is no character whitelist: go-images/ocr has no such option, and a
//     post-filter on the words would not be Tesseract's whitelist, which steers
//     the decoder rather than deleting its output.
//   - A page that already has text is SKIPPED unless Force is set. BentoPDF
//     rebuilds every page whether it has text or not and so doubles the text of a
//     page that was already searchable.
//   - The invisible text is ops's own (see [Doc.AddInvisibleText]): one glyphless
//     font for the file, not a Noto font per language.

// OCRWarning kinds, BentoPDF's four.
const (
	OCRRecognizeTimeout = "recognize-timeout"
	OCRRecognizeError   = "recognize-error"
	OCRDrawError        = "draw-error"
	OCRPageError        = "page-error"
	// OCRDPIReduced is ours: the page would have been over MaxPixels at the DPI
	// asked, so it was drawn at the largest DPI that fits instead.
	OCRDPIReduced = "dpi-reduced"
)

// OCROptions says how to read the pages. The zero value is every page without
// text, at 300 DPI, five minutes each, automatic segmentation.
type OCROptions struct {
	// DPI is how finely each page is drawn before it is read. Zero means 300.
	DPI float64
	// Binarize turns each drawn page to black and white before it is read,
	// which helps a faint scan and hurts a photograph.
	Binarize bool
	// Pages is a page range ("1-3,7", "all"); empty means all.
	Pages string
	// Force reads pages that already have text. Without it they are skipped.
	Force bool
	// Timeout bounds one page, drawing and recognition together; the context's
	// deadline bounds both as well. Zero means five minutes (BentoPDF's own);
	// negative means no limit. Reading the page's existing text, to decide
	// whether to skip it, is inside the same limit (extract.TextContext).
	//
	// A cancelled context ends the run at once, even in the middle of drawing a
	// page; the drawing itself is abandoned and ends by the renderer's own time
	// limit. "No limit" is given to the renderer as a 30-minute ceiling (it
	// would otherwise apply its own 30 s default), so a negative Timeout with
	// no deadline still ends a runaway drawing after 30 minutes.
	Timeout time.Duration
	// PSM is the page segmentation mode: ocr.PSMAuto (the default), PSMBlock or
	// PSMLine.
	PSM int
	// MaxPixels bounds one drawn page, in pixels. Zero means sixteen million,
	// which is what a browser tab can hold; a page that would be larger is drawn
	// at a lower DPI, with a warning, rather than refused. Above 2^28 is refused.
	MaxPixels int
}

// drawLimit is the time given to the renderer for one page: d when it is
// positive, else maxUnlimitedDraw. The renderer reads zero as its own 30 s
// default and negative as unbounded, so "no limit" is always spelled as the
// ceiling here, by this one function, at every place that draws.
func drawLimit(d time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return maxUnlimitedDraw
}

// maxTotalDraw is the time one call may spend drawing pages, all of them
// together. A limit per page is a limit times the page count, and the page
// count is the file's to choose; this is the one limit that does not scale
// with it. A variable so that a test can lower it.
var maxTotalDraw = 2 * time.Hour

// totalDraw bounds ctx by maxTotalDraw. A context that ends sooner keeps its own
// deadline: this only ever shortens.
func totalDraw(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, maxTotalDraw)
}

// The defaults.
const (
	defaultOCRDPI     = 300.0
	defaultOCRTimeout = 5 * time.Minute
	// maxUnlimitedDraw is what "no limit" means to the renderer: it is always
	// given a limit, since a drawing abandoned by its context runs until it.
	maxUnlimitedDraw    = 30 * time.Minute
	defaultOCRMaxPixels = 16_000_000
	// MaxOCRPixels is the ceiling of OCROptions.MaxPixels: 2^28 pixels is a
	// gigabyte of RGBA, and four bytes of each still fit an int on a 32-bit build.
	MaxOCRPixels = 1 << 28
	// minOCRDPI and maxOCRDPI bound the DPI asked for: under 36 nothing is
	// legible and over 1200 the page is a gigapixel.
	minOCRDPI = 36.0
	maxOCRDPI = 1200.0
	// ocrTurnThreshold is the tilt, in degrees, at which go-images/ocr turns a
	// page back (layout.Options.DeskewThreshold's default, which ocr.Options
	// does not expose).
	ocrTurnThreshold = 0.3
)

// An OCRWarning is one thing that went wrong on one page and did not stop the
// document.
type OCRWarning struct {
	Page    int
	Kind    string
	Message string
}

// An OCRPage is what happened to one page asked for.
type OCRPage struct {
	Page int
	// Words is how many words were drawn on the page.
	Words int
	// Dropped is how many recognised words could not be: a box that is not one.
	Dropped int
	// Skipped says why the page was left alone, empty if it was read.
	Skipped string
	// DPI is how finely the page was drawn.
	DPI float64
	// Skew is the tilt go-images/ocr measured, in degrees.
	Skew float64
	// Text is the page's text, a line to a line, read in the order it was found.
	Text string
}

// OCRResult is what [Doc.OCR] did.
type OCRResult struct {
	Pages    []OCRPage
	Warnings []OCRWarning
}

// OCR reads the pages the options name and draws the words over them, invisibly,
// so the page looks as it did and can be searched and copied. rec is the
// recogniser (see package ocrmodel for where its model comes from).
//
// One page failing is a warning, not an error. The error is for what stops the
// whole run: no recogniser, a bad option, a cancelled context, and a document in
// which not one page that was asked for could be read.
//
// ⛔ Apply it before tiling: see [Doc.AddInvisibleText].
func (d *Doc) OCR(ctx context.Context, rec *lstm.Recognizer, opt OCROptions) (*OCRResult, error) {
	if rec == nil {
		return nil, errors.New("ops: OCR needs a recogniser")
	}
	ctx, stop := totalDraw(ctx)
	defer stop()
	dpi := opt.DPI
	if dpi == 0 {
		dpi = defaultOCRDPI
	}
	if !(dpi >= minOCRDPI && dpi <= maxOCRDPI) {
		return nil, fmt.Errorf("ops: OCR at %g DPI: between %g and %g", opt.DPI, minOCRDPI, maxOCRDPI)
	}
	maxPixels := opt.MaxPixels
	if maxPixels < 0 {
		return nil, errors.New("ops: OCR with a negative pixel limit")
	}
	if maxPixels > MaxOCRPixels {
		return nil, fmt.Errorf("ops: OCR with a pixel limit of %d: at most %d", maxPixels, MaxOCRPixels)
	}
	if maxPixels == 0 {
		maxPixels = defaultOCRMaxPixels
	}
	timeout := opt.Timeout
	if timeout == 0 {
		timeout = defaultOCRTimeout
	}
	pdf, err := d.Bytes()
	if err != nil {
		return nil, err
	}
	src, err := ocrOpen(pdf)
	if err != nil {
		return nil, err
	}
	defer src.HoldOperation()() // the pages are one operation (see BlankPagesContext)
	n := d.PageCount()
	var asked []int
	if strings.TrimSpace(opt.Pages) == "" {
		opt.Pages = "all"
	}
	if asked, err = ParseRange(opt.Pages, n); err != nil {
		return nil, err
	}
	res := &OCRResult{}
	warn := func(page int, kind, format string, a ...any) {
		res.Warnings = append(res.Warnings, OCRWarning{page, kind, fmt.Sprintf(format, a...)})
	}
	seen := map[int]bool{}
	read, failed := 0, 0
	for _, pn := range asked {
		if seen[pn] {
			continue
		}
		seen[pn] = true
		if err := ctx.Err(); err != nil {
			return res, err
		}
		pg := OCRPage{Page: pn}
		// ⛔ The page's time covers reading its text too: a page whose content
		// is made to be slow to read is as hostile as one made slow to draw.
		pageStart := time.Now()
		skipCtx, skipCancel := ctx, context.CancelFunc(func() {})
		if timeout > 0 {
			skipCtx, skipCancel = context.WithTimeout(ctx, timeout)
		}
		reason, timedOut, refused := ocrSkip(skipCtx, src, d, pn, opt.Force)
		skipCancel()
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if refused != nil {
			return res, fmt.Errorf("ops: page %d: %w", pn, refused)
		}
		if timedOut {
			warn(pn, OCRRecognizeTimeout, "reading the page's existing text took longer than the %v it had", timeout.Round(time.Millisecond))
			failed++
			res.Pages = append(res.Pages, pg)
			continue
		}
		if reason != "" {
			pg.Skipped = reason
			res.Pages = append(res.Pages, pg)
			continue
		}
		left := timeout
		if timeout > 0 {
			// What reading the text did not use; at least a nanosecond, since
			// zero would mean no limit.
			left = max(timeout-time.Since(pageStart), time.Nanosecond)
		}
		words, text, skew, usedDPI, dropped, err := d.ocrPage(ctx, src, rec, pn, dpi, maxPixels, left, opt, warn)
		pg.DPI, pg.Skew, pg.Text, pg.Dropped = usedDPI, skew, text, dropped
		if err != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			if IsRefusal(err) {
				return res, fmt.Errorf("ops: page %d: %w", pn, err)
			}
			failed++
			res.Pages = append(res.Pages, pg)
			continue
		}
		if len(words) > 0 {
			if err := d.AddInvisibleText(pn, words); err != nil {
				warn(pn, OCRDrawError, "%v", err)
				failed++
				res.Pages = append(res.Pages, pg)
				continue
			}
		}
		read++
		pg.Words = len(words)
		res.Pages = append(res.Pages, pg)
	}
	// ⛔ One page failing is a report; every page failing is an error, for the
	// reason SkewAngles keeps: a caller who checks the exit status is told the
	// document was made searchable.
	if read == 0 && failed > 0 {
		return res, fmt.Errorf("ops: not one of the %d pages could be read; the first failure says: %s", failed, firstFailure(res.Warnings))
	}
	return res, nil
}

// firstFailure is the message of the first warning that is a failure: a
// dpi-reduced note is not why a page could not be read.
func firstFailure(ws []OCRWarning) string {
	for _, w := range ws {
		if w.Kind != OCRDPIReduced {
			return w.Message
		}
	}
	return "no reason was recorded"
}

// The steps of a run that read the document back, and the recogniser: seams, so a
// test can make each of them fail or answer what it likes, which a document this
// package wrote almost never does.
var (
	ocrOpen      = reader.Open
	ocrExtract   = extract.TextContext
	ocrRender    = render.Page
	ocrRecognize = ocr.Recognize
)

// ocrSkip says why a page is not to be read, or "" if it is. Reading the page's
// text is bounded by ctx, which the caller has already narrowed to the page's
// time; timedOut says the page's time ran out doing it, which is a page that
// timed out and not a page that has text.
func ocrSkip(ctx context.Context, src *reader.Document, d *Doc, pn int, force bool) (reason string, timedOut bool, refused error) {
	if force {
		return "", false, nil
	}
	text, err := ocrExtract(ctx, src, pn)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "", true, nil
	}
	if IsRefusal(err) {
		// A ceiling is not a page that has no text: it aborts the run.
		return "", false, err
	}
	if err != nil {
		// Unreadable text is not a page without text: reading it could double
		// what is there, so it is left alone and said so.
		return "its text could not be read: " + err.Error(), false, nil
	}
	for _, r := range text {
		if !unicode.IsSpace(r) {
			return "it already has text", false, nil
		}
	}
	return "", false, nil
}

// ocrPage draws, reads and maps one page. Its error is the page's, already
// recorded as a warning.
func (d *Doc) ocrPage(ctx context.Context, src *reader.Document, rec *lstm.Recognizer, pn int,
	dpi float64, maxPixels int, timeout time.Duration, opt OCROptions,
	warn func(page int, kind, format string, a ...any)) (words []Word, text string, skew, usedDPI float64, dropped int, err error) {
	p := d.pages[pn-1]
	if p.src == nil || p.blank || p.tiles != nil || p.picture != nil {
		warn(pn, OCRPageError, "the page was made by this document and not read from a file, so it has nothing to put words on: save and open the file first")
		return nil, "", 0, 0, 0, errors.New("not a page read from a file")
	}
	if len(p.redactions) > 0 {
		warn(pn, OCRPageError, "the page is redacted, and words read from it would give back what the redaction took out")
		return nil, "", 0, 0, 0, errors.New("redacted")
	}
	box := d.sourceBox(p)
	bw, bh := box[2]-box[0], box[3]-box[1]
	rot := ((p.rotate % 360) + 360) % 360
	usedDPI = dpi
	if px := bw / 72 * dpi * (bh / 72 * dpi); px > float64(maxPixels) {
		usedDPI = dpi * math.Sqrt(float64(maxPixels)/px) * 0.999
		if usedDPI < minOCRDPI {
			warn(pn, OCRPageError, "the page is %g x %g points: even at %g DPI it is over %d pixels", bw, bh, minOCRDPI, maxPixels)
			return nil, "", 0, usedDPI, 0, errors.New("too large")
		}
		warn(pn, OCRDPIReduced, "drawn at %.0f DPI instead of %g, to stay within %d pixels", usedDPI, dpi, maxPixels)
	}
	// ⛔ The timeout covers drawing AND reading: a page of a few thousand
	// full-page fills costs seconds to draw, and drawing is the part a hostile
	// file controls. The page's time ends at the earlier of the timeout and the
	// context's deadline, and the renderer is told so.
	start := time.Now()
	var pageEnd time.Time
	if timeout > 0 {
		pageEnd = start.Add(timeout)
	}
	if dl, ok := ctx.Deadline(); ok && (pageEnd.IsZero() || dl.Before(pageEnd)) {
		pageEnd = dl
	}
	var draw time.Duration
	if !pageEnd.IsZero() {
		if draw = time.Until(pageEnd); draw <= 0 {
			warn(pn, OCRRecognizeTimeout, "the page's time was over before it was drawn")
			return nil, "", 0, usedDPI, 0, context.DeadlineExceeded
		}
	}
	// Without a page time the run's own end (the total, or the caller's) is not
	// the page's: one page keeps the ceiling.
	if timeout <= 0 {
		draw = min(draw, maxUnlimitedDraw)
	}
	// Zero would be the renderer's own default (30 s), not "no limit".
	draw = drawLimit(draw)
	// The drawing is waited for only as long as ctx lasts (see drawContext): a
	// cancelled run returns at once instead of when the renderer notices.
	img, rerr := drawContext(ctx, ocrRender, src, pn, render.Options{DPI: usedDPI, MaxPixels: maxPixels, MaxDuration: draw})
	if rerr != nil {
		if errors.Is(rerr, render.ErrTimedOut) {
			if ctx.Err() == nil {
				warn(pn, OCRRecognizeTimeout, "drawing the page at %.0f DPI took longer than the %v it had", usedDPI, draw.Round(time.Millisecond))
			}
		} else if ctx.Err() == nil {
			warn(pn, OCRPageError, "drawing the page at %.0f DPI: %v", usedDPI, rerr)
		}
		return nil, "", 0, usedDPI, 0, rerr
	}
	gray := lstm.ToGray(imageops.AsRGBA(img))
	if opt.Binarize {
		binarize(gray.Pix)
	}
	rctx, cancel := ctx, context.CancelFunc(func() {})
	if !pageEnd.IsZero() {
		rctx, cancel = context.WithDeadline(ctx, pageEnd)
	}
	page, rerr := ocrRecognize(rctx, rec, gray, ocr.Options{PSM: opt.PSM})
	cancel()
	if rerr != nil {
		if ctx.Err() == nil {
			kind := OCRRecognizeError
			if errors.Is(rerr, context.DeadlineExceeded) {
				kind = OCRRecognizeTimeout
			}
			warn(pn, kind, "%v", rerr)
		}
		return nil, "", 0, usedDPI, 0, rerr
	}
	w, h := gray.Rect.Dx(), gray.Rect.Dy()
	mapped, dropped := mapOCRWords(page.Words, page.Angle, w, h, box, rot)
	if dropped > 0 {
		warn(pn, OCRDrawError, "%d word(s) had no usable box or text and were left out", dropped)
	}
	return mapped, pageText(page), page.Angle, usedDPI, dropped, nil
}

// binarize is BentoPDF's: brighter than 128 is white, the rest black. The input
// is already grey, which is its luma.
func binarize(pix []byte) {
	for i, v := range pix {
		if v > 128 {
			pix[i] = 255
		} else {
			pix[i] = 0
		}
	}
}

// pageText is the page's words, a line per line, a blank line between blocks.
func pageText(p *ocr.Page) string {
	var sb strings.Builder
	for i, w := range p.Words {
		if i > 0 {
			switch prev := p.Words[i-1]; {
			case w.Block != prev.Block:
				sb.WriteString("\n\n")
			case w.Line != prev.Line:
				sb.WriteByte('\n')
			default:
				sb.WriteByte(' ')
			}
		}
		sb.WriteString(ocr.CleanText(w.Text))
	}
	return sb.String()
}

// mapOCRWords puts the recogniser's words, in the pixels of the page it read, onto
// the page's own user space.
//
// The page was drawn W x H pixels, from the area of the page a viewer shows
// (box, in the page's user space, y upwards) as it is DISPLAYED, that is turned
// by rot degrees clockwise (/Rotate, a multiple of ninety). A word is placed as
// an origin (its bottom left corner), a width and a height, and the angle of
// its baseline, as AddInvisibleText wants, so the steps are:
//
//  1. If the recogniser turned the page back by skew degrees (it does so at
//     0.3 and over), the word's origin is turned forward again about the centre of
//     the drawn page, and the baseline takes the skew as its angle. In an image
//     whose y points down the point (dx, dy) from the centre goes to
//     (dx cos s + dy sin s, -dx sin s + dy cos s).
//  2. Pixels to points, with the y axis turned to point upwards. The scale is the
//     page's displayed size over the image's, per axis, so a render that came out
//     a pixel short does not move a word.
//  3. Undo /Rotate: the displayed page is the page turned clockwise by rot, so a
//     displayed point (u, v) is the page's point (xr, yr) = (v, h-u) at 270, (w-u,
//     h-v) at 180 and (w-v, u) at 90, and the baseline angle gains rot degrees.
//
// A word whose box is not usable is dropped and counted: one such word must not
// cost the page the others, which AddInvisibleText's all or nothing would.
func mapOCRWords(in []ocr.Word, skew float64, w, h int, box [4]float64, rot int) (out []Word, dropped int) {
	bw, bh := box[2]-box[0], box[3]-box[1]
	dw, dh := bw, bh // the displayed page
	if rot == 90 || rot == 270 {
		dw, dh = bh, bw
	}
	if w <= 0 || h <= 0 {
		return nil, len(in)
	}
	sx, sy := dw/float64(w), dh/float64(h)
	turned := math.Abs(skew) >= ocrTurnThreshold
	sin, cos := math.Sincos(skew * math.Pi / 180)
	cx, cy := float64(w)/2, float64(h)/2
	out = make([]Word, 0, len(in))
	for _, ow := range in {
		if len(out) >= MaxInvisibleWords {
			dropped++
			continue
		}
		ox, oy := float64(ow.Box.Min.X), float64(ow.Box.Max.Y) // bottom left, y down
		angle := 0.0
		if turned {
			dx, dy := ox-cx, oy-cy
			ox, oy = cx+dx*cos+dy*sin, cy-dx*sin+dy*cos
			angle = skew
		}
		wpx, hpx := float64(ow.Box.Dx()), float64(ow.Box.Dy())
		u, v := ox*sx, dh-oy*sy
		var xr, yr float64
		switch rot {
		case 90:
			xr, yr = bw-v, u
		case 180:
			xr, yr = bw-u, bh-v
		case 270:
			xr, yr = v, bh-u
		default:
			xr, yr = u, v
		}
		x, y := box[0]+xr, box[1]+yr
		word := Word{
			Text:  ocr.CleanText(ow.Text),
			Box:   [4]float64{x, y, x + wpx*sx, y + hpx*sy},
			Angle: angle + float64(rot),
		}
		if checkWord(word) != nil {
			dropped++
			continue
		}
		out = append(out, word)
	}
	return out, dropped
}
