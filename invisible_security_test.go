package ops

import (
	"math"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

// F1: a second pass over a page must keep the first pass's words.
func TestASecondPassOfInvisibleTextKeepsTheFirst(t *testing.T) {
	first := []Word{
		{Text: "alpha", Box: [4]float64{72, 700, 172, 712}},
		{Text: "\U0001F600", Box: [4]float64{200, 700, 212, 712}},
	}
	second := []Word{
		{Text: "zzz", Box: [4]float64{72, 600, 172, 612}},
		{Text: "\U0001F389", Box: [4]float64{200, 600, 212, 612}},
	}
	d := scanned(t, 1)
	if err := d.AddInvisibleText(1, first); err != nil {
		t.Fatal(err)
	}
	pass1, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	d2, err := Open(pass1)
	if err != nil {
		t.Fatal(err)
	}
	if err := d2.AddInvisibleText(1, second); err != nil {
		t.Fatal(err)
	}
	pass2, err := d2.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	got := textOf(t, pass2, 1)
	for _, w := range append(first, second...) {
		if !strings.Contains(got, w.Text) {
			t.Errorf("after the second pass %q is no longer extractable: %q", w.Text, got)
		}
	}
	src, err := reader.Open(pass2)
	if err != nil {
		t.Fatal(err)
	}
	content, err := src.PageContent(1)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"/PdfopsGL ", "/PdfopsGL_1 "} {
		if !strings.Contains(string(content), name) {
			t.Errorf("the page does not draw with the font %s", name)
		}
	}
}

// F1, at the root: mergeResources replaces an entry of the same name, so every
// name this package writes into a content stream is chosen absent from the page.
func TestAPictureNameIsNotReusedByASecondPass(t *testing.T) {
	d := scanned(t, 1)
	if err := d.Place("1", Placement{Data: redSquare(t), Width: 40}); err != nil {
		t.Fatal(err)
	}
	pass1, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	d2, err := Open(pass1)
	if err != nil {
		t.Fatal(err)
	}
	if err := d2.Place("1", Placement{Data: redSquare(t), Width: 20}); err != nil {
		t.Fatal(err)
	}
	pass2, err := d2.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	src, err := reader.Open(pass2)
	if err != nil {
		t.Fatal(err)
	}
	content, err := src.PageContent(1)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"/PdfopsIm0 Do", "/PdfopsIm0_1 Do"} {
		if !strings.Contains(string(content), name) {
			t.Errorf("the second pass reused a picture name: no %q in %q", name, content)
		}
	}
}

func TestFreeResourceNameSkipsWhatIsTaken(t *testing.T) {
	taken := map[reader.Name]bool{"A": true, "A_1": true}
	if got := freeResourceName(taken, "A"); got != "A_2" {
		t.Errorf("got %q, want A_2", got)
	}
	if got := freeResourceName(taken, "A"); got != "A_3" {
		t.Errorf("a name chosen once was chosen again: %q", got)
	}
	if got := freeResourceName(taken, "B"); got != "B" {
		t.Errorf("a free name was changed: %q", got)
	}
}

// F3: degenerate boxes are refused, and what is accepted prints plain numbers.
func TestDegenerateBoxesAreRefused(t *testing.T) {
	for _, box := range [][4]float64{
		{0, 0, 1, 5e-324},
		{0, 0, 1, 1e-300},
		{0, 0, 1e-300, 10},
		{0, 0, 1e7, 1e-9},
		{0, 0, 100, 1e-4},
		{0, 0, 1e-4, 10},
		{0, 0, 1e-3, 1e7}, // a width of a thousandth over a height of ten million: Tz ~ 0
	} {
		d := open(t, 1)
		if err := d.AddInvisibleText(1, []Word{{Text: "a", Box: box}}); err == nil {
			t.Errorf("box %v accepted", box)
		}
	}
	// The scaling bound counts characters: one wide word of many letters in a
	// narrow box.
	d := open(t, 1)
	if err := d.AddInvisibleText(1, []Word{{Text: strings.Repeat("x", 4000), Box: [4]float64{0, 0, 1e-3, 1e4}}}); err == nil {
		t.Error("a box that squeezes 4000 characters to nothing was accepted")
	}
	d = open(t, 1)
	if err := d.AddInvisibleText(1, []Word{{Text: "a", Box: [4]float64{0, 0, 1e7, 1e-3}}}); err == nil {
		t.Error("a box that stretches one character ten billion times was accepted")
	}
}

func TestTheSmallestAcceptedBoxPrintsPlainNumbers(t *testing.T) {
	for _, box := range [][4]float64{
		{0, 0, 1e-3, 1e-3},
		{0, 0, 1e7, 1e6},
		{0, 0, 1e-3, 1},
		{9e6, -9e6, 9e6 + 1, -9e6 + 1},
	} {
		d := scanned(t, 1)
		w := Word{Text: "a", Box: box, Angle: 1e-7}
		if err := d.AddInvisibleText(1, []Word{w}); err != nil {
			t.Logf("box %v refused: %v", box, err) // refusing is allowed; a bad number is not
			continue
		}
		out, err := d.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		src, err := reader.Open(out)
		if err != nil {
			t.Fatal(err)
		}
		content, err := src.PageContent(1)
		if err != nil {
			t.Fatal(err)
		}
		layer := string(content)
		layer = layer[strings.Index(layer, "3 Tr"):]
		for _, bad := range []string{"e+", "e-", "E+", "E-", "Inf", "NaN"} {
			if strings.Contains(layer, bad) {
				t.Errorf("box %v: %q in the content stream: %q", box, bad, layer)
			}
		}
		for _, field := range strings.Fields(layer) {
			if len(field) > 24 {
				t.Errorf("box %v: a number of %d characters: %q", box, len(field), field)
			}
		}
	}
}

// F4: a word added a call at a time must not recopy the page's list each time.
func TestInvisibleTextAddedOneWordAtATimeIsLinear(t *testing.T) {
	d := open(t, 1)
	w := Word{Text: "a", Box: [4]float64{0, 0, 1, 1}}
	allocs := testing.AllocsPerRun(1, func() {
		for i := 0; i < 20000; i++ {
			if err := d.AddInvisibleText(1, []Word{w}); err != nil {
				t.Fatal(err)
			}
		}
		d.pages[0].invisible = nil
		d.pages[0].invisibleOwner = nil
	})
	// Each call costs the one-element slice literal and amortised growth; a
	// recopy per call would be one allocation EACH, of a growing size.
	if allocs > 2*20000+100 {
		t.Errorf("%.0f allocations for 20000 calls", allocs)
	}
}

// F4, aliasing: a copy of a page owned by another document is not appended to.
func TestInvisibleTextOfACopiedPageIsNotShared(t *testing.T) {
	a := open(t, 1)
	w := func(s string) Word { return Word{Text: s, Box: [4]float64{0, 0, 10, 10}} }
	if err := a.AddInvisibleText(1, []Word{w("one")}); err != nil {
		t.Fatal(err)
	}
	// Give the list spare capacity, as an append would have.
	a.pages[0].invisible = append(make([]Word, 0, 8), a.pages[0].invisible...)
	b := open(t, 1)
	b.pages[0] = a.pages[0]
	if err := b.AddInvisibleText(1, []Word{w("two")}); err != nil {
		t.Fatal(err)
	}
	if err := a.AddInvisibleText(1, []Word{w("three")}); err != nil {
		t.Fatal(err)
	}
	if got := b.pages[0].invisible[1].Text; got != "two" {
		t.Errorf("the other document's word was overwritten: %q", got)
	}
}

// Each guard of checkWord alone: a box that only the side bound refuses, one
// that only the coordinate bound refuses, and the words that say nothing.
func TestEachBoundOfAWordIsHeldOnItsOwn(t *testing.T) {
	cases := []struct {
		name string
		w    Word
		ok   bool
	}{
		{"side at the bound", Word{Text: "a", Box: [4]float64{0, 0, 1e-3, 1e-3}}, true},
		{"narrow only", Word{Text: "a", Box: [4]float64{0, 0, 9e-4, 1e-3}}, false},
		{"short only", Word{Text: "a", Box: [4]float64{0, 0, 1e-3, 9e-4}}, false},
		{"both thin", Word{Text: "a", Box: [4]float64{0, 0, 9e-4, 9e-4}}, false},
		{"coordinate at the bound", Word{Text: "a", Box: [4]float64{1e7 - 1, 0, 1e7, 1}}, true},
		{"coordinate past the bound", Word{Text: "a", Box: [4]float64{1e7, 0, 1e7 + 1, 1}}, false},
		{"coordinate past the bound, negative", Word{Text: "a", Box: [4]float64{-1e7 - 1, 0, -1e7, 1}}, false},
		{"NaN", Word{Text: "a", Box: [4]float64{math.NaN(), 0, 1, 1}}, false},
		{"Inf", Word{Text: "a", Box: [4]float64{0, 0, math.Inf(1), 1}}, false},
		{"empty", Word{Text: "", Box: [4]float64{0, 0, 10, 10}}, false},
		{"blank", Word{Text: " \t ", Box: [4]float64{0, 0, 10, 10}}, false},
	}
	for _, c := range cases {
		err := checkWord(c.w)
		if (err == nil) != c.ok {
			t.Errorf("%s: %v, accepted %v want %v", c.name, err, err == nil, c.ok)
		}
	}
}

func TestPagesOutOfRangeAreRefusedByInvisibleText(t *testing.T) {
	d := open(t, 1)
	w := []Word{{Text: "a", Box: [4]float64{0, 0, 10, 10}}}
	for _, page := range []int{0, 2, -1} {
		if err := d.AddInvisibleText(page, w); err == nil {
			t.Errorf("AddInvisibleText page %d accepted", page)
		}
		if _, err := d.PageBox(page); err == nil {
			t.Errorf("PageBox page %d accepted", page)
		}
	}
}

func TestTakenNamesOfAPageWithoutResources(t *testing.T) {
	d := open(t, 1)
	if got := d.takenNames(d.pages[0], nil, "Font"); len(got) != 0 {
		t.Errorf("a page with no source names %v", got)
	}
	src := scanned(t, 1)
	out, err := src.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	r, err := Open(out)
	if err != nil {
		t.Fatal(err)
	}
	got := r.takenNames(r.pages[0], reader.Dict{}, "Font")
	if len(got) != 0 {
		t.Errorf("a page dict without /Resources names %v", got)
	}
}

// noPanic runs f and turns a panic into a test failure, so that a guard whose
// removal crashes is held by an assertion and not by the crash.
func noPanic(t *testing.T, what string, f func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("%s panicked: %v", what, r)
		}
	}()
	f()
}

func TestOutOfRangePagesAreAnErrorNotAPanic(t *testing.T) {
	d := open(t, 1)
	w := []Word{{Text: "a", Box: [4]float64{0, 0, 10, 10}}}
	noPanic(t, "AddInvisibleText page 9", func() {
		if err := d.AddInvisibleText(9, w); err == nil {
			t.Error("accepted")
		}
	})
	noPanic(t, "PageBox page 9", func() {
		if _, err := d.PageBox(9); err == nil {
			t.Error("accepted")
		}
	})
	noPanic(t, "PageBox of a page of no source", func() {
		box, err := d.PageBox(1)
		if err != nil || box[2] <= 0 || box[3] <= 0 {
			t.Errorf("box %v, %v", box, err)
		}
	})
}

func TestAWordOfOnlySpacesIsRefused(t *testing.T) {
	if err := checkWord(Word{Text: "   ", Box: [4]float64{0, 0, 30, 10}}); err == nil {
		t.Error("spaces accepted")
	}
}
