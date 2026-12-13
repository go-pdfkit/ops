package ops

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sync"
	"sync/atomic"

	"github.com/go-pdfkit/reader"
)

// A tile places one page inside another. The matrix maps the tile's own
// coordinates — a box with its corner at the origin — into the page.
type tile struct {
	from   Page
	matrix [6]float64
}

// Blank adds an empty page of the given size at the end.
func (d *Doc) Blank(width, height float64) {
	d.pages = append(d.pages, Page{blank: true, size: [2]float64{width, height}})
}

// InsertBlank puts an empty page before the page at i, counting from one; an
// index one past the end appends. The size is taken from the page it precedes,
// or from the one before it at the end of the document.
func (d *Doc) InsertBlank(i int) error {
	if i < 1 || i > len(d.pages)+1 {
		return fmt.Errorf("ops: cannot insert before page %d of %d", i, len(d.pages))
	}
	size := [2]float64{595.276, 841.89}
	switch {
	case i <= len(d.pages):
		size = d.effectiveSize(d.pages[i-1])
	case len(d.pages) > 0:
		size = d.effectiveSize(d.pages[len(d.pages)-1])
	}
	blank := Page{blank: true, size: size}
	d.pages = append(d.pages[:i-1], append([]Page{blank}, d.pages[i-1:]...)...)
	return nil
}

// NUp lays n pages on each sheet, in reading order. The sheet keeps the size
// of the first page, and the grid is whichever arrangement of at least n cells
// gives cells closest in shape to the pages going into them.
func (d *Doc) NUp(n int) error {
	if n < 1 {
		return fmt.Errorf("ops: %d pages to a sheet makes no sense", n)
	}
	if len(d.pages) == 0 {
		return fmt.Errorf("ops: an empty document has nothing to lay out")
	}
	if n == 1 {
		return nil
	}
	sheet := d.effectiveSize(d.pages[0])
	cols, rows := bestGrid(n, sheet[0]/sheet[1], sheet[0]/sheet[1])
	var out []Page
	for i := 0; i < len(d.pages); i += n {
		end := i + n
		if end > len(d.pages) {
			end = len(d.pages)
		}
		out = append(out, d.layOut(d.pages[i:end], sheet, cols, rows))
	}
	d.pages = out
	return nil
}

// Booklet reorders the pages for saddle-stitch printing — folded in half and
// stapled through the spine — and lays them two to a sheet. Blank pages are
// added so the count is a multiple of four, which is what folding needs.
func (d *Doc) Booklet() error {
	if len(d.pages) == 0 {
		return fmt.Errorf("ops: an empty document has nothing to fold")
	}
	size := d.effectiveSize(d.pages[0])
	order := bookletOrder(len(d.pages))
	ordered := make([]Page, 0, len(order))
	for _, n := range order {
		if n > len(d.pages) {
			ordered = append(ordered, Page{blank: true, size: size})
			continue
		}
		ordered = append(ordered, d.pages[n-1])
	}
	// A booklet sheet is two pages side by side, whatever shape they are:
	sheet := [2]float64{size[0] * 2, size[1]}
	var out []Page
	for i := 0; i+1 < len(ordered); i += 2 {
		out = append(out, d.layOut(ordered[i:i+2], sheet, 2, 1))
	}
	d.pages = out
	return nil
}

// bookletOrder returns the page numbers in the order a folded booklet wants
// them, counting from one, with numbers past the end standing for blanks.
func bookletOrder(n int) []int {
	m := (n + 3) / 4 * 4
	out := make([]int, 0, m)
	for k := 0; k < m/4; k++ {
		out = append(out, m-2*k, 2*k+1, 2*k+2, m-2*k-1)
	}
	return out
}

// bestGrid picks the arrangement of at least n cells whose cells come closest
// in shape to the pages that will go in them.
func bestGrid(n int, sheetAspect, pageAspect float64) (cols, rows int) {
	best := math.Inf(1)
	cols, rows = n, 1
	for c := 1; c <= n; c++ {
		r := (n + c - 1) / c
		cell := sheetAspect * float64(r) / float64(c)
		score := math.Abs(math.Log(cell / pageAspect))
		// A grid with cells to spare is worse than a tight one of equal shape.
		score += 0.01 * float64(c*r-n)
		if score < best {
			best, cols, rows = score, c, r
		}
	}
	return cols, rows
}

// layOut places pages into the cells of a grid on one sheet.
func (d *Doc) layOut(pages []Page, sheet [2]float64, cols, rows int) Page {
	out := Page{size: sheet}
	cw, ch := sheet[0]/float64(cols), sheet[1]/float64(rows)
	for i, p := range pages {
		col, row := i%cols, i/cols
		size := d.effectiveSize(p)
		scale := math.Min(cw/size[0], ch/size[1])
		x := float64(col)*cw + (cw-size[0]*scale)/2
		// Rows run down the sheet, so the first row is at the top.
		y := sheet[1] - float64(row+1)*ch + (ch-size[1]*scale)/2
		out.tiles = append(out.tiles, tile{from: p, matrix: [6]float64{scale, 0, 0, scale, x, y}})
	}
	return out
}

// Overlay draws each page of another document on top of the pages here, in
// order. When the other document has fewer pages its last page is not
// repeated: pages past its end are left alone.
func (d *Doc) Overlay(other *Doc) error { return d.combine(other, true) }

// Underlay draws each page of another document underneath the pages here.
func (d *Doc) Underlay(other *Doc) error { return d.combine(other, false) }

// combine puts one document's pages over or under this one's.
func (d *Doc) combine(other *Doc, onTop bool) error {
	if len(other.pages) == 0 {
		return fmt.Errorf("ops: the document to draw has no pages")
	}
	for i := range d.pages {
		if i >= len(other.pages) {
			break
		}
		base, mark := d.pages[i], other.pages[i]
		size := d.effectiveSize(base)
		markSize := d.effectiveSize(mark)
		scale := math.Min(size[0]/markSize[0], size[1]/markSize[1])
		placed := tile{from: mark, matrix: [6]float64{scale, 0, 0, scale,
			(size[0] - markSize[0]*scale) / 2, (size[1] - markSize[1]*scale) / 2}}
		whole := tile{from: base, matrix: [6]float64{1, 0, 0, 1, 0, 0}}
		page := Page{size: size}
		if onTop {
			page.tiles = []tile{whole, placed}
		} else {
			page.tiles = []tile{placed, whole}
		}
		d.pages[i] = page
	}
	return nil
}

// effectiveSize reports how wide and tall a page is once its rotation has been
// taken into account.
func (d *Doc) effectiveSize(p Page) [2]float64 {
	if p.blank || p.tiles != nil {
		if p.rotate == 90 || p.rotate == 270 {
			return [2]float64{p.size[1], p.size[0]}
		}
		return p.size
	}
	b := d.sourceBox(p)
	w, h := b[2]-b[0], b[3]-b[1]
	if p.rotate == 90 || p.rotate == 270 {
		return [2]float64{h, w}
	}
	return [2]float64{w, h}
}

// sourceBox reports the box a borrowed page occupies: its crop box where it
// has one, its media box otherwise, and A4 when it has neither.
func (d *Doc) sourceBox(p Page) [4]float64 {
	if p.crop != nil {
		return [4]float64{p.crop[0], p.crop[1], p.crop[2], p.crop[3]}
	}
	if p.media != nil {
		return [4]float64{p.media[0], p.media[1], p.media[2], p.media[3]}
	}
	page, _ := p.src.Page(p.number)
	for _, key := range []reader.Name{"CropBox", "MediaBox"} {
		if b, ok := rectangle(p.src, page.Get(key)); ok {
			return b
		}
	}
	return [4]float64{0, 0, 595.276, 841.89}
}

// rectangle reads a PDF rectangle, normalised so the first corner is the lower
// left one — files do write them the other way round.
func rectangle(src *reader.Document, o reader.Object) ([4]float64, bool) {
	var out [4]float64
	resolved := resolve(src, o)
	arr, ok := reader.ToArray(resolved)
	if !ok || len(arr) < 4 {
		return out, false
	}
	for i := 0; i < 4; i++ {
		e := resolve(src, arr[i])
		v, ok := reader.ToFloat(e)
		if !ok {
			return out, false
		}
		out[i] = v
	}
	if out[0] > out[2] {
		out[0], out[2] = out[2], out[0]
	}
	if out[1] > out[3] {
		out[1], out[3] = out[3], out[1]
	}
	if out[0] == out[2] || out[1] == out[3] {
		return out, false
	}
	return out, true
}

// composeContent builds the content stream that draws a composed page's tiles.
func (d *Doc) composeContent(w *reader.Writer, p Page) ([]byte, reader.Dict) {
	xobjects := reader.Dict{}
	var content bytes.Buffer
	for i, t := range p.tiles {
		name := reader.Name(fmt.Sprintf("Tile%d", i))
		xobjects[name] = d.asForm(w, t.from)
		content.WriteString("q ")
		writeMatrix(&content, t.matrix)
		fmt.Fprintf(&content, " cm /%s Do Q\n", name)
	}
	return content.Bytes(), reader.Dict{"XObject": xobjects}
}

// writeMatrix renders six numbers the way a content stream spells a matrix.
func writeMatrix(w *bytes.Buffer, m [6]float64) {
	for i, v := range m {
		if i > 0 {
			w.WriteByte(' ')
		}
		w.Write(reader.FormatObject(reader.Real(v)))
	}
}

// asForm turns any page into a form that can be drawn inside another, with
// its own coordinates running from the origin to its effective size, so
// whatever places it need only scale and translate. A page's rotation is
// baked into the form's matrix here, exactly as a viewer would apply it.
func (d *Doc) asForm(w *reader.Writer, p Page) reader.Ref {
	// ⛔ PICTURES COUNT HERE AS MARKS DO. A borrowed page with something drawn
	// on it has to be wrapped — the drawing goes on the wrapper and the page
	// itself becomes a tile inside it — and this condition counted marks
	// alone. A page carrying a placed picture went down the plain path and the
	// picture was never drawn: not an error, just an absence, which is the
	// half of this that nothing noticed for as long as only XFA fed it.
	if (len(p.marks) > 0 || len(p.pictures) > 0) && !p.blank && p.tiles == nil {
		inner := p
		inner.marks = nil
		inner.pictures = nil
		size := d.effectiveSize(p)
		return d.asForm(w, Page{
			size:     size,
			marks:    p.marks,
			pictures: p.pictures,
			tiles:    []tile{{from: inner, matrix: [6]float64{1, 0, 0, 1, 0, 0}}},
		})
	}
	// A page drawn many times is written once. Poster is the verb that makes
	// this acute -- its tile count grows as a product, so a 4x4 poster of one
	// page embedded that page sixteen times. Measured on a single page with a
	// 20 kB content stream: 4 tiles 50 kB, 9 tiles 113 kB, 16 tiles 200 kB,
	// ten times the source. NUp and Booklet share the mechanism and only pay
	// it where a page actually repeats.
	key, cacheable := formKey(p)
	if cacheable {
		if ref, ok := d.forms[key]; ok {
			return ref
		}
	}
	var content []byte
	var shared string
	var packed *reader.Stream
	extra := reader.Dict{
		"Type":    reader.Name("XObject"),
		"Subtype": reader.Name("Form"),
	}
	box := [4]float64{0, 0, p.size[0], p.size[1]}
	switch {
	// ⛔ WHAT IS DRAWN COMES FIRST, and the blank case after it. The other way
	// round — which is how this stood — a blank page that CARRIES something
	// emitted an empty form: `blank` then `number` then `nup` lost the page
	// numbers, and a signature placed on a made page vanished the same way.
	// Nothing failed, which is why nothing noticed; the sheet simply came out
	// empty where the drawing was. "Blank" has to mean nothing is on it, not
	// that nothing was on it to start with.
	case p.tiles != nil || len(p.marks) > 0 || len(p.pictures) > 0:
		var res reader.Dict
		content, res = d.madeContent(w, p, [4]float64{0, 0, p.size[0], p.size[1]})
		extra["Resources"] = res
	case p.blank:
	default:
		page, _ := p.src.Page(p.number)
		box = d.sourceBox(p)
		if p.rewroteContent() {
			// ⛔⛔ A PAGE WITH A PENDING REWRITE IS NEVER PACKED FROM ITS SOURCE. The
			// default arm below reads the page's ORIGINAL stream, and a redacted page
			// composed by NUp, Booklet, Poster, Divide, Overlay or Underlay was
			// written with the words the redaction had promised to remove, and
			// no error (published in v0.45.1). One accessor answers for every
			// consumer of a page's content: see [Doc.rewrittenForm].
			content, extra["Resources"] = d.rewrittenForm(w, p, page)
			break
		}
		// ⛔ PAGES THAT SHARE ONE CONTENT STREAM SHARE ONE FORM. The key above is
		// the page's NUMBER, so a file whose N pages all name the same stream
		// decoded it N times and deflated it N times (35 KB of file, 9.4 GB of
		// work under NUp). What the form is made of is the content, the resources,
		// the boxes and the rotation, and the key says exactly those.
		shared = sharedFormKey(p, page, box)
		if ref, ok := d.forms[shared]; ok {
			return ref
		}
		// ⛔ THE CONTENT IS PACKED ONCE PER STREAM, not once per form. The key
		// above names the boxes and the resources too, so a file whose pages
		// share one stream but each carry a MediaBox of their own (or a
		// /Resources of their own) gets one form each, and each form decoded the
		// stream and deflated it again: 43 KB of file, 55 MB of work. The forms
		// differ in their dictionaries; the bytes are the same, so they are
		// decoded and compressed once and every form points at that.
		packKey := fmt.Sprintf("p|%p|%s", p.src, reader.AppendObject(nil, page.Get("Contents")))
		pack, ok := d.packs[packKey]
		if !ok {
			packsMade.Add(1)
			var cerr error
			content, cerr = p.src.PageContent(p.number)
			if cerr != nil {
				// ⛔⛔ A REFUSED PAGE IS NOT AN EMPTY ONE. This was `content, _ =`, and
				// a page the reader's budget refused was packed as nothing: NUp
				// wrote blank sheets with no error. The write fails.
				d.redactErr = errors.Join(d.redactErr, fmt.Errorf("ops: page %d could not be read: %w", p.number, cerr))
				content = nil
			}
			pack = contentStream(content, nil)
			d.packs[packKey] = pack
		}
		packed = pack
		extra["Resources"] = w.Copy(p.src, page.Get("Resources"))
	}
	extra["BBox"] = boxArray(box)
	extra["Matrix"] = matrixArray(rotationMatrix(p.rotate, box))
	var st *reader.Stream
	if packed != nil {
		st = &reader.Stream{Dict: reader.Dict{}, Raw: packed.Raw}
		for k, v := range packed.Dict {
			st.Dict[k] = v
		}
		for k, v := range extra {
			st.Dict[k] = v
		}
	} else {
		st = contentStream(content, extra)
	}
	ref := w.Add(st)
	if cacheable {
		d.forms[key] = ref
	}
	if shared != "" {
		d.forms[shared] = ref
	}
	return ref
}

// rewrittenForm is the content and the resources of a borrowed page that carries
// a redaction, a recolouring, a text replacement or an outlining, for the form
// that draws it inside another page. It is the composing verbs' counterpart of
// what buildBorrowedPage does for a page written on its own, and it never reads
// the page's original stream or original pictures when a redaction is pending:
// a rewrite that fails fails the write (redactErr) and leaves the form empty.
func (d *Doc) rewrittenForm(w *reader.Writer, p Page, page reader.Dict) ([]byte, reader.Dict) {
	out, rewritten, err := d.rewrittenContent(p)
	d.outlineRes = nil
	if p.outline && err == nil {
		var oerr error
		out, d.outlineRes, oerr = d.outlinedPage(w, p, page)
		if oerr != nil {
			err, d.outlineRes = oerr, nil
		} else {
			rewritten = true
		}
	}
	imgs, ierr := d.plannedImages(&p, p.redactions)
	err = errors.Join(err, ierr)
	if err != nil {
		d.redactErr = errors.Join(d.redactErr, err)
		return nil, reader.Dict{}
	}
	if !rewritten {
		// A recolouring that could not be applied leaves the page as it was; a
		// redaction never gets here (it is rewritten, or it is an error).
		var cerr error
		out, cerr = pageContent(p.src, p.number)
		if cerr != nil {
			d.redactErr = errors.Join(d.redactErr, fmt.Errorf("ops: page %d could not be read: %w", p.number, cerr))
			return nil, reader.Dict{}
		}
	}
	res := d.borrowedResources(w, p, page, imgs)
	d.outlineRes = nil
	if len(p.redactions) > 0 {
		out = append(append(append([]byte("q\n"), out...), "\nQ\n"...), redactionFill(p.redactions)...)
	}
	return out, res
}

// packsMade counts the content streams decoded and compressed for a form: a test
// reads it to tell one pack per distinct stream from one per form.
var packsMade atomic.Int64

// sharedFormKey identifies a borrowed page's form by what the form is built
// from: the source, the page's /Contents (as the file writes it), its /Resources
// (a reference as written, a direct object by identity — an inherited one is the
// same object on every page that inherits it), the box it is cut to and its
// rotation.
func sharedFormKey(p Page, page reader.Dict, box [4]float64) string {
	return fmt.Sprintf("c|%p|%s|%s|%v|%d", p.src, reader.AppendObject(nil, page.Get("Contents")),
		identityKey(page.Get("Resources")), box, p.rotate)
}

// identityKey spells an object so that the same indirect reference, or the same
// direct container, gives the same string and two different ones never do.
func identityKey(o reader.Object) string {
	if v, ok := o.(reader.Dict); ok {
		return fmt.Sprintf("d%x/%d", reflect.ValueOf(v).Pointer(), len(v))
	}
	return string(reader.AppendObject(nil, o))
}

// formKey identifies a page whose form depends on nothing but the page, so two
// tiles drawing it can share one.
//
// Only a BORROWED page qualifies. A composed one holds tiles of its own, a
// blank one nothing, a picture its own bytes, and a marked one text that is
// resolved per page -- all of them cheap to write and none of them worth the
// risk of a key that misses a difference. What identifies a borrowed page is
// its source document, its number in it, its rotation and the two boxes: those
// are exactly what the form's content, resources, BBox and Matrix are built
// from below.
func formKey(p Page) (string, bool) {
	// ⛔ A page with a PLACED PICTURE is not cacheable either, for the same
	// reason a marked one is not: the key says nothing about what was drawn on
	// it, so two pages of the same source — one signed, one not — would share
	// one form and the signature would appear on both, or on neither.
	if p.src == nil || p.tiles != nil || p.picture != nil || p.blank ||
		len(p.marks) > 0 || len(p.pictures) > 0 || p.rewroteContent() {
		return "", false
	}
	return fmt.Sprintf("%p|%d|%d|%v|%v", p.src, p.number, p.rotate, p.media, p.crop), true
}

// rotationMatrix maps a page's own box onto a box of its effective size with a
// corner at the origin, turning it by the page's rotation on the way.
func rotationMatrix(rotate int, b [4]float64) [6]float64 {
	switch rotate {
	case 90:
		return [6]float64{0, -1, 1, 0, -b[1], b[2]}
	case 180:
		return [6]float64{-1, 0, 0, -1, b[2], b[3]}
	case 270:
		return [6]float64{0, 1, -1, 0, b[3], -b[0]}
	}
	return [6]float64{1, 0, 0, 1, -b[0], -b[1]}
}

// matrixArray renders six numbers as a PDF array.
func matrixArray(m [6]float64) reader.Array {
	out := make(reader.Array, 6)
	for i, v := range m {
		out[i] = reader.Real(v)
	}
	return out
}

// boxArray renders a rectangle as a PDF array.
func boxArray(b [4]float64) reader.Array {
	return reader.Array{reader.Real(b[0]), reader.Real(b[1]), reader.Real(b[2]), reader.Real(b[3])}
}

var zlibWriters sync.Pool

// contentStream makes a stream out of content this package generated,
// compressed, since it was decoded to get here and would otherwise go back out
// several times its size.
func contentStream(data []byte, extra reader.Dict) *reader.Stream {
	d := reader.Dict{}
	for k, v := range extra {
		d[k] = v
	}
	if len(data) == 0 {
		return &reader.Stream{Dict: d}
	}
	var buf bytes.Buffer
	// A zlib writer is about two megabytes of tables, so a page of ten bytes
	// would cost two megabytes: one is kept and reset for the next.
	zw, _ := zlibWriters.Get().(*zlib.Writer)
	if zw == nil {
		zw = zlib.NewWriter(&buf)
	} else {
		zw.Reset(&buf)
	}
	// A bytes.Buffer never fails to take bytes, and Close only flushes.
	zw.Write(data)
	zw.Close()
	zlibWriters.Put(zw)
	d["Filter"] = reader.Name("FlateDecode")
	return &reader.Stream{Dict: d, Raw: buf.Bytes()}
}

// madeContent builds the content stream and resources of a page this package
// made: the tiles it draws, then the text stamped on top of them.
func (d *Doc) madeContent(w *reader.Writer, p Page, area [4]float64) ([]byte, reader.Dict) {
	var content []byte
	resources := reader.Dict{}
	switch {
	case p.tiles != nil:
		content, resources = d.composeContent(w, p)
	case p.picture != nil:
		content, resources = d.pictureContent(w, p, area)
	}
	if len(p.pictures) > 0 {
		pics, res := placedContent(w, p, map[reader.Name]bool{})
		content = append(content, pics...)
		resources = mergeResources(resources, res)
	}
	if len(p.marks) > 0 {
		stamp, fonts, alpha := d.stampContent(p, area)
		content = append(content, stamp...)
		resources = mergeResources(resources, stampResources(fonts, alpha))
	}
	return content, resources
}
