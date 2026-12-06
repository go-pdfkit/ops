package ops

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
	"testing"
)

// Round 15: what many pages SHARE is walked once per page.
//
//   - r15Inherited: one direct /Resources on the /Pages node, inherited by every
//     page. reader.Page fills it in and every page copied it.
//   - r15SharedAnnots: one /Annots array of direct annotations named by every page.
//   - r15SharedContent: one content stream, large once decoded, named by every
//     page; NUp, Booklet, Overlay, Divide and Poster decoded and re-deflated it
//     per page.

// r15Inherited: n pages that all INHERIT one direct /Resources of m entries.
func r15Inherited(n, m int, pageExtra string) []byte {
	var f strings.Builder
	f.WriteString("%PDF-1.7\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n")
	fmt.Fprintf(&f, "2 0 obj<</Type/Pages/Count %d/MediaBox[0 0 9 9]/Resources<</ExtGState<<", n)
	for i := 0; i < m; i++ {
		fmt.Fprintf(&f, "/G%d 0", i)
	}
	f.WriteString(">>>>/Kids[")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&f, "%d 0 R ", 1000+i)
	}
	f.WriteString("]>>endobj\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&f, "%d 0 obj<</Type/Page/Parent 2 0 R%s>>endobj\n", 1000+i, pageExtra)
	}
	f.WriteString("trailer<</Root 1 0 R>>\n")
	return []byte(f.String())
}

// r15SharedAnnots: n pages that all name ONE /Annots array of m direct annotations.
func r15SharedAnnots(n, m int) []byte {
	var f strings.Builder
	f.WriteString("%PDF-1.7\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n")
	fmt.Fprintf(&f, "2 0 obj<</Type/Pages/Count %d/MediaBox[0 0 9 9]/Kids[", n)
	for i := 0; i < n; i++ {
		fmt.Fprintf(&f, "%d 0 R ", 1000+i)
	}
	f.WriteString("]>>endobj\n5 0 obj[")
	for i := 0; i < m; i++ {
		f.WriteString("<</Subtype/Text>>")
	}
	f.WriteString("]endobj\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&f, "%d 0 obj<</Type/Page/Parent 2 0 R/Annots 5 0 R>>endobj\n", 1000+i)
	}
	f.WriteString("trailer<</Root 1 0 R>>\n")
	return []byte(f.String())
}

// r15SharedContent: n pages that all name ONE content stream which decodes to
// `decoded` bytes of spaces.
func r15SharedContent(n, decoded int) []byte {
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	_, _ = zw.Write(bytes.Repeat([]byte(" "), decoded))
	_ = zw.Close()
	var f bytes.Buffer
	f.WriteString("%PDF-1.7\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n")
	fmt.Fprintf(&f, "2 0 obj<</Type/Pages/Count %d/MediaBox[0 0 9 9]/Kids[", n)
	for i := 0; i < n; i++ {
		fmt.Fprintf(&f, "%d 0 R ", 1000+i)
	}
	f.WriteString("]>>endobj\n")
	fmt.Fprintf(&f, "5 0 obj<</Filter/FlateDecode/Length %d>>stream\n", z.Len())
	f.Write(z.Bytes())
	f.WriteString("\nendstream endobj\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&f, "%d 0 obj<</Type/Page/Parent 2 0 R/Contents 5 0 R>>endobj\n", 1000+i)
	}
	f.WriteString("trailer<</Root 1 0 R>>\n")
	return f.Bytes()
}

func r15Seeds() []oracleSeed {
	return []oracleSeed{
		{"r15-inherited-resources", r15Inherited(250, 2000, "")},
		{"r15-shared-annots", r15SharedAnnots(250, 500)},
		{"r15-shared-content", r15SharedContent(200, 4<<20)},
	}
}

// The controls of round 15. With the output budget alone (the charge in the
// reader's Copy, the charge in copyAnnot and the shared form of compose.go all
// in place) every seed is green; with the budget taken away each goes red, so the
// seeds measure something; and with the charge of copyAnnot alone taken away the
// annotation seed goes red, so that charge is what holds it.
func TestOracleControlsOfRound15(t *testing.T) {
	seeds := r15Seeds()
	for _, s := range seeds {
		if msg := oracleRun(s); msg != "" {
			t.Errorf("red with every guard in place: %s", msg)
		}
	}
	saved := guards
	defer func() { guards = saved }()
	guards.budget = false
	for _, s := range seeds {
		if s.name == "r15-shared-content" {
			continue // held by the shared form and the decode memo, not by the budget
		}
		if s.name == "r15-inherited-resources" {
			continue // held by the reader sharing a direct container it meets again (reader: writercopy_test.go)
		}
		if msg := oracleRun(s); msg == "" {
			t.Errorf("%s stayed green with the output budget removed: it measures nothing", s.name)
		}
	}
	guards.budget = true
	defer func() { annotCharged = true }()
	annotCharged = false
	if msg := oracleRun(seeds[1]); msg == "" {
		t.Error("the annotation seed stayed green without the charge in copyAnnot")
	}
}

// A content stream that many pages share is decoded once.
func TestSharedContentIsFormedOnce(t *testing.T) {
	file := r15SharedContent(60, 1<<20)
	d, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.NUp(2); err != nil {
		t.Fatal(err)
	}
	out, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if got := bytes.Count(out, []byte("/Subtype/Form")) + bytes.Count(out, []byte("/Subtype /Form")); got > 3 {
		t.Errorf("%d form XObjects for one shared content stream", got)
	}
}
