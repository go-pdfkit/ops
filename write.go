package ops

import (
	"errors"
	"fmt"
	"maps"

	"github.com/go-pdfkit/reader"
)

// A destination map says where each source page ended up in the file being
// written, so that a link or a bookmark pointing at it can be pointed at the
// right place instead of at nothing — or, worse, at the source file's own page
// tree, which would drag every page of it along.
type destinations map[pageKey]reader.Ref

// A pageKey names one page of one source document.
type pageKey struct {
	src *reader.Document
	num int
}

// A builtPage is one page of the file being written: where it was borrowed
// from, the number it was given here, and its dictionary, which is still open
// for changes until it is put down.
type builtPage struct {
	src  *reader.Document
	num  int
	ref  reader.Ref
	dict reader.Dict
	// outlined says the page's text was written as paths: what text its
	// structure elements carry of their own is then not carried across.
	outlined bool
}

// Bytes writes the document out as a PDF file. Every borrowed page is copied
// out of the file it came from with the attributes it inherited written onto
// it, so pages from different documents keep their own geometry and resources.
func (d *Doc) Bytes() ([]byte, error) {
	if len(d.pages) == 0 {
		return nil, fmt.Errorf("ops: a document with no pages cannot be written")
	}
	w := reader.NewWriter(d.version)
	if d.packed {
		w = reader.NewPackedWriter(d.version)
	}
	d.setBudget(w)
	d.forms = map[string]reader.Ref{}
	d.packs = map[string]*reader.Stream{}
	defer func() { d.forms, d.packs = nil, nil }()
	var gerr error
	d.glyphless, gerr = newGlyphless(d.pages)
	defer func() { d.glyphless = nil }()
	if gerr != nil {
		return nil, gerr
	}
	if d.protect != nil {
		// Before anything is written: a file cannot be protected after the
		// fact, because the key is what everything in it is written through.
		w.Encrypt(*d.protect)
	}
	pagesRef := w.Reserve()

	// Pages are numbered first and written last: what goes on one of them may
	// need to name another, and a link cannot be written before its target has
	// a number.
	kept := newKeptAnnots()
	refs := make([]reader.Ref, len(d.pages))
	dicts := make([]reader.Dict, len(d.pages))
	where := destinations{}
	for i, p := range d.pages {
		refs[i] = w.Reserve()
		if p.src != nil {
			if _, ok := where[pageKey{p.src, p.number}]; !ok {
				where[pageKey{p.src, p.number}] = refs[i]
			}
		}
	}
	d.redactErr = nil
	defer d.beginOperation()()
	d.outliners, d.outlineRes, d.outlineSkipped, d.outlineEnd = nil, nil, 0, outlineTime{}
	for i, p := range d.pages {
		dicts[i] = d.buildPage(w, p, pagesRef, where, kept)
	}
	// ⛔⛔ BEFORE ANYTHING IS HANDED BACK. A page whose redaction could not be
	// applied has been built with its text still in it and the fill painted
	// over the top — a document that looks redacted. The caller gets the
	// failure instead of the file.
	if d.redactErr != nil {
		return nil, d.redactErr
	}

	// The catalogue is rebuilt before the pages are put down, not after: what
	// it carries across may have something to write onto a page — the number
	// under which a page's structure is filed — and a page that has already
	// been written cannot be added to.
	built := make([]builtPage, len(d.pages))
	for i, p := range d.pages {
		built[i] = builtPage{src: p.src, num: p.number, ref: refs[i], dict: dicts[i], outlined: p.outline}
	}
	// The widgets of any added fields go onto the page dictionaries before they
	// are put down, and their field objects are handed to the catalogue, which
	// is the only place that knows whether there is already a form to join.
	added := d.addedFields(w, refs, dicts)
	// The marks go on beside them, before the pages are put down: an annotation
	// is attached to a page dictionary, and a page already written cannot be
	// added to.
	d.addedMarks(w, dicts)
	d.addedNotes(w, dicts)
	d.addedFreeText(w, dicts)
	d.addedShapes(w, dicts)

	catalog := reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef}
	d.keepCatalogue(w, catalog, kept, built, added)

	kids := make(reader.Array, 0, len(d.pages))
	for i := range d.pages {
		w.Put(refs[i], dicts[i])
		kids = append(kids, refs[i])
	}
	w.Put(pagesRef, reader.Dict{
		"Type":  reader.Name("Pages"),
		"Kids":  kids,
		"Count": reader.Integer(len(kids)),
	})
	kept.write(w)
	if outlines := d.writeOutlines(w, where, refs); outlines != nil {
		catalog["Outlines"] = outlines
	}
	// ⛔ Page labels are written here rather than carried by keepCatalogue with
	// the other document keys, because a /PageLabels tree is keyed by page
	// INDEX: copied across a rebuild that reordered, removed or merged pages
	// it would leave every label on the wrong page. They are asked for per
	// page instead. Until this, every verb silently dropped them — a document
	// that was only stamped came back with its front matter renumbered.
	if labels := d.writePageLabels(w); labels != nil {
		catalog["PageLabels"] = labels
	}
	// ⛔ Optional content is CONSTRUCTED rather than carried with the other
	// document keys, for the same reason and a worse consequence. Measured
	// before this: a one-page drawing with a layer switched OFF, run through
	// `pdfops watermark`, came back with no /OCProperties at all — the content
	// still marked as belonging to a layer, the layer object still reachable
	// through the page's own resources, and NOTHING left saying which layer
	// was hidden. So the hidden layer showed. A drawing distributed with an
	// "internal pricing" layer turned off revealed it to any verb at all.
	if layers := d.writeLayers(w); layers != nil {
		catalog["OCProperties"] = layers
	}
	// What the catalogue could not carry across (an attachment the bounds
	// refused, a page-label tree whose work limit ran out) fails the write too:
	// the file would be missing it with nothing said.
	if d.redactErr != nil {
		return nil, d.redactErr
	}
	trailer := reader.Dict{"Root": w.Add(catalog)}
	if len(d.info) > 0 {
		trailer["Info"] = w.Add(d.info)
	}
	return w.Finish(trailer)
}

// buildPage assembles one page's dictionary without writing it.
func (d *Doc) buildPage(w *reader.Writer, p Page, parent reader.Ref, where destinations, kept *keptAnnots) reader.Dict {
	if p.blank || p.tiles != nil || p.picture != nil {
		return d.buildMadePage(w, p, parent)
	}
	return d.buildBorrowedPage(w, p, parent, where, kept)
}

// buildMadePage assembles a page this package built rather than borrowed.
func (d *Doc) buildMadePage(w *reader.Writer, p Page, parent reader.Ref) reader.Dict {
	area := [4]float64{0, 0, p.size[0], p.size[1]}
	page := reader.Dict{
		"Type":     reader.Name("Page"),
		"Parent":   parent,
		"MediaBox": boxArray(area),
	}
	if p.rotate != 0 {
		page["Rotate"] = reader.Integer(p.rotate)
	}
	content, resources := d.madeContent(w, p, area)
	if len(content) > 0 {
		page["Contents"] = w.Add(contentStream(content, nil))
		page["Resources"] = resources
	}
	if p.crop != nil {
		page["CropBox"] = box(p.crop)
	}
	return page
}

// pageKeys lists the entries of a source page that this package rebuilds
// rather than copies, or drops outright.
var rebuiltPageKeys = map[reader.Name]bool{
	"Parent": true, // the new tree decides who the parent is
	"Rotate": true, // this document decides which way up a page goes
	"Annots": true, // rebuilt so that links can be remapped
	"AA":     true, // a page's own actions run without anyone asking

	// A page's number in the structure tree's parent tree is handed out
	// afresh, because the pages are not the ones the source had. Keeping the
	// number a page had in a file it is no longer part of is worse than
	// dropping it: a reader would look the number up and be told, with every
	// confidence, about somebody else's page.
	"StructParents": true,
}

// sanitisedPageKeys are the entries of a page that only a sanitised file
// leaves behind. /AF names files travelling with the page — the PDF 2.0 way
// of attaching one — and is how an embedded file survives a catalogue this
// package rebuilt from nothing.
var sanitisedPageKeys = map[reader.Name]bool{"AF": true}

// buildBorrowedPage copies a page out of the file it came from.
func (d *Doc) buildBorrowedPage(w *reader.Writer, p Page, parent reader.Ref, where destinations, kept *keptAnnots) reader.Dict {
	src, _ := p.src.Page(p.number)

	// ⛔⛔ THE REWRITE IS WORKED OUT BEFORE THE COPY, AND THAT IS A SECURITY FIX
	// RATHER THAN A TIDYING. This used to copy every key of the source page —
	// `Contents` among them, which copies the stream OBJECT into the output —
	// and then overwrite copied["Contents"] with the rewritten stream. The
	// original object stayed in the file, referenced by nothing, holding every
	// word the redaction had just promised to remove. `grep secret out.pdf`
	// found it.
	//
	// ⛔ And no test could see it: the suite read the redacted text through
	// contentsOf and extract.Text, which follow the page's /Contents and so see
	// only the stream that replaced it. A promise about the BYTES of a file
	// cannot be checked by reading the document those bytes describe — see
	// TestNothingOfTheOldStreamSurvivesInTheFile.
	out, rewritten, err := d.rewrittenContent(p)
	if err != nil {
		// ⛔ RECORDED, AND THE WHOLE WRITE FAILS ON IT. A page whose redaction
		// could not be applied must not be written: the fill would be painted
		// over text that is still there, and the caller would be holding a
		// document that looks redacted. [Doc.Bytes] checks this before it
		// returns anything.
		if d.redactErr == nil {
			d.redactErr = err
		}
		rewritten = false
	}

	// ⛔⛔ THE SAME RULE AS THE CONTENT, FOR THE PICTURES. A redaction over an
	// image destroys the samples under it, which means writing the picture back
	// changed — and copying the page's /Resources wholesale would copy the
	// ORIGINAL picture into the file beside the blanked one, referenced by
	// nothing and holding exactly what the redaction promised to remove. That is
	// defect #74 one object along, so the replacement is worked out here, before
	// the copy, and /Resources is rebuilt rather than copied.
	//
	imgs, ierr := d.plannedImages(&p, p.redactions)
	if ierr != nil {
		// ⛔⛔ FAIL CLOSED. This used to be `imgs, _ :=`, on the ground that Redact
		// had run the same plan and told the caller. It had not, for good: the
		// reader's delivery ceiling is a budget the SECOND run can exhaust where
		// the first did not, and a plan that comes back empty is a redacted
		// picture written intact (14 of 289 sweep points of a 4 KB file, Redact
		// and Bytes both returning nil). A plan that cannot be recomputed fails
		// the write.
		d.redactErr = errors.Join(d.redactErr, ierr)
		imgs = nil
	}

	// The text of a page to be outlined is rewritten here, with its resources:
	// the fonts are not carried over, and a Type 3 glyph becomes a form that
	// has to be put in them. A failure is recorded like a redaction's, and for
	// the same reason: a page still holding its text is not what was asked for.
	d.outlineRes = nil
	if p.outline && err == nil {
		var oerr error
		out, d.outlineRes, oerr = d.outlinedPage(w, p, src)
		if oerr != nil {
			d.redactErr, rewritten = errors.Join(d.redactErr, oerr), false
			d.outlineRes = nil
		} else {
			rewritten = true
		}
	}

	copied := reader.Dict{}
	for k, v := range src {
		if rebuiltPageKeys[k] || (d.sanitize && sanitisedPageKeys[k]) {
			continue
		}
		if k == "Contents" && rewritten {
			continue // its replacement is added below; copying it would orphan it
		}
		if k == "Resources" && (len(imgs) > 0 || d.outlineRes != nil) {
			continue // rebuilt below, with the blanked pictures in place
		}
		copied[k] = w.Copy(p.src, v)
	}
	if len(imgs) > 0 || d.outlineRes != nil {
		copied["Resources"] = d.borrowedResources(w, p, src, imgs)
	}
	if rewritten {
		copied["Contents"] = w.Add(contentStream(out, nil))
	}
	copied["Type"] = reader.Name("Page")
	copied["Parent"] = parent
	if p.rotate != 0 {
		copied["Rotate"] = reader.Integer(p.rotate)
	}
	if p.media != nil {
		copied["MediaBox"] = box(p.media)
	}
	if p.crop != nil {
		copied["CropBox"] = box(p.crop)
	}
	ensureGeometry(copied)

	// The recolouring, the redaction and any text replacement have already been
	// applied above, before the copy, so that the stream they replace never
	// reaches the file. What follows is what this package draws ON TOP of the
	// page — and it comes after, because a stamp's own colour is the stamp's
	// business and recolouring the page's text must not reach it.
	extra, resources := d.borrowedExtras(w, p, src)
	if len(extra) > 0 {
		d.decorate(w, p, src, copied, extra, resources, imgs)
	}
	if annots := d.copyAnnots(w, p, src, where, kept); len(annots) > 0 {
		copied["Annots"] = annots
	}
	return copied
}

// borrowedExtras builds whatever this package draws on top of a borrowed
// page: the annotations it was asked to flatten, then the text stamped on it.
func (d *Doc) borrowedExtras(w *reader.Writer, p Page, src reader.Dict) ([]byte, reader.Dict) {
	var content []byte
	resources := reader.Dict{}
	if d.flatten {
		flat, res := d.flattenAnnots(w, p, src, d.takenNames(p, src, "XObject"))
		content = append(content, flat...)
		resources = mergeResources(resources, res)
	}
	// ⛔ The pictures come between the flattened annotations and the stamps,
	// and the order is the answer to three questions nobody asks until it is
	// wrong: a placed signature goes OVER the page it signs, OVER an
	// annotation that was flattened into it, and UNDER a watermark that is
	// meant to be over everything.
	if len(p.pictures) > 0 {
		pics, res := placedContent(w, p, d.takenNames(p, src, "XObject"))
		content = append(content, pics...)
		resources = mergeResources(resources, res)
	}
	if len(p.marks) > 0 {
		stamp, fonts, alpha := d.stampContent(p, d.sourceBox(p))
		content = append(content, stamp...)
		resources = mergeResources(resources, stampResources(fonts, alpha))
	}
	// The recognised words of a scan go over the marks, so that nothing drawn
	// by this package hides them from a viewer's search. They paint nothing.
	if len(p.invisible) > 0 && d.glyphless != nil {
		// ⛔ A name the page does not already have: a second pass over a page
		// that carries the first pass's words must not replace their font.
		name := freeResourceName(d.takenNames(p, src, "Font"), glyphlessName)
		content = append(content, d.glyphless.invisibleContent(p.invisible, name)...)
		resources = mergeResources(resources, reader.Dict{
			"Font": reader.Dict{name: d.glyphless.font(w)},
		})
	}
	// ⛔ THE REDACTION FILL IS LAST, OVER EVERYTHING, and it goes through here
	// rather than being appended to the page's own rewritten bytes. Two reasons,
	// both of which were a way to lose it: the page's content may end inside a
	// clipping path, which would clip the fill away without a trace, and it may
	// end having left a colour or a transform set. decorate wraps the page in a
	// save and a restore, so whatever is added here starts from a clean state.
	//
	// It is a MARKING, not the redaction: the text is already gone from the
	// stream by the time this is drawn. What it does is tell a reader that
	// something was taken out, which an emptied region otherwise cannot say.
	if len(p.redactions) > 0 {
		content = append(content, redactionFill(p.redactions)...)
	}
	return content, resources
}

// decorate adds generated content to a copy of a borrowed page. The page's own
// content is left exactly as it was, wrapped in a save and a restore so that
// whatever state it leaves behind cannot reach what comes after it.
func (d *Doc) decorate(w *reader.Writer, p Page, src, copied reader.Dict, extra []byte, resources reader.Dict, imgs []plannedImage) {
	before := w.Add(contentStream([]byte("q\n"), nil))
	after := w.Add(contentStream(append([]byte("Q\n"), extra...), nil))
	// ⛔ The page's content may ALREADY have been rewritten — by a
	// recolouring, which replaced Contents with one stream of its own. Taking
	// contentParts unconditionally, which is what the first draft did, threw
	// that away: a page both recoloured and watermarked came back in its
	// original colours, and nothing failed. What is here is used when it is
	// a rewritten stream and the source's parts otherwise.
	//
	// ⛔ A REDACTION REWRITES IT TOO, and leaving it out of this test would be
	// the same defect with a worse ending: a page both redacted and stamped
	// would come back with the redacted text still in it, and the fill drawn
	// over it would make the document look redacted. A recolouring that is
	// undone is a colour; a redaction that is undone is a leak.
	// ⛔ AND A TEXT REPLACEMENT IS THE THIRD. The list of conditions here has to
	// match the one rewrittenContent starts with, and the way this pair fails is
	// silent: a page whose text was replaced AND stamped would come back saying
	// what it said before. Three names in two places is two places to forget
	// one, which is why rewroteContent answers for both.
	var parts reader.Array
	if rewritten, ok := copied["Contents"].(reader.Ref); ok && p.rewroteContent() {
		parts = reader.Array{rewritten}
	} else {
		parts = contentParts(w, p.src, src)
	}
	list := append(reader.Array{before}, parts...)
	copied["Contents"] = append(list, after)

	// The resources are rebuilt as a dictionary of this file's own, because
	// the page may be sharing them with pages that are not being decorated.
	//
	// ⛔ THROUGH THE SAME FUNCTION THE PAGE ITSELF USES, so that a page both
	// redacted and stamped keeps its blanked pictures. Copying the source's
	// resources again here would have put the original picture back — the same
	// shape of defect as the content stream this function already guards, and
	// the undoing would have been silent.
	copied["Resources"] = mergeResources(d.borrowedResources(w, p, src, imgs), resources)
}

// borrowedResources is a page's resources as a dictionary of this file's own,
// with any picture whose samples a redaction destroyed written in place of the
// original.
//
// ⛔ The originals are NOT copied: a blanked picture beside the picture it
// replaced, with nothing pointing at the original, is a file that still holds
// what the redaction removed. That is how defect #74 read, one object along.
func (d *Doc) borrowedResources(w *reader.Writer, p Page, src reader.Dict, imgs []plannedImage) reader.Dict {
	if p.outline && d.outlineRes != nil {
		// Already rebuilt, without its fonts. A copy: pages that share one outlined
		// content stream share this dictionary, and what a stamp adds to one page's
		// resources must not land on the others.
		return maps.Clone(d.outlineRes)
	}
	out := reader.Dict{}
	res, ok := p.src.GetDict(src, "Resources")
	if !ok {
		return out
	}
	blanked := map[reader.Name]plannedImage{}
	for _, im := range imgs {
		blanked[im.name] = im
	}
	// ⛔ Read once, and tested in the SAME condition as the rest: an /XObject
	// entry that is not a dictionary is one extract found no pictures in, so
	// `blanked` would be empty and the entry copied — a branch of its own for it
	// would be an arm no test could reach.
	xo, hasXObjects := p.src.GetDict(res, "XObject")
	for k, v := range res {
		if k != "XObject" || len(blanked) == 0 || !hasXObjects {
			out[k] = w.Copy(p.src, v)
			continue
		}
		rebuilt := reader.Dict{}
		for name, entry := range xo {
			im, found := blanked[name]
			if !found {
				rebuilt[name] = w.Copy(p.src, entry)
				continue
			}
			rebuilt[name] = w.Add(blankedStream(im))
		}
		out[k] = rebuilt
	}
	return out
}

// blankedStream is a picture's dictionary with its destroyed samples, written
// as this file's own object.
//
// ⛔ Its own dictionary, with the filters DROPPED. The samples here are the
// ones the reader unfiltered, so a /Filter or a /DecodeParms carried over from
// the original would tell the next reader to undo a compression that is no
// longer there. contentStream deflates what it is given and says so.
func blankedStream(im plannedImage) *reader.Stream {
	dict := reader.Dict{}
	for k, v := range im.dict {
		switch k {
		case "Filter", "DecodeParms", "DP", "F", "Length":
			continue
		}
		dict[k] = v
	}
	dict["Type"] = reader.Name("XObject")
	dict["Subtype"] = reader.Name("Image")
	return contentStream(im.data, dict)
}

// contentParts returns a page's content streams as references in the file
// being written, whatever shape the source kept them in — a stream, an array
// of streams, or a reference to such an array, which producers do write.
func contentParts(w *reader.Writer, src *reader.Document, page reader.Dict) reader.Array {
	entry := page.Get("Contents")
	resolved := resolve(src, entry)
	if arr, ok := reader.ToArray(resolved); ok {
		out := make(reader.Array, 0, len(arr))
		for _, e := range arr {
			out = append(out, w.Copy(src, e))
		}
		return out
	}
	if _, ok := reader.ToStream(resolved); ok {
		return reader.Array{w.Copy(src, entry)}
	}
	return nil
}

// ensureGeometry gives a page a media box when neither it nor its ancestors
// had one. A page with no paper size is not a page any viewer can show, and A4
// is the least surprising thing to assume.
func ensureGeometry(page reader.Dict) {
	if page.Get("MediaBox").Kind() != reader.KindNull {
		return
	}
	page["MediaBox"] = box([]float64{0, 0, 595.276, 841.89})
}

// box renders four numbers as a PDF rectangle.
func box(v []float64) reader.Array {
	return reader.Array{reader.Real(v[0]), reader.Real(v[1]), reader.Real(v[2]), reader.Real(v[3])}
}
