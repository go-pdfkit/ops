package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/go-pdfkit/reader"
)

// runFonts lists the fonts a document's pages use: what poppler's pdffonts
// prints, from the parser this tool already depends on, so that a machine
// without poppler can answer "which fonts is this file made of".
//
//	pdfops fonts [-f <page>] [-l <page>] [-json | -set] <in.pdf | directory> …
//
// The columns and their names are those of poppler's pdffonts(1), the oracle
// of the test. A font is found in the page's /Resources /Font, and the same entry of every form XObject, tiling pattern, annotation
// appearance and Type 3 glyph procedure that page draws, and of the /Font
// entry of an ExtGState. A font that no page reaches is in the file and in
// nobody's document, and this does not list it, as pdffonts does not; the old
// byte scanner this replaces listed it, which is why -set can differ from it
// on a file with unused fonts.
func runFonts(c *context, args []string) error {
	fs := flags("fonts")
	first := fs.Int("f", 1, "the first page to examine")
	last := fs.Int("l", 0, "the last page to examine (0 is the last page of the file)")
	asJSON := fs.Bool("json", false, "write JSON, with the pages each font is used on")
	asSet := fs.Bool("set", false, "one line per file: <name>\\tP<pages>\\t<sorted font names, subset tag stripped>")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return fmt.Errorf("expected <in.pdf | directory> …")
	}
	if *asJSON && *asSet {
		return fmt.Errorf("-json and -set are two different outputs")
	}
	files := expandPDFs(fs.Args())
	failed := 0
	var docs []jsonFonts
	for i, path := range files {
		fonts, pages, err := c.fontsOf(path, *first, *last)
		switch {
		case err != nil && *asSet:
			// The scanner this replaces wrote the failure in the line's own
			// shape, so a log that mixes both stays one table.
			fmt.Fprintf(c.out, "%s\tERR %s\n", escapeText(strings.TrimSuffix(filepath.Base(path), ".pdf")), escapeText(err.Error()))
			failed++
		case err != nil:
			fmt.Fprintf(c.errOut, "pdfops fonts: %s: %s\n", escapeText(path), escapeText(err.Error()))
			failed++
		case *asSet:
			fmt.Fprintf(c.out, "%s\tP%d\t%s\n", escapeText(strings.TrimSuffix(filepath.Base(path), ".pdf")), pages, strings.Join(fontNames(fonts), " "))
		case *asJSON:
			docs = append(docs, jsonFonts{File: escapeText(path), Pages: pages, Fonts: fonts})
		default:
			if len(files) > 1 {
				if i > 0 {
					fmt.Fprintln(c.out)
				}
				fmt.Fprintf(c.out, "==> %s <==\n", escapeText(path))
			}
			writeFontTable(c, fonts)
		}
	}
	if *asJSON {
		if docs == nil {
			docs = []jsonFonts{}
		}
		enc := json.NewEncoder(c.out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(docs); err != nil {
			return err
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d files could not be read", failed, len(files))
	}
	return nil
}

// expandPDFs turns a directory argument into the *.pdf files in it, sorted;
// anything else is kept as given.
func expandPDFs(args []string) []string {
	var out []string
	for _, a := range args {
		if st, err := os.Stat(a); err == nil && st.IsDir() {
			m, _ := filepath.Glob(filepath.Join(a, "*.pdf"))
			sort.Strings(m)
			out = append(out, m...)
			continue
		}
		out = append(out, a)
	}
	return out
}

// escapeText makes a name from the file safe to print: every byte that is not
// printable text (a control byte, DEL, a C1 control, a bidi override, a byte
// that is not UTF-8) becomes \xNN or \uNNNN. A PDF name carries any byte
// through #xx, so unescaped it writes escape sequences to the reader's
// terminal and forges rows, columns and lines. One helper, every text output.
// The backslash is escaped too (\\), so that the encoding is injective: a name
// that spells \x20 is not the name that holds a space.
func escapeText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == utf8.RuneError && n == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case unicode.IsPrint(r):
			b.WriteString(s[i : i+n])
		case r < 0x80:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r <= 0xffff:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			fmt.Fprintf(&b, `\U%08x`, r)
		}
		i += n
	}
	return b.String()
}

// A jsonFonts is the -json answer for one file.
type jsonFonts struct {
	File  string      `json:"file"`
	Pages int         `json:"pages"`
	Fonts []fontEntry `json:"fonts"`
}

// A fontEntry is one row of pdffonts' table, and the pages that use it.
type fontEntry struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Encoding string `json:"encoding"`
	Emb      bool   `json:"emb"`
	Sub      bool   `json:"sub"`
	Uni      bool   `json:"uni"`
	// Num and Gen are the font dictionary's object number and generation; a
	// font written inline in a resource dictionary has none, and says so.
	Num    int   `json:"object"`
	Gen    int   `json:"generation"`
	Inline bool  `json:"inline,omitempty"`
	Pages  []int `json:"used_on_pages"`

	// names are every /BaseFont the font names, for -set.
	names []string
}

func (c *context) fontsOf(path string, first, last int) ([]fontEntry, int, error) {
	doc, err := c.read(path)
	if err != nil {
		return nil, 0, err
	}
	n := doc.PageCount()
	fonts, err := walkFonts(doc, first, last)
	return fonts, n, err
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// writeFontTable prints pdffonts' table, column for column: the widths are
// the ones poppler's printf uses, so the output can be compared as text.
func writeFontTable(c *context, fonts []fontEntry) {
	fmt.Fprintln(c.out, "name                                 type              encoding         emb sub uni object ID")
	fmt.Fprintln(c.out, "------------------------------------ ----------------- ---------------- --- --- --- ---------")
	for _, f := range fonts {
		id := fmt.Sprintf("%6d %2d", f.Num, f.Gen)
		if f.Inline {
			id = "[none]" // poppler prints no object for a font written in place
		}
		fmt.Fprintf(c.out, "%-36s %-17s %-16s %-3s %-3s %-3s %s\n",
			f.Name, f.Type, f.Encoding, yesNo(f.Emb), yesNo(f.Sub), yesNo(f.Uni), id)
	}
}

// fontNames is the -set payload: every BaseFont, the six-capitals-and-plus
// subset tag stripped the way the scanner stripped it (a plus at index 6),
// sorted and unique.
func fontNames(fonts []fontEntry) []string {
	set := map[string]bool{}
	for _, f := range fonts {
		for _, n := range f.names {
			if i := strings.IndexByte(n, '+'); i == 6 {
				n = n[7:]
			}
			// A space would split the name inside the -set line.
			set[strings.ReplaceAll(showText(n), " ", `\x20`)] = true
		}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// The bounds on one walk. ⛔ A PDF is a graph a hostile author draws: a form
// that draws itself, a thousand forms each drawing the next two, a Type 3
// font whose glyph procedures use it. A visited set per page stops the cycles
// and the diamonds; these stop what a visited set cannot, which is depth, and
// a file that is simply enormous.
const (
	maxFontDepth = 32        // nested forms / patterns / Type 3 resources
	maxFontSteps = 4_000_000 // dictionary entries, array elements and objects read, over the whole file
	maxFontRows  = 100_000   // distinct fonts listed

	// maxFontPageRefs bounds the page numbers kept over all rows: 1M is 8 MB,
	// and a document of 1000 pages that uses 1000 fonts on each is the limit.
	maxFontPageRefs = 1_000_000

	// maxNameBytes is the longest name the walk keeps. ISO 32000 Annex C
	// (implementation limits) gives 127 as the longest name; PDF is not
	// obliged to honour it, so a longer name is cut to that and ends in
	// a cut tag, visibly, rather than refused: one odd font must not hide
	// the others. The tag is cutSep and the first 16 bytes (32 hex digits, 128 bits) of
	// the SHA-256 of the FULL name, so two names that share their prefix stay
	// two names. It prints as \cut:<hex>, which no escaped name can spell
	// (escapeText turns every backslash into two, and every name that merely
	// looks like a tag is tagged again).
	maxNameBytes = 127
	cutSep       = "\x00cut:"
	cutHex       = 32
	cutTag       = len(cutSep) + cutHex

	// maxFontTextBytes bounds the name bytes read over the whole walk and
	// maxFontOutBytes the bytes the rows keep, which is the output: rows x
	// name length, whereas maxFontRows and the step budget each bound one factor.
	// -set and the table write at most 4 x maxFontOutBytes (\xNN), JSON twice that.
	maxEscapes       = 100_000 // distinct escaped names remembered
	maxFontTextBytes = 256 << 20
	maxFontOutBytes  = 16 << 20
)

type fontWalker struct {
	doc    *reader.Document
	rows   []*fontEntry
	byRef  map[reader.Ref]*fontEntry
	inline map[string]*fontEntry
	lists  map[reader.Ref][]reader.Object // shared /Font dictionaries, by reference
	pages  map[reader.Ref][]*fontEntry    // rows used by a shared page /Resources, by reference

	annotArrays map[reader.Ref][]*fontEntry // rows used by a shared /Annots array
	annotOne    map[reader.Ref][]*fontEntry // rows used by one annotation

	touched    []*fontEntry // rows met while a shared page /Resources is walked
	touchedSet map[*fontEntry]bool
	seen       map[reader.Ref]bool // forms, patterns and Type 3 fonts entered on this page
	page       int
	steps      int
	read       int               // name bytes read
	out        int               // name bytes the rows keep
	escaped    map[string]string // show: one escape per distinct kept name
	refs       int               // page numbers kept in the rows, in total
	err        error
}

// walkFonts lists the fonts the pages first..last use, in the order they are
// met (page by page, and within a dictionary by object number).
func walkFonts(doc *reader.Document, first, last int) ([]fontEntry, error) {
	n := doc.PageCount()
	if first < 1 {
		first = 1
	}
	if last < 1 || last > n {
		last = n
	}
	w := &fontWalker{doc: doc, byRef: map[reader.Ref]*fontEntry{}, inline: map[string]*fontEntry{}, lists: map[reader.Ref][]reader.Object{},
		pages: map[reader.Ref][]*fontEntry{}, annotArrays: map[reader.Ref][]*fontEntry{}, annotOne: map[reader.Ref][]*fontEntry{},
		escaped: map[string]string{}}
	defer doc.HoldOperation()() // the pages are one operation, bounded together
	repaired := doc.Repaired()
	for p := first; p <= last && w.err == nil; p++ {
		// Reading an object can make the reader repair the file, which rebuilds
		// the page list: page p may then be gone (an error here), or still be
		// there but hold something else (caught after the loop). Either way the
		// pages already listed are no longer the file's answer, so the verb fails.
		pg, err := doc.Page(p)
		if err != nil {
			w.err = fmt.Errorf("page %d can no longer be read (the file was repaired while it was walked): %w", p, err)
			break
		}
		w.page = p
		w.seen = map[reader.Ref]bool{}
		w.pageResources(pg.Get("Resources"))
		w.annotations(pg)
	}
	if w.err == nil && doc.Repaired() != repaired {
		w.err = errors.New("the file was repaired while it was walked: the pages listed so far are not the repaired file's; run it again")
	}
	out := make([]fontEntry, len(w.rows))
	for i, r := range w.rows {
		out[i] = *r
	}
	return out, w.err
}

// pageResources walks a page's resources. Pages that share one resource
// dictionary by reference (the usual case) draw on the same fonts: the first
// walks it, collecting the rows it touched, and the others only pay for them.
func (w *fontWalker) pageResources(o reader.Object) {
	if ref, isRef := o.(reader.Ref); isRef {
		w.memoized(w.pages, ref, func() { w.resources(w.dict(o), 0) })
		return
	}
	w.resources(w.dict(o), 0)
}

// memoized runs walk, which lists the fonts of the object ref names, once per
// reference: the rows it touches are kept in memo, and a later use of the
// object replays them (each one charged) instead of walking again. The walk
// starts from a clean per-page set of entered forms, so that what it finds
// does not depend on what the page met before it.
func (w *fontWalker) memoized(memo map[reader.Ref][]*fontEntry, ref reader.Ref, walk func()) {
	if rows, ok := memo[ref]; ok {
		if !w.charge(len(rows)) {
			return
		}
		for _, e := range rows {
			if !w.addPage(e) {
				return
			}
		}
		return
	}
	outer, outerSet, seen := w.touched, w.touchedSet, w.seen
	w.touched, w.touchedSet, w.seen = []*fontEntry{}, map[*fontEntry]bool{}, map[reader.Ref]bool{}
	walk()
	mine := w.touched
	w.touched, w.touchedSet, w.seen = outer, outerSet, seen
	if w.err == nil {
		memo[ref] = mine
	}
	for _, e := range mine {
		if outer != nil && !outerSet[e] {
			outerSet[e] = true
			w.touched = append(w.touched, e)
		}
	}
}

// obj resolves an entry to a direct object; whatever cannot be resolved is
// Null. A reference resolved is a step of the budget: no object is read for free.
func (w *fontWalker) obj(o reader.Object) reader.Object {
	if _, isRef := o.(reader.Ref); isRef && !w.charge(1) {
		return reader.Null{}
	}
	// Resolve answers Null itself for a nil object, an absent entry and a
	// reference to nothing, and a non-nil object whenever it answers no error.
	r, err := w.doc.Resolve(o)
	if err != nil {
		return reader.Null{}
	}
	return r
}

// dict resolves to a dictionary, taking a stream's dictionary too; nil if it is neither.
func (w *fontWalker) dict(o reader.Object) reader.Dict {
	switch v := w.obj(o).(type) {
	case reader.Dict:
		return v
	case *reader.Stream:
		return v.Dict
	}
	return nil
}

// name reads a name entry, cut to maxNameBytes by keep.
// TestNoReaderValueBecomesTextOutsideKeep holds, by the type of every
// expression in the functions of fonts.go (and of nothing else: other files
// of the package read names for other verbs), that an expression of type
// reader.Name or reader.String (or one holding them) occurs only in nameTrim,
// keys and sortedKeys, as a map index, as a constant, or as the operand of a
// range; that no reader value is boxed into an interface of another package
// by an argument, assignment, return or literal; that a reader value is an
// argument only of a builtin, a function declared in fonts.go, a walker or
// reader method, or a reader function; and that String is not called on one.
// It does not hold the functions it exempts, nor a name that reaches the
// output without a reader type.
func (w *fontWalker) name(o reader.Object) string {
	return w.nameTrim(o, "")
}

// nameTrim reads a name entry, takes suffix off its end and then cuts it with
// keep: every string the walk shows passes through keep LAST, so a tag in a
// name is never read as the tag keep writes.
func (w *fontWalker) nameTrim(o reader.Object, suffix string) string {
	n, _ := w.obj(o).(reader.Name) // not a name: the empty one
	return w.keep(strings.TrimSuffix(string(n), suffix))
}

// isCut says that s ends in a cut tag.
func isCut(s string) bool {
	tail := s[max(0, len(s)-cutTag):]
	if len(tail) != cutTag || !strings.HasPrefix(tail, cutSep) {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(tail, cutSep))
	return err == nil
}

// keep cuts a name to maxNameBytes and ends it in the cut tag, and charges the
// bytes read: all of them, since the tag hashes the full name. A name that
// merely looks like a tag is tagged too. The one edit the walk makes to a name,
// the "Encoding" suffix, is made BEFORE keep, in nameTrim;
// TestAForgedTagInTheEncodingColumnIsRetagged feeds it the forged inputs.
// Nothing gates that no other edit follows keep.
func (w *fontWalker) keep(s string) string {
	read := len(s)
	if len(s) > maxNameBytes || isCut(s) {
		tag := tagOf(s)
		if len(s) > maxNameBytes-cutTag {
			s = s[:maxNameBytes-cutTag]
		}
		s += cutSep + tag
	}
	if w.read += read; w.read > maxFontTextBytes && w.err == nil {
		w.err = fmt.Errorf("more than %d bytes of names read: giving up", maxFontTextBytes)
	}
	return s
}

// tagOf is the hex of the first bytes of the SHA-256 of s, hashed in blocks so
// that a name of any length is not copied.
func tagOf(s string) string {
	h := sha256.New()
	var buf [4096]byte
	for len(s) > 0 {
		n := copy(buf[:], s)
		h.Write(buf[:n])
		s = s[n:]
	}
	return hex.EncodeToString(h.Sum(nil)[:cutHex/2])
}

// showText escapes a kept name for printing: a cut tag prints as \cut:<hex>.
func showText(s string) string {
	if isCut(s) {
		return escapeText(s[:len(s)-cutTag]) + `\cut:` + s[len(s)-cutHex:]
	}
	return escapeText(s)
}

// show escapes a kept name for printing, once per distinct name (the name is
// at most maxNameBytes, so the memo is bounded by the rows that keep it).
func (w *fontWalker) show(s string) string {
	if e, ok := w.escaped[s]; ok {
		return e
	}
	e := showText(s)
	if len(w.escaped) < maxEscapes {
		w.escaped[s] = e
	}
	return e
}

// own charges the bytes a new row keeps: its name, its encoding and the
// names -set prints. A row over the budget is refused, which fails the verb.
func (w *fontWalker) own(e *fontEntry) bool {
	n := len(e.Name) + len(e.Encoding)
	for _, s := range e.names {
		n += 4 * len(s)
	}
	if w.out += n; w.out > maxFontOutBytes {
		w.err = fmt.Errorf("more than %d bytes of font names to list: giving up", maxFontOutBytes)
		return false
	}
	return true
}

// sortedKeys orders a dictionary's entries by the object they point at, then
// by key: a dictionary has no order, and the writer's is the best proxy for
// the one pdffonts shows.
func sortedKeys(d reader.Dict) []reader.Name {
	keys := make([]reader.Name, 0, len(d))
	for k := range d {
		keys = append(keys, k)
	}
	num := func(k reader.Name) int {
		if r, ok := d[k].(reader.Ref); ok {
			return r.Num
		}
		return -1
	}
	sort.Slice(keys, func(i, j int) bool {
		if a, b := num(keys[i]), num(keys[j]); a != b {
			return a < b
		}
		return keys[i] < keys[j]
	})
	return keys
}

// resources lists the fonts of one resource dictionary and follows it into
// everything it draws that has resources of its own.
func (w *fontWalker) resources(res reader.Dict, depth int) {
	if res == nil || w.err != nil {
		return
	}
	if depth > maxFontDepth {
		w.err = fmt.Errorf("resources nested more than %d deep: giving up", maxFontDepth)
		return
	}
	if !w.charge(1) {
		return
	}
	for _, f := range w.fontList(res.Get("Font")) {
		w.font(f, depth)
	}
	xo := w.dict(res.Get("XObject"))
	for _, k := range w.keys(xo) {
		if s, ok := w.obj(xo[k]).(*reader.Stream); ok && w.enter(xo[k]) && w.name(s.Dict.Get("Subtype")) == "Form" {
			w.resources(w.dict(s.Dict.Get("Resources")), depth+1)
		}
	}
	pat := w.dict(res.Get("Pattern"))
	for _, k := range w.keys(pat) {
		if s, ok := w.obj(pat[k]).(*reader.Stream); ok && w.enter(pat[k]) {
			w.resources(w.dict(s.Dict.Get("Resources")), depth+1)
		}
	}
	gs := w.dict(res.Get("ExtGState"))
	for _, k := range w.keys(gs) {
		if arr, ok := w.obj(w.dict(gs[k]).Get("Font")).(reader.Array); ok && len(arr) > 0 {
			w.font(arr[0], depth)
		}
	}
}

// keys is the only way the walk ranges over a dictionary: its entries are
// charged to the step budget, and a spent budget yields none.
func (w *fontWalker) keys(d reader.Dict) []reader.Name {
	if !w.charge(len(d)) {
		return nil
	}
	return sortedKeys(d)
}

// elems is the only way the walk ranges over an array, charged like keys.
func (w *fontWalker) elems(a reader.Array) reader.Array {
	if !w.charge(len(a)) {
		return nil
	}
	return a
}

// charge spends n of the step budget, one per resource dictionary and one per
// entry visited in it, and refuses when it is spent.
func (w *fontWalker) charge(n int) bool {
	if w.err != nil {
		return false
	}
	if w.steps += n; w.steps > maxFontSteps {
		w.err = fmt.Errorf("more than %d resource entries: giving up", maxFontSteps)
		return false
	}
	return true
}

// fontList is the distinct fonts a /Font entry names, in the order its keys
// sort. A /Font dictionary shared by reference between pages is read once and
// kept: a page that uses it pays for its distinct fonts, not for its keys.
func (w *fontWalker) fontList(o reader.Object) []reader.Object {
	ref, isRef := o.(reader.Ref)
	if isRef {
		if l, ok := w.lists[ref]; ok {
			if !w.charge(len(l)) {
				return nil
			}
			return l
		}
	}
	fonts := w.dict(o)
	var list []reader.Object
	dup := map[reader.Ref]bool{}
	for _, k := range w.keys(fonts) {
		if r, ok := fonts[k].(reader.Ref); ok {
			if dup[r] {
				continue
			}
			dup[r] = true
		}
		list = append(list, fonts[k])
	}
	if isRef {
		w.lists[ref] = list
	}
	return list
}

// enter marks a referenced object as visited on this page and says whether it
// was new. A direct (inline) object cannot be shared, so it is always new.
func (w *fontWalker) enter(o reader.Object) bool {
	r, ok := o.(reader.Ref)
	if !ok {
		return true
	}
	if w.seen[r] {
		return false
	}
	w.seen[r] = true
	return true
}

// annotations follows the appearance streams of a page's annotations.
// The array and each annotation are read once per reference, whatever the
// number of pages that share them.
func (w *fontWalker) annotations(pg reader.Dict) {
	o := pg.Get("Annots")
	if ref, ok := o.(reader.Ref); ok {
		w.memoized(w.annotArrays, ref, func() { w.annotationList(o) })
		return
	}
	w.annotationList(o)
}

func (w *fontWalker) annotationList(o reader.Object) {
	// Anything but an array ranges as nothing.
	annots, _ := w.obj(o).(reader.Array)
	for _, a := range w.elems(annots) {
		if ref, ok := a.(reader.Ref); ok {
			w.memoized(w.annotOne, ref, func() { w.annotation(a) })
			continue
		}
		w.annotation(a)
	}
}

func (w *fontWalker) annotation(a reader.Object) {
	n := w.dict(w.dict(a).Get("AP")).Get("N")
	switch v := w.obj(n).(type) {
	case *reader.Stream:
		if w.enter(n) {
			w.resources(w.dict(v.Dict.Get("Resources")), 1)
		}
	case reader.Dict: // one stream per appearance state
		for _, k := range w.keys(v) {
			if s, ok := w.obj(v[k]).(*reader.Stream); ok && w.enter(v[k]) {
				w.resources(w.dict(s.Dict.Get("Resources")), 1)
			}
		}
	}
}

// font records one font dictionary as used on the current page.
func (w *fontWalker) font(o reader.Object, depth int) {
	fd := w.dict(o)
	if fd == nil || w.err != nil {
		return
	}
	ref, isRef := o.(reader.Ref)
	var e *fontEntry
	if isRef {
		e = w.byRef[ref]
	}
	if e == nil {
		d := w.describe(fd)
		if isRef {
			d.Num, d.Gen = ref.Num, ref.Gen
		} else {
			d.Inline = true
			// No reference to tell two apart: equal columns are one font.
			e = w.inline[fmt.Sprintf("%s|%s|%s|%t|%t|%t", d.Name, d.Type, d.Encoding, d.Emb, d.Sub, d.Uni)]
		}
		if e == nil {
			if len(w.rows) >= maxFontRows {
				w.err = fmt.Errorf("more than %d fonts: giving up", maxFontRows)
				return
			}
			if !w.own(&d) {
				return
			}
			e = &d
			if isRef {
				w.byRef[ref] = e
			} else {
				w.inline[fmt.Sprintf("%s|%s|%s|%t|%t|%t", d.Name, d.Type, d.Encoding, d.Emb, d.Sub, d.Uni)] = e
			}
			w.rows = append(w.rows, e)
		}
	}
	if !w.addPage(e) {
		return
	}
	// A Type 3 glyph procedure draws with the font's own /Resources. poppler's pdffonts
	// does not descend into them; this walk does, by design of the brief.
	if w.name(fd.Get("Subtype")) == "Type3" && w.enter(o) {
		w.resources(w.dict(fd.Get("Resources")), depth+1)
	}
}

// addPage records the current page in a row, once, and remembers the row as
// used by the page's resources when they are being collected. It says whether
// the walk may go on.
func (w *fontWalker) addPage(e *fontEntry) bool {
	if w.touched != nil && !w.touchedSet[e] {
		w.touchedSet[e] = true
		w.touched = append(w.touched, e)
	}
	if n := len(e.Pages); n == 0 || e.Pages[n-1] != w.page {
		// Every row keeps the pages it is used on, so the rows hold fonts x
		// pages numbers: bounded in TOTAL, since maxFontRows and the step
		// budget each bound only one factor.
		if w.refs >= maxFontPageRefs {
			w.err = fmt.Errorf("more than %d (font, page) pairs: giving up", maxFontPageRefs)
			return false
		}
		w.refs++
		e.Pages = append(e.Pages, w.page)
	}
	return true
}

// describe reads the columns of one font dictionary.
func (w *fontWalker) describe(fd reader.Dict) fontEntry {
	sub := w.name(fd.Get("Subtype"))
	base := w.name(fd.Get("BaseFont"))
	names := []string{}
	if base != "" {
		names = append(names, base)
	} else if sub == "Type3" {
		base = w.name(fd.Get("Name")) // a Type 3 font has no BaseFont
	}
	var desc reader.Dict
	e := fontEntry{Pages: []int{}}
	switch sub {
	case "Type0":
		var d0 reader.Dict
		if arr, ok := w.obj(fd.Get("DescendantFonts")).(reader.Array); ok && len(arr) > 0 {
			d0 = w.dict(arr[0])
		}
		desc = w.dict(d0.Get("FontDescriptor"))
		if b := w.name(d0.Get("BaseFont")); b != "" {
			names = append(names, b)
			if base == "" {
				base = b
			}
		}
		switch w.name(d0.Get("Subtype")) {
		case "CIDFontType0":
			e.Type = "CID Type 0"
		case "CIDFontType2":
			e.Type = "CID TrueType"
		default:
			e.Type = "unknown"
		}
		e.Encoding = "Custom"
		switch w.obj(fd.Get("Encoding")).(type) {
		case reader.Name:
			e.Encoding = w.name(fd.Get("Encoding"))
		case *reader.Stream:
			// an embedded CMap is "Custom" whatever it calls itself
		}
	default:
		desc = w.dict(fd.Get("FontDescriptor"))
		switch sub {
		case "Type1", "MMType1":
			e.Type = "Type 1"
		case "TrueType":
			e.Type = "TrueType"
		case "Type3":
			e.Type = "Type 3"
		default:
			e.Type = "unknown"
		}
		e.Encoding = w.encoding(fd.Get("Encoding"))
		if sub == "Type3" && e.Encoding == "Builtin" {
			e.Encoding = "Custom"
		}
	}
	e.Emb = sub == "Type3"
	for i, f := range [3]reader.Object{desc.Get("FontFile"), desc.Get("FontFile2"), desc.Get("FontFile3")} {
		s, ok := w.obj(f).(*reader.Stream)
		if !ok {
			continue
		}
		e.Emb = true
		if i != 2 { // only FontFile3 names its program's kind
			continue
		}
		switch w.name(s.Dict.Get("Subtype")) {
		case "Type1C":
			if e.Type == "Type 1" {
				e.Type = "Type 1C"
			}
		case "CIDFontType0C":
			if e.Type == "CID Type 0" {
				e.Type = "CID Type 0C"
			}
		case "OpenType":
			switch e.Type {
			case "Type 1":
				e.Type = "Type 1C (OT)"
			case "TrueType":
				e.Type = "TrueType (OT)"
			case "CID Type 0":
				e.Type = "CID Type 0C (OT)"
			case "CID TrueType":
				e.Type = "CID TrueType (OT)"
			}
		}
	}
	if base == "" {
		e.Name = "[none]"
	} else {
		e.Name = w.show(base)
	}
	e.Encoding = w.show(e.Encoding)
	// poppler falls back to StandardEncoding for a Type 1 font that brings
	// no program and names no encoding.
	if e.Encoding == "Builtin" && e.Emb && sub == "TrueType" {
		e.Encoding = "WinAnsi" // the default for a TrueType font that names none
	}
	if e.Encoding == "Builtin" && !e.Emb && sub != "Type3" && sub != "Type0" {
		e.Encoding = "Standard"
		if base == "Symbol" || base == "ZapfDingbats" {
			e.Encoding = base
		}
	}
	e.Sub = hasSubsetTag(base)
	_, e.Uni = w.obj(fd.Get("ToUnicode")).(*reader.Stream)
	e.names = names
	return e
}

// encoding names an 8-bit font's encoding the way pdffonts does: the
// predefined one without its "Encoding" suffix, Custom when the font changes
// glyphs with /Differences, Builtin when the font file's own is used.
func (w *fontWalker) encoding(o reader.Object) string {
	switch enc := w.obj(o).(type) {
	case reader.Name:
		return w.nameTrim(o, "Encoding")
	case reader.Dict:
		if arr, ok := w.obj(enc.Get("Differences")).(reader.Array); ok && len(arr) > 0 {
			return "Custom"
		}
		if b := w.nameTrim(enc.Get("BaseEncoding"), "Encoding"); b != "" {
			return b
		}
	}
	return "Builtin"
}

// hasSubsetTag reports the subset tag: six capital letters and a plus sign.
func hasSubsetTag(n string) bool {
	if len(n) < 7 || n[6] != '+' {
		return false
	}
	for i := 0; i < 6; i++ {
		if n[i] < 'A' || n[i] > 'Z' {
			return false
		}
	}
	return true
}
