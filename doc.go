// Package ops is the verb layer of go-pdfkit: what people actually do to a PDF
// they already have. Merge two files, pull out pages three to seven, turn a
// page the right way up, drop the metadata, split a report into chapters.
//
// A document here is an ordered list of pages, each borrowed from a source
// file, plus the document-level pieces. Every operation rearranges that list or
// annotates its entries, and nothing is applied until [Doc.Bytes] is called.
// An operation therefore costs nothing until it has to, pages from several
// files mix freely, and the list stays a plain value.
package ops

import (
	"fmt"

	"github.com/go-pdfkit/forms"
	"github.com/go-pdfkit/reader"
)

// beginOperation opens a new scope of the reader's delivery ceiling on every
// source document, once per operation of this package that reads them (a write,
// a redaction). The ceiling is a lifetime sum by default, so a document read over
// and over would run out and be refused for what it had already been read for;
// one operation is the unit it bounds. The scope is HELD until the returned
// function is called, so the per-page scopes of the renderer and the extractor
// (right for a viewer drawing one page) do not multiply the bound by the page
// count here. See [reader.Document.HoldOperation].
func (d *Doc) beginOperation() (end func()) {
	var ends []func()
	seen := map[*reader.Document]bool{}
	// A composed page (NUp, Booklet, Overlay...) reads the pages it places, and
	// those are sources too: held with the rest, or the ceiling of a document
	// that was composed is a lifetime sum again.
	var hold func(p Page)
	hold = func(p Page) {
		if p.src != nil && !seen[p.src] {
			seen[p.src] = true
			ends = append(ends, p.src.HoldOperation())
		}
		for _, t := range p.tiles {
			hold(t.from)
		}
	}
	for _, p := range d.pages {
		hold(p)
	}
	return func() {
		for _, e := range ends {
			e()
		}
	}
}

// A Doc is a document being assembled: pages in the order they will be
// written, and the trailer's information dictionary.
type Doc struct {
	pages   []Page
	info    reader.Dict
	version string

	// What to leave behind when the file is written.
	sanitize     bool
	flatten      bool
	dropAnnots   bool
	dropOutlines bool
	// outline, when set, is written instead of carrying the sources' own
	// bookmarks over: a document assembled rather than merged has an outline
	// of its caller's rather than of anybody else's.
	outline []Bookmark

	// addFields are form fields to put into the document, held until the write
	// because a widget names the page OBJECT it sits on and the pages have no
	// object numbers until then. See [Doc.AddFields].
	addFields []forms.Field

	// marks are text markup annotations to put over the pages, held until the
	// write for the same reason as the widgets above. See [Doc.Mark].
	marks []Markup

	// notes and freeText are the annotations that say something of their own
	// rather than marking what the page says — a sticky note and a text box.
	// Held until the write, like the marks. See [Doc.AddNotes],
	// [Doc.AddFreeText].
	notes    []Note
	freeText []FreeText

	// shapes are lines, rectangles and ellipses to draw over the pages, held
	// until the write like the annotations above. See [Doc.AddShapes].
	shapes []Shape

	// labels is one page label per page, and labelsSet says the caller has
	// decided them — including deciding there are none, which is why the two
	// are separate: a nil labels with labelsSet is "remove the labels" and a
	// nil labels without it is "carry over what the sources said".
	labels    []string
	labelsSet bool

	// layerEdits are changes to the optional content, held until the file is
	// written. They are kept as EDITS rather than as a resolved layer list
	// because the layers of the result are the union of every source's, and
	// that union does not exist until the pages are known to be final.
	layerEdits []layerEdit

	// unreached counts the text-showing operations the last write could not
	// recolour, because they are inside a Form XObject. See
	// [Doc.UnreachedText].
	unreached int

	// attached are files to put inside the document, and dropped are the names
	// of files it came in with that are not to go back out. A file the source
	// carried is kept by being copied at write time rather than held here, so
	// a document with a large attachment is not a large document in memory.
	attached []Attachment
	dropped  []string

	// How the file is written: packed into compressed object streams, and
	// protected or not.
	packed  bool
	protect *reader.Encryption

	// maxPixels is the ceiling on a picture handed to [Doc.Picture] or
	// [Doc.Place]; zero means codec.DefaultMaxPixels. See [Doc.SetMaxPixels].
	maxPixels int

	// redactErr is set during a write when a page that was to be redacted
	// could not be, and makes [Doc.Bytes] fail rather than hand back a
	// document that looks redacted. Cleared at the start of every write.
	redactErr error

	// dests holds each source's named destinations, read once, for the writes
	// that remap links (see destCache).
	dests destCache

	// forms are the page-forms already written during the write in progress,
	// so a page drawn many times is embedded once. Made in [Doc.Bytes] and
	// dropped with it: a reader.Ref belongs to the writer that issued it, and
	// a cache outliving the write would hand the next one numbers that mean
	// nothing there.
	forms map[string]reader.Ref
	// packs holds a borrowed page's content once decoded and deflated, by the
	// stream it came from, so forms that differ only in their boxes share it.
	packs map[string]*reader.Stream

	// outliners are the text-to-paths converters of the write in progress, one
	// per source document, and outlineRes the resources the page being built
	// ended up with. Both belong to one write, like forms. See [Doc.OutlineText].
	outliners      map[*reader.Document]*outliner
	outlineRes     reader.Dict
	outlineSkipped int
	// outlineEnd is when the outlining of the write in progress must be over: one
	// time for the whole write, however many pages and source documents it has.
	outlineEnd outlineTime

	// glyphless is the shared font of the invisible text of the write in
	// progress, nil outside one and when no page has any.
	glyphless *glyphless
}

// A Page is one page of a document, borrowed from the file it came from. The
// rotation is what will be written, not what the source said.
type Page struct {
	src    *reader.Document
	number int // the page's number in its source, counting from one
	rotate int // a multiple of 90, normalised to 0, 90, 180 or 270
	media  []float64
	crop   []float64

	// A page is composed rather than borrowed when it has tiles, and blank
	// when it has neither. size is the sheet, in points, for both.
	tiles []tile
	blank bool
	size  [2]float64

	// picture is set when the page is one image made into a page.
	picture *picture

	// pictures are images drawn at a place on the page rather than over the
	// whole of it. They go under the marks, being what a form is printed on.
	pictures []placedPicture

	// marks is the text drawn on top of whatever the page already shows.
	marks []stampInstance

	// recolour, when set, is the colour this page's own text is to be painted
	// in. A pointer rather than a value with a flag beside it, because black
	// is a colour somebody asks for.
	recolour *[3]float64

	// redactions are the regions of this page whose content is to be REMOVED
	// from its stream, and the colour painted over each once it is gone. They
	// are checked for what cannot be removed when Redact is called rather than
	// when the document is written: see [Doc.Redact].
	redactions []Redaction

	// textEdits are replacements for the text this page already draws, checked
	// when ReplaceText is called rather than when the document is written: see
	// [Doc.ReplaceText].
	textEdits []TextEdit

	// outline says the page's text is to be written as paths: see
	// [Doc.OutlineText].
	outline bool

	// invisible are the words drawn over the page in rendering mode 3: see
	// [Doc.AddInvisibleText].
	invisible []Word
	// invisibleOwner is the document whose AddInvisibleText made the list, the
	// only one that may append to it in place.
	invisibleOwner *Doc
}

// rewroteContent says whether this page's own content stream is replaced rather
// than carried over.
//
// ⛔ ONE ANSWER FOR EVERY PLACE THAT ASKS. Three things rewrite a page's stream
// — a recolouring, a redaction and a text replacement — and three places need
// to know: the rewrite itself, the copy that must NOT carry the old stream into
// the file beside it, and the decoration that must build on the new one. Each
// of those was written with its own list, and a list that forgets a case fails
// in silence: a page both redacted and stamped came back with the redacted text
// still in it, and the fill over it made the document look clean.
func (p Page) rewroteContent() bool {
	return p.recolour != nil || len(p.redactions) > 0 || len(p.textEdits) > 0 || p.outline
}

// Open reads a PDF file held in memory, with the empty password.
func Open(b []byte) (*Doc, error) { return OpenWithPassword(b, "") }

// OpenWithPassword reads a PDF file that may be encrypted.
func OpenWithPassword(b []byte, password string) (*Doc, error) {
	src, err := reader.OpenWithPassword(b, password)
	if err != nil {
		return nil, err
	}
	return FromDocument(src), nil
}

// FromDocument wraps an already-parsed document. Every page the document
// reports can be read — the page tree walk has already established that — so
// there is nothing here that can fail.
func FromDocument(src *reader.Document) *Doc {
	d := &Doc{version: src.Version()}
	for i := 1; i <= src.PageCount(); i++ {
		page, _ := src.Page(i)
		d.pages = append(d.pages, Page{src: src, number: i, rotate: rotationOf(src, page)})
	}
	if info, ok := src.GetDict(src.Trailer(), "Info"); ok {
		d.info = reader.Dict{}
		for k, v := range info {
			resolved := resolve(src, v)
			d.info[k] = resolved
		}
	}
	return d
}

// New returns an empty document, for merging into.
func New() *Doc { return &Doc{version: "1.7"} }

// rotationOf reads a page's /Rotate, normalised.
func rotationOf(src *reader.Document, page reader.Dict) int {
	// A page the tree produced always reads; an entry that is not a number
	// simply is not a rotation.
	o := resolve(src, page.Get("Rotate"))
	n, ok := reader.ToInt(o)
	if !ok {
		return 0
	}
	return normaliseRotation(int(n))
}

// normaliseRotation folds any multiple of ninety degrees into 0, 90, 180 or
// 270. A value that is not a multiple of ninety is not a rotation the format
// allows, and reads as none.
func normaliseRotation(deg int) int {
	if deg%90 != 0 {
		return 0
	}
	deg %= 360
	if deg < 0 {
		deg += 360
	}
	return deg
}

// PageCount reports how many pages the document has.
func (d *Doc) PageCount() int { return len(d.pages) }

// Version reports the PDF version that will be written.
func (d *Doc) Version() string { return d.version }

// SetVersion sets the version written in the header.
func (d *Doc) SetVersion(v string) { d.version = v }

// Info returns the document information dictionary, which may be nil.
func (d *Doc) Info() reader.Dict { return d.info }

// SetInfo replaces one entry of the information dictionary. An empty value
// removes it.
func (d *Doc) SetInfo(key reader.Name, value string) {
	if value == "" {
		delete(d.info, key)
		return
	}
	if d.info == nil {
		d.info = reader.Dict{}
	}
	d.info[key] = reader.String(value)
}

// ClearInfo drops the whole information dictionary, which is what "remove the
// metadata" means.
func (d *Doc) ClearInfo() { d.info = nil }

// Rotation reports the rotation of the i'th page, counting from one.
func (d *Doc) Rotation(i int) (int, error) {
	if err := d.check(i); err != nil {
		return 0, err
	}
	return d.pages[i-1].rotate, nil
}

// check reports whether a page number is in range.
func (d *Doc) check(i int) error {
	if i < 1 || i > len(d.pages) {
		return fmt.Errorf("ops: page %d is out of range (the document has %d)", i, len(d.pages))
	}
	return nil
}
