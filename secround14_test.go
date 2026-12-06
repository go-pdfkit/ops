package ops

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/go-gfx/gfx/raster"
	"github.com/go-pdfkit/reader"
)

// Round 14: the structure tree and the outline copied the input graph into the
// output at a cost that followed something other than the input, each from a
// file of a few kilobytes. The fix is the ONE output budget of the writer
// behind Doc.Bytes (budget.go), with a guard of its own on each walk.

// r14Pages writes a catalogue with n pages (objects 1000..1000+n-1), each with
// the given extra entries, and a structure root at object 3.
func r14Pages(n int, pageExtra, root, rest string) []byte {
	var f strings.Builder
	f.WriteString("%PDF-1.7\n1 0 obj<</Type/Catalog/Pages 2 0 R/StructTreeRoot 3 0 R>>endobj\n")
	fmt.Fprintf(&f, "2 0 obj<</Type/Pages/Count %d/Kids[", n)
	for i := 0; i < n; i++ {
		fmt.Fprintf(&f, "%d 0 R ", 1000+i)
	}
	f.WriteString("]>>endobj\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&f, "%d 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 9 9]%s>>endobj\n", 1000+i, pageExtra)
	}
	f.WriteString("3 0 obj" + root + "endobj\n")
	f.WriteString(rest)
	f.WriteString("trailer<</Root 1 0 R>>\n")
	return []byte(f.String())
}

// r14DirectFanOut: two elements written DIRECTLY in each level's /K array, each
// naming the next level's array. Only references were remembered, so a level
// was walked twice per walk of the one above: two to the power of the levels.
func r14DirectFanOut(levels int) []byte {
	var rest strings.Builder
	for i := 0; i < levels; i++ {
		if i+1 < levels {
			fmt.Fprintf(&rest, "%d 0 obj[<</S/P/K %d 0 R>><</S/P/K %d 0 R>>]endobj\n", 10+i, 11+i, 11+i)
		} else {
			fmt.Fprintf(&rest, "%d 0 obj[]endobj\n", 10+i)
		}
	}
	return r14Pages(1, "", "<</Type/StructTreeRoot/K 10 0 R>>", rest.String())
}

// r14ReachPerPage: every page's mark sits in a stream, so every page asks what
// it draws, and every page draws the same resources, which name `shared`
// objects: a set per page of everything the resources reach.
func r14ReachPerPage(pages, shared int) []byte {
	var rest, kids strings.Builder
	rest.WriteString("8 0 obj<</X[")
	for i := 0; i < shared; i++ {
		fmt.Fprintf(&rest, "%d 0 R ", 100000+i)
	}
	rest.WriteString("]>>endobj\n9 0 obj 0 endobj\n")
	for i := 0; i < shared; i++ {
		fmt.Fprintf(&rest, "%d 0 obj 0 endobj\n", 100000+i)
	}
	for i := 0; i < pages; i++ {
		fmt.Fprintf(&kids, "<</S/P/K<</Type/MCR/Pg %d 0 R/MCID 0/Stm 9 0 R>>>>", 1000+i)
	}
	return r14Pages(pages, "/Resources 8 0 R", "<</Type/StructTreeRoot/K["+kids.String()+"]>>", rest.String())
}

// r14MarkPerPage: the largest mark number there is, on every page. The array
// that maps marks back was sized by it, once per page.
func r14MarkPerPage(pages int) []byte {
	var kids strings.Builder
	for i := 0; i < pages; i++ {
		fmt.Fprintf(&kids, "<</S/P/Pg %d 0 R/K %d>>", 1000+i, maxMarksPerPage-1)
	}
	return r14Pages(pages, "", "<</Type/StructTreeRoot/K["+kids.String()+"]>>", "")
}

// r14OutlineSharedTitle: k bookmarks in one /Next chain, each naming the same
// chain as its /First, and each naming ONE shared string of titleLen bytes as
// its /Title: the title is written into every bookmark the chain makes.
func r14OutlineSharedTitle(k, titleLen int) []byte {
	var f strings.Builder
	f.WriteString("%PDF-1.7\n1 0 obj<</Type/Catalog/Pages 2 0 R/Outlines 3 0 R>>endobj\n")
	f.WriteString("2 0 obj<</Type/Pages/Count 1/Kids[4 0 R]>>endobj\n3 0 obj<</First 10 0 R>>endobj\n")
	f.WriteString("4 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 10 10]>>endobj\n")
	f.WriteString("9 0 obj(" + strings.Repeat("a", titleLen) + ")endobj\n")
	for i := 0; i < k; i++ {
		fmt.Fprintf(&f, "%d 0 obj<</Title 9 0 R/First 10 0 R", 10+i)
		if i+1 < k {
			fmt.Fprintf(&f, "/Next %d 0 R", 11+i)
		}
		f.WriteString(">>endobj\n")
	}
	f.WriteString("trailer<</Root 1 0 R>>\n")
	return []byte(f.String())
}

// r14Write opens a file and writes it, reporting what came out and what it cost.
func r14Write(t *testing.T, file []byte) (int, error, int64) {
	t.Helper()
	d, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	var out []byte
	var werr error
	alloc, _ := r13Alloc(func() { out, werr = d.Bytes() })
	return len(out), werr, alloc
}

func TestSecR14(t *testing.T) {
	t.Run("direct elements of a shared array are walked once", func(t *testing.T) {
		file := r14DirectFanOut(18)
		n, err, alloc := r14Write(t, file)
		if err != nil {
			t.Fatal(err)
		}
		if n > 64*len(file) || alloc > 64*int64(len(file))+(8<<20) {
			t.Fatalf("%d B file: %d B written, %d B allocated", len(file), n, alloc)
		}
	})

	t.Run("what a page draws is worked out once however many pages draw it", func(t *testing.T) {
		file := r14ReachPerPage(1000, 1000)
		n, err, alloc := r14Write(t, file)
		if err != nil {
			t.Fatal(err)
		}
		if n > 64*len(file) || alloc > 64*int64(len(file))+(8<<20) {
			t.Fatalf("%d B file: %d B written, %d B allocated", len(file), n, alloc)
		}
	})

	t.Run("a mark array is refused before it is made when the file cannot pay for it", func(t *testing.T) {
		file := r14MarkPerPage(32)
		_, err, alloc := r14Write(t, file)
		if !errors.Is(err, reader.ErrOutputBudget) {
			t.Fatalf("a %d B file asking for 32 arrays of a million slots: err = %v", len(file), err)
		}
		if alloc > 64<<20 {
			t.Fatalf("%d B allocated before the refusal", alloc)
		}
	})

	t.Run("a title shared by every bookmark is charged for each", func(t *testing.T) {
		file := r14OutlineSharedTitle(6, 4000)
		_, err, alloc := r14Write(t, file)
		if !errors.Is(err, reader.ErrOutputBudget) {
			t.Fatalf("a %d B file naming one 4000 B title in every bookmark: err = %v", len(file), err)
		}
		if alloc > 96<<20 {
			t.Fatalf("%d B allocated before the refusal", alloc)
		}
	})

	t.Run("an honest document is untouched by the budget", func(t *testing.T) {
		file := r14ReachPerPage(3, 3)
		if _, err, _ := r14Write(t, file); err != nil {
			t.Fatal(err)
		}
		if got := (&Doc{}).inputSize(); got != 0 {
			t.Fatalf("an empty document weighs %d", got)
		}
	})
}

// A picture weighs what it was stored as, or four bytes a pixel decoded, and a
// document the sum of its distinct sources and the pictures it carries.
func TestSecR14InputSize(t *testing.T) {
	if pictureSize(nil) != 0 {
		t.Fatal("no picture weighs something")
	}
	if got := pictureSize(&picture{stored: make([]byte, 10)}); got != 10 {
		t.Fatalf("stored picture = %d", got)
	}
	if got := pictureSize(&picture{pix: new(raster.Image), width: 3, height: 5}); got != 60 {
		t.Fatalf("decoded picture = %d", got)
	}
	file := r14DirectFanOut(2)
	d, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	one := d.inputSize()
	if one != int64(len(file)) {
		t.Fatalf("a document weighs %d, its file %d", one, len(file))
	}
	d.pages = append(d.pages, d.pages[0], Page{picture: &picture{stored: make([]byte, 7)}},
		Page{pictures: []placedPicture{{pic: &picture{stored: make([]byte, 5)}}}},
		Page{tiles: []tile{{from: d.pages[0]}, {from: Page{picture: &picture{stored: make([]byte, 3)}}}}})
	if got := d.inputSize(); got != one+7+5+3 {
		t.Fatalf("the same source twice and three pictures weigh %d, want %d", got, one+15)
	}
}

// r14Seeds are the four files of the round, each with what it must stay under.
func r14Seeds() map[string][]byte {
	return map[string][]byte{
		"r14-struct-direct-fan-out": r14DirectFanOut(18),
		"r14-reaches-pages-shared":  r14ReachPerPage(1000, 1000),
		"r14-large-mcid":            r14MarkPerPage(32),
		"r14-shared-title":          r14OutlineSharedTitle(6, 4000),
	}
}

// r14Bound is what any write may allocate for a file of n bytes.
func r14Bound(n int) int64 { return oracleK*int64(n) + (32 << 20) }

// r14Controls take guards away and report which seeds then cost more than the
// bound. The output budget alone must hold every seed (a walk nobody remembered
// is still bounded); without it, and without the site guards, each goes red.
func r14Over(t *testing.T) map[string]bool {
	t.Helper()
	over := map[string]bool{}
	for name, file := range r14Seeds() {
		_, _, alloc := r14Write(t, file)
		over[name] = alloc > r14Bound(len(file))
	}
	return over
}

func TestSecR14ControlsGoRedWithoutTheirGuards(t *testing.T) {
	saved := guards
	t.Cleanup(func() { guards = saved })

	guards.budget, guards.direct, guards.roots = true, false, false
	for name, bad := range r14Over(t) {
		if bad {
			t.Errorf("%s: over the bound with the budget alone: a walk nobody guarded is not bounded", name)
		}
	}

	guards.budget, guards.direct, guards.roots = false, false, false
	for name, bad := range r14Over(t) {
		if !bad {
			t.Errorf("%s: within the bound with every guard removed: the seed proves nothing", name)
		}
	}

	guards.budget, guards.direct, guards.roots = false, true, true
	over := r14Over(t)
	for _, name := range []string{"r14-large-mcid", "r14-shared-title"} {
		if !over[name] {
			t.Errorf("%s: within the bound without the output budget: the budget is not what holds it", name)
		}
	}
}

// ⛔ The 32-bit guard of pngDPI, asked directly: through pngDPI a 64-bit build
// refuses a chunk of 2^32-12 bytes with the old sum as well, so the test could
// not tell the guard from its absence.
func TestSecR14ChunkOverrunIsComparedInSixtyFourBits(t *testing.T) {
	for _, c := range []struct {
		length  uint32
		rest    int64
		overrun bool
	}{
		{0, 0, false}, {5, 5, false}, {6, 5, true},
		{0xFFFFFFFF, 0, true}, {0xFFFFFFF4, 0, true}, {1 << 31, 1<<31 - 1, true},
		{1 << 31, 1 << 31, false}, {0xFFFFFFFF, 1 << 40, false},
	} {
		if int64(int(c.rest)) != c.rest {
			continue // a length no slice of a 32-bit build can have
		}
		if got := chunkOverruns(c.length, int(c.rest)); got != c.overrun {
			t.Errorf("chunkOverruns(%d, %d) = %v", c.length, c.rest, got)
		}
	}
}
