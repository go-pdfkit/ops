package ops

// Round-16 tests: a file that is small and shaped to repeat the same decoded
// content (or the same shared object) on every page must not make ops allocate
// more than a stated multiple of the file, whichever verb is run on it and
// whether or not the verb refuses in the end.
//
// THE BOUND. The reader refuses to DELIVER more decoded content than
// 32*len(file)+8 MiB over the life of a Document (reader.deliveryCeiling; a memo
// hit counts, which is what makes the bound hold whatever the shape of the
// pages). A delivery is not free for the caller: decoding it, parsing it,
// writing it back and deflating it again costs a measured 3x to 9x its size
// (about 9x for RecolourText on an array /Contents, the worst seen). The bound is
// therefore twelve times the ceiling, 384*n + 96 MiB: a few hundred MB for a
// megabyte of file, and a hundred MB for the 40 KB file that used to make 30 GB.

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
	"testing"
)

// r16Bound is what ops may allocate for a file of n bytes: twelve deliveries
// ceilings (see the comment above).
func r16Bound(n int) int64 { return 12 * (32*int64(n) + 8<<20) }

func r16Deflate(b []byte) []byte {
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	zw.Write(b)
	zw.Close()
	return z.Bytes()
}

// r16Gen: n pages; objects 5.. are the given decoded streams (deflated); extra
// objects appended verbatim; page(i) gives each page's extra entries; pagesExtra
// goes on the /Pages node.
func r16Gen(n int, streams [][]byte, extraObjs, pagesExtra string, page func(i int) string) []byte {
	var f bytes.Buffer
	f.WriteString("%PDF-1.7\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n")
	fmt.Fprintf(&f, "2 0 obj<</Type/Pages/Count %d/MediaBox[0 0 9 9]%s/Kids[", n, pagesExtra)
	for i := 0; i < n; i++ {
		fmt.Fprintf(&f, "%d 0 R ", 1000+i)
	}
	f.WriteString("]>>endobj\n")
	for i, s := range streams {
		z := r16Deflate(s)
		fmt.Fprintf(&f, "%d 0 obj<</Filter/FlateDecode/Length %d>>stream\n", 5+i, len(z))
		f.Write(z)
		f.WriteString("\nendstream endobj\n")
	}
	f.WriteString(extraObjs)
	for i := 0; i < n; i++ {
		fmt.Fprintf(&f, "%d 0 obj<</Type/Page/Parent 2 0 R%s>>endobj\n", 1000+i, page(i))
	}
	f.WriteString("trailer<</Root 1 0 R>>\n")
	return f.Bytes()
}

func r16Text(decoded int) []byte {
	head := []byte("BT /F1 9 Tf 1 0 0 1 1 1 Tm (a) Tj ET\n")
	return append(head, bytes.Repeat([]byte(" "), decoded)...)
}

func r16Run(t *testing.T, name string, file []byte, prep func(*Doc) error) {
	t.Helper()
	r16RunAllowing(t, name, file, 0, prep)
}

// r16RunAllowing is r16Run for a caller that asks for extra bytes itself: a
// document appended to itself eight times has 256 times its pages, and ops
// holds one Page value (about 500 bytes) for each of them whatever the file.
func r16RunAllowing(t *testing.T, name string, file []byte, extra int64, prep func(*Doc) error) {
	t.Helper()
	d, err := Open(file)
	if err != nil {
		t.Logf("%s: open: %v", name, err)
		return
	}
	var out []byte
	var perr, werr error
	alloc, _ := r13Alloc(func() {
		if prep != nil {
			if perr = prep(d); perr != nil {
				return
			}
		}
		out, werr = d.Bytes()
	})
	bound := r16Bound(len(file)) + extra
	if alloc > bound {
		t.Errorf("%s: a %d-byte file made %d bytes of allocation (%.0fx), over the bound of %d (prep err %v, write err %v)",
			name, len(file), alloc, float64(alloc)/float64(len(file)), bound, perr, werr)
	}
	forms := bytes.Count(out, []byte("/Subtype/Form")) + bytes.Count(out, []byte("/Subtype /Form"))
	short := func(e error) string {
		if e == nil {
			return "nil"
		}
		s := e.Error()
		if len(s) > 90 {
			s = s[:90] + "..."
		}
		return strings.ReplaceAll(s, "\n", " / ")
	}
	t.Logf("%s file=%d B: allocated=%d B (%.0fx) bound=%d out=%d B forms=%d prep=%s err=%s OVER=%v",
		name, len(file), alloc, float64(alloc)/float64(len(file)), bound, len(out), forms, short(perr), short(werr), alloc > bound)
}

const r16Font = "/Resources<</Font<</F1<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>>>>>"

// Ports of the round-15 repros.
func TestZZR16PortInherited(t *testing.T) {
	for _, c := range [][2]int{{250, 2000}, {500, 4000}, {1000, 8000}} {
		r16Run(t, fmt.Sprintf("inherited pages=%d entries=%d", c[0], c[1]), r15Inherited(c[0], c[1], ""), nil)
	}
	for _, c := range [][2]int{{250, 2000}, {500, 4000}} {
		r16Run(t, fmt.Sprintf("watermark pages=%d entries=%d", c[0], c[1]), r15Inherited(c[0], c[1], ""),
			func(d *Doc) error { return d.Watermark("all", "x") })
		r16Run(t, fmt.Sprintf("nup pages=%d entries=%d", c[0], c[1]), r15Inherited(c[0], c[1], ""),
			func(d *Doc) error { return d.NUp(2) })
	}
}

func TestZZR16PortAnnots(t *testing.T) {
	for _, c := range [][2]int{{250, 500}, {500, 1000}, {1000, 2000}} {
		r16Run(t, fmt.Sprintf("annots pages=%d annots=%d", c[0], c[1]), r15SharedAnnots(c[0], c[1]), nil)
	}
}

func TestZZR16PortContent(t *testing.T) {
	for _, c := range [][2]int{{200, 1 << 20}, {400, 4 << 20}} {
		file := r15SharedContent(c[0], c[1])
		r16Run(t, fmt.Sprintf("plain pages=%d decoded=%d", c[0], c[1]), file, nil)
		r16Run(t, fmt.Sprintf("nup pages=%d decoded=%d", c[0], c[1]), file, func(d *Doc) error { return d.NUp(2) })
		r16Run(t, fmt.Sprintf("flatten pages=%d decoded=%d", c[0], c[1]), file, func(d *Doc) error { d.Flatten(); return nil })
		r16Run(t, fmt.Sprintf("watermark pages=%d decoded=%d", c[0], c[1]), file, func(d *Doc) error { return d.Watermark("all", "x") })
	}
}

// H4: one shared content stream, every page its own MediaBox: the shared form
// key differs per page.
func TestZZR16DistinctBoxes(t *testing.T) {
	for _, c := range [][2]int{{200, 1 << 20}, {400, 4 << 20}} {
		file := r16Gen(c[0], [][]byte{bytes.Repeat([]byte(" "), c[1])}, "", "", func(i int) string {
			return fmt.Sprintf("/Contents 5 0 R/MediaBox[0 0 %d 9]", 9+i)
		})
		r16Run(t, fmt.Sprintf("boxes-nup pages=%d decoded=%d", c[0], c[1]), file, func(d *Doc) error { return d.NUp(2) })
		r16Run(t, fmt.Sprintf("boxes-booklet pages=%d decoded=%d", c[0], c[1]), file, func(d *Doc) error { return d.Booklet() })
		r16Run(t, fmt.Sprintf("boxes-poster pages=%d decoded=%d", c[0], c[1]), file, func(d *Doc) error { return d.Poster(2, 2) })
		r16Run(t, fmt.Sprintf("boxes-divide pages=%d decoded=%d", c[0], c[1]), file, func(d *Doc) error { return d.Divide(2, 2) })
	}
}

// H4b: same, but the difference is a distinct small direct /Resources per page.
func TestZZR16DistinctResources(t *testing.T) {
	for _, c := range [][2]int{{200, 1 << 20}, {400, 4 << 20}} {
		file := r16Gen(c[0], [][]byte{bytes.Repeat([]byte(" "), c[1])}, "", "", func(i int) string {
			return "/Contents 5 0 R/Resources<<>>"
		})
		r16Run(t, fmt.Sprintf("res-nup pages=%d decoded=%d", c[0], c[1]), file, func(d *Doc) error { return d.NUp(2) })
	}
}

// H1/H2/H3: rewriting verbs over shared content; alternating streams; arrays;
// just under the memo floor.
func TestZZR16Rewrites(t *testing.T) {
	type gen struct {
		name string
		file []byte
	}
	var gens []gen
	for _, c := range [][2]int{{200, 1 << 20}, {400, 4 << 20}} {
		gens = append(gens, gen{fmt.Sprintf("shared pages=%d decoded=%d", c[0], c[1]),
			r16Gen(c[0], [][]byte{r16Text(c[1])}, "", r16Font, func(i int) string { return "/Contents 5 0 R" })})
		gens = append(gens, gen{fmt.Sprintf("alternating pages=%d decoded=%d", c[0], c[1]),
			r16Gen(c[0], [][]byte{r16Text(c[1]), r16Text(c[1] + 1)}, "", r16Font, func(i int) string {
				return fmt.Sprintf("/Contents %d 0 R", 5+i%2)
			})})
		gens = append(gens, gen{fmt.Sprintf("array pages=%d decoded=2x%d", c[0], c[1]),
			r16Gen(c[0], [][]byte{r16Text(c[1])}, "", r16Font, func(i int) string { return "/Contents[5 0 R 5 0 R]" })})
	}
	gens = append(gens, gen{"under-floor pages=4000 decoded=65000",
		r16Gen(4000, [][]byte{r16Text(65000)}, "", r16Font, func(i int) string { return "/Contents 5 0 R" })})
	for _, g := range gens {
		r16Run(t, "recolour "+g.name, g.file, func(d *Doc) error { return d.RecolourText("all", 1, 0, 0) })
		r16Run(t, "outline "+g.name, g.file, func(d *Doc) error { return d.OutlineText("all") })
		r16Run(t, "nup "+g.name, g.file, func(d *Doc) error { return d.NUp(2) })
		r16Run(t, "flatten "+g.name, g.file, func(d *Doc) error { d.Flatten(); return nil })
		r16Run(t, "watermark+nup "+g.name, g.file, func(d *Doc) error {
			if err := d.Watermark("all", "x"); err != nil {
				return err
			}
			return d.NUp(2)
		})
	}
}

// Shared direct objects other than Resources/Annots.
func TestZZR16SharedDirect(t *testing.T) {
	big := func(m int) string {
		var s strings.Builder
		for i := 0; i < m; i++ {
			fmt.Fprintf(&s, "/G%d 0", i)
		}
		return s.String()
	}
	nest := func(depth int) string {
		return strings.Repeat("[", depth) + strings.Repeat("]", depth)
	}
	small := func(m int) string { // m small direct dicts, each under the memo floor
		var s strings.Builder
		for i := 0; i < m; i++ {
			fmt.Fprintf(&s, "/D%d<</A[0 0 0 0 0 0 0]/B<</C 0/D 0>>>>", i)
		}
		return s.String()
	}
	cases := []struct {
		name string
		file []byte
	}{
		{"group-indirect-big", r16Gen(500, nil, "7 0 obj<<"+big(4000)+">>endobj\n", "", func(i int) string { return "/Group 7 0 R" })},
		{"resources-indirect-of-direct-big", r16Gen(500, nil, "7 0 obj<</ExtGState<<"+big(4000)+">>/Font<<"+big(4000)+">>>>endobj\n", "", func(i int) string { return "/Resources 7 0 R" })},
		{"inherited-small-dicts", r16Gen(500, nil, "", "/Resources<</ExtGState<<"+small(2000)+">>>>", func(i int) string { return "" })},
		{"inherited-nested-arrays", r16Gen(500, nil, "", "/Resources<</ExtGState<</A "+nest(60)+big(3000)+">>>>", func(i int) string { return "" })},
		{"inherited-7-wide", r16Gen(2000, nil, "", "/Resources<</A<<"+big(7)+">>/B<<"+big(7)+">>/C<<"+big(7)+">>/D<<"+big(7)+">>/E<<"+big(7)+">>/F<<"+big(7)+">>/G<<"+big(7)+">>>>", func(i int) string { return "" })},
		{"mediabox-inherited-long", r16Gen(500, nil, "", "/CropBox[0 0 9 9"+strings.Repeat(" 0", 4000)+"]", func(i int) string { return "" })},
		{"annots-shared-direct-big", r16Gen(500, nil, "7 0 obj[<</Subtype/Text/Rect[0 0 1 1]/X<<"+big(4000)+">>>>]endobj\n", "", func(i int) string { return "/Annots 7 0 R" })},
		{"annots-shared-small-nested", r16Gen(500, nil, "7 0 obj[<</Subtype/Text/Rect[0 0 1 1]/X<<"+small(1500)+">>>>]endobj\n", "", func(i int) string { return "/Annots 7 0 R" })},
		{"annots-missing-refs", r16Gen(500, nil, "7 0 obj[<</Subtype/Link/Rect[0 0 1 1]/X["+strings.Repeat("9999 0 R ", 2000)+"]>>]endobj\n", "", func(i int) string { return "/Annots 7 0 R" })},
	}
	for _, c := range cases {
		r16Run(t, c.name, c.file, nil)
		r16Run(t, "watermark "+c.name, c.file, func(d *Doc) error { return d.Watermark("all", "x") })
		r16Run(t, "nup "+c.name, c.file, func(d *Doc) error { return d.NUp(2) })
		r16Run(t, "flatten "+c.name, c.file, func(d *Doc) error { d.Flatten(); return nil })
	}
}

// Exempt methods with shared-object shapes.
func TestZZR16Exempt(t *testing.T) {
	shapes := []struct {
		name string
		file []byte
	}{
		{"inherited", r15Inherited(250, 2000, "")},
		{"annots", r15SharedAnnots(250, 500)},
		{"content", r15SharedContent(200, 4<<20)},
		{"content-text-alt", r16Gen(200, [][]byte{r16Text(4 << 20), r16Text(4<<20 + 1)}, "", r16Font, func(i int) string {
			return fmt.Sprintf("/Contents %d 0 R", 5+i%2)
		})},
	}
	for _, s := range shapes {
		r16Run(t, "interleave "+s.name, s.file, func(d *Doc) error {
			o, err := Open(s.file)
			if err != nil {
				return err
			}
			return d.Interleave(o)
		})
		r16Run(t, "append x4 "+s.name, s.file, func(d *Doc) error {
			for i := 0; i < 4; i++ {
				o, err := Open(s.file)
				if err != nil {
					return err
				}
				d.Append(o)
			}
			return nil
		})
		r16RunAllowing(t, "self-append x8 "+s.name, s.file, 64<<20, func(d *Doc) error {
			for i := 0; i < 8; i++ {
				d.Append(d)
			}
			return nil
		})
		r16Run(t, "dropblank "+s.name, s.file, func(d *Doc) error { _, err := d.DropBlank(BlankOptions{}); return err })
		r16Run(t, "deskew "+s.name, s.file, func(d *Doc) error { _, err := d.Deskew(DeskewOptions{}); return err })
		alloc, _ := r13Alloc(func() { _, _ = Compare(s.file, s.file) })
		if alloc > r16Bound(len(s.file)) {
			t.Errorf("compare %s file=%d B: allocated=%d B (%.0fx), bound %d", s.name, len(s.file), alloc,
				float64(alloc)/float64(len(s.file)), r16Bound(len(s.file)))
		}
	}
}

// A page that differs from the others only in its MediaBox or its /Resources
// must cost no more than one that does not: the content is decoded and deflated
// once per STREAM, however many forms are built around it. Without the pack
// (Doc.packs) every one of the 400 forms decoded and deflated 4 MiB again.
func TestR16DistinctFormsShareTheirContent(t *testing.T) {
	const pages, decoded = 400, 4 << 20
	content := [][]byte{bytes.Repeat([]byte(" "), decoded)}
	boxes := r16Gen(pages, content, "", "", func(i int) string {
		return fmt.Sprintf("/Contents 5 0 R/MediaBox[0 0 %d 9]", 9+i)
	})
	res := r16Gen(pages, content, "", "", func(i int) string { return "/Contents 5 0 R/Resources<<>>" })
	for name, file := range map[string][]byte{"boxes": boxes, "resources": res} {
		d, err := Open(file)
		if err != nil {
			t.Fatal(err)
		}
		before := packsMade.Load()
		if err = d.NUp(2); err == nil {
			_, err = d.Bytes()
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := packsMade.Load() - before; got != 1 {
			t.Errorf("%s: %d pages sharing one stream packed it %d times, want once", name, pages, got)
		}
	}
}
