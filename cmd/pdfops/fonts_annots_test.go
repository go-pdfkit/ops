package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-pdfkit/reader"
)

// annotsPDF: pages share ONE /Annots array (by reference) of annots entries
// that all name the same annotation. kind selects its /AP /N: "stream" is one
// appearance stream, "states" a dictionary of states all naming one stream.
func annotsPDF(pages, annots, states int, kind string) []byte {
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", "", "", "", ""}
	var kids, arr, st strings.Builder
	for i := 0; i < pages; i++ {
		fmt.Fprintf(&kids, "%d 0 R ", 7+i)
		objs = append(objs, "<< /Type /Page /Parent 2 0 R /Annots 3 0 R >>")
	}
	for i := 0; i < annots; i++ {
		arr.WriteString("4 0 R ")
	}
	for i := 0; i < states; i++ {
		fmt.Fprintf(&st, "/S%d 5 0 R ", i)
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids.String(), pages)
	objs[2] = "[ " + arr.String() + "]"
	objs[3] = "<< /Type /Annot /AP << /N 5 0 R >> >>"
	objs[4] = streamObj("/Subtype /Form /Resources << /Font << /F 6 0 R >> >>", "")
	objs[5] = "<< /Type /Font /Subtype /Type1 /BaseFont /A >>"
	if kind == "states" {
		objs[3] = "<< /Type /Annot /AP << /N 6 0 R >> >>"
		objs[5] = "<< " + st.String() + ">>"
	}
	return rawPDF(objs...)
}

// The annotation walk is charged like every other: a shared /Annots array is
// read once, and what it costs is bounded in time and memory, never unbounded.
func TestFontsASharedAnnotationArrayIsWalkedOnce(t *testing.T) {
	for _, c := range []struct {
		kind                   string
		pages, annots, nstates int
	}{{"stream", 2000, 20000, 0}, {"states", 100, 2000, 20000}} {
		rows, err, alloc, took := measuredWalk(t, annotsPDF(c.pages, c.annots, c.nstates, c.kind))
		t.Logf("%s: rows=%d err=%v allocated=%d MiB took=%v", c.kind, len(rows), err, alloc>>20, took)
		if err != nil || alloc > 64<<20 || took > 3*time.Second {
			t.Errorf("%s: err=%v, %d MiB, %v: a shared annotation array must be read once, and cost nothing more", c.kind, err, alloc>>20, took)
		}
	}
}

// Annotations that are spelled out, not shared, are walked as before.
func TestFontsDirectAnnotationsAreWalked(t *testing.T) {
	b := rawPDF(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Annots [ << /AP << /N 4 0 R >> >> 5 0 R ] >>",
		streamObj("/Subtype /Form /Resources << /Font << /F 6 0 R >> >>", ""),
		"<< /AP << /N << /On 4 0 R >> >> >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /A >>",
	)
	doc, err := reader.Open(b)
	if err != nil {
		t.Fatal(err)
	}
	rows, werr := walkFonts(doc, 1, 0)
	if werr != nil || len(rows) != 1 || rows[0].Name != "A" {
		t.Errorf("rows=%v err=%v, want font A", rows, werr)
	}
}

// With the step budget spent, every way into the document refuses and says so.
func TestFontsASpentBudgetRefusesEveryWayIn(t *testing.T) {
	doc, err := reader.Open(chainOfForms(1))
	if err != nil {
		t.Fatal(err)
	}
	spent := func() *fontWalker {
		return &fontWalker{doc: doc, steps: maxFontSteps, lists: map[reader.Ref][]reader.Object{}}
	}
	w := spent()
	if k := w.keys(reader.Dict{"A": reader.Null{}}); k != nil || w.err == nil {
		t.Errorf("keys=%v err=%v, want a refusal", k, w.err)
	}
	w = spent()
	if a := w.elems(reader.Array{reader.Null{}}); a != nil || w.err == nil {
		t.Errorf("elems=%v err=%v, want a refusal", a, w.err)
	}
	w = spent()
	if o := w.obj(reader.Ref{Num: 1}); o != (reader.Null{}) || w.err == nil {
		t.Errorf("obj=%v err=%v, want Null and a refusal", o, w.err)
	}
	w = spent()
	memo := map[reader.Ref][]*fontEntry{{Num: 1}: {{}}}
	w.memoized(memo, reader.Ref{Num: 1}, func() { t.Error("a hit must not walk") })
	if w.err == nil {
		t.Error("a hit on a spent budget must refuse")
	}
	w = spent()
	w.lists[reader.Ref{Num: 1}] = []reader.Object{reader.Null{}}
	if l := w.fontList(reader.Ref{Num: 1}); l != nil || w.err == nil {
		t.Errorf("fontList hit=%v err=%v, want a refusal", l, w.err)
	}
}

// repairFile builds a file whose table sends object 7 to object 1's bytes, so
// that reading object 7 makes the reader repair the file.
func repairFile(late func(put func(int, string))) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	offs := map[int]int{}
	put := func(num int, body string) {
		if _, ok := offs[num]; !ok {
			offs[num] = b.Len()
		}
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	late(put)
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 8\n0000000000 65535 f \n")
	for n := 1; n <= 7; n++ {
		o := offs[n]
		if n == 7 {
			o = offs[1]
		}
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", x)
	return b.Bytes()
}

// A repair that keeps the page count still changes what the pages hold: the
// fonts already listed come from the old page 1. The verb fails, not prints them.
func TestFontsARepairThatKeepsThePageCountFailsTheVerb(t *testing.T) {
	file := func() []byte {
		return repairFile(func(put func(int, string)) {
			put(1, "<< /Type /Catalog /Pages 2 0 R >>")
			put(2, "<< /Type /Pages /Kids [3 0 R 5 0 R] /Count 2 >>")
			put(3, "<< /Type /Page /Parent 2 0 R /Resources << /Font << /A 4 0 R /B 7 0 R >> >> >>")
			put(4, "<< /Type /Font /Subtype /Type1 /BaseFont /OnlyInTheOldPageOne >>")
			put(5, "<< /Type /Page /Parent 2 0 R /Resources << /Font << /F 6 0 R >> >> >>")
			put(6, "<< /Type /Font /Subtype /Type1 /BaseFont /OnPageTwo >>")
			put(7, "<< /Type /Font /Subtype /Type1 /BaseFont /Trigger >>")
			put(3, "<< /Type /Page /Parent 2 0 R >>")
		})
	}
	doc, err := reader.Open(file())
	if err != nil {
		t.Fatal(err)
	}
	if doc.Repaired() {
		t.Fatal("the file must be whole when opened")
	}
	if _, werr := walkFonts(doc, 1, 0); werr == nil || !strings.Contains(werr.Error(), "repaired") {
		t.Errorf("walk error = %v, want a refusal naming the repair", werr)
	}
	p := writeFontsTemp(t, "repair-count.pdf", file())
	for _, a := range [][]string{{"fonts", p}, {"fonts", "-set", p}, {"fonts", "-json", p}} {
		if code, out, errOut := exec(a...); code != 1 || !strings.Contains(out+errOut, "repaired") || strings.Contains(out+errOut, "OnlyInTheOldPageOne") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q, want a refusal naming the repair and no stale font", a, code, out, errOut)
		}
	}
}
