package ops

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/go-pdfkit/reader"
)

// Round 13. /PageLabels: a /P prefix was copied into every page's label, the
// runs relabelled the same pages again, and Bytes() parsed every label with a
// cost of its length squared. All three are one class, work done per page that
// the file does not pay for, so what is written is charged to one budget.

// r13Alloc runs f and returns the bytes it allocated, and how long it took.
func r13Alloc(f func()) (int64, time.Duration) {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	f()
	wall := time.Since(start)
	runtime.ReadMemStats(&after)
	return int64(after.TotalAlloc) - int64(before.TotalAlloc), wall
}

func r13Prefixed(pages, plen int, entry string) []byte {
	return r12Labelled(pages, "<</Nums[0 <<"+entry+"/P 9 0 R>>]>>", "9 0 obj("+strings.Repeat("a", plen)+")endobj\n")
}

func TestR13PrefixIsChargedPerPage(t *testing.T) {
	for _, pages := range []int{500, 2000} {
		file := r13Prefixed(pages, 100_000, "/S/D")
		d, err := Open(file)
		if err != nil {
			t.Fatal(err)
		}
		var labels []string
		alloc, wall := r13Alloc(func() { labels = d.PageLabels() })
		// Unbounded: pages x 100 KB (50 MB, 200 MB). Refused: no labels.
		if len(labels) != 0 {
			t.Errorf("%d pages: %d labels, want none from a document past the bound", pages, len(labels))
		}
		if limit := 4*int64(maxLabelWork) + 64*int64(len(file)); alloc > limit || wall > 10*time.Second {
			t.Errorf("%d pages: allocated %d B in %v (limit %d)", pages, alloc, wall, limit)
		}
	}
	// An honest prefix still labels every page.
	d, err := Open(r12Labelled(30, "<</Nums[0 <</S/D/P(A-)>>]>>", ""))
	if err != nil {
		t.Fatal(err)
	}
	if l := d.PageLabels(); len(l) != 30 || l[0] != "A-1" || l[29] != "A-30" {
		t.Fatalf("honest labels: %q", l)
	}
}

// Bytes() reads every label back to compress it into runs: with a long prefix
// that was length squared per page.
func TestR13BytesIsLinearInTheLabel(t *testing.T) {
	for _, c := range []struct{ pages, plen int }{{4, 20_000}, {8, 20_000}} {
		file := r13Prefixed(c.pages, c.plen, "")
		d, err := Open(file)
		if err != nil {
			t.Fatal(err)
		}
		var err2 error
		alloc, wall := r13Alloc(func() { _, err2 = d.Bytes() })
		if err2 != nil {
			t.Fatalf("Bytes: %v", err2)
		}
		if limit := 64 * int64(len(file)); alloc > limit || wall > 5*time.Second {
			t.Errorf("%d pages: allocated %d B in %v for a %d B file", c.pages, alloc, wall, len(file))
		}
	}
}

// Runs whose keys go backwards relabel the same pages again: runs x pages.
func TestR13RunsAreChargedPerLabelWritten(t *testing.T) {
	const pages, runs = 4000, 8000
	var nums strings.Builder
	for i := 0; i < runs; i++ {
		if i%2 == 0 {
			nums.WriteString("0<</S/D>>")
		} else {
			fmt.Fprintf(&nums, "%d<</S/D>>", pages)
		}
	}
	file := r12Labelled(pages, "<</Nums["+nums.String()+"]>>", "")
	d, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	alloc, wall := r13Alloc(func() { labels = d.PageLabels() })
	runtime.KeepAlive(labels)
	if limit := 64 * int64(len(file)); alloc > limit && wall > 5*time.Second {
		t.Errorf("allocated %d B in %v for a %d B file", alloc, wall, len(file))
	}
	if wall > 5*time.Second {
		t.Errorf("%v for a %d B file", wall, len(file))
	}
}

// A number longer than any a page can have is a literal prefix, so only the
// last maxLabelNumber bytes are ever tried.
func TestR13ParseReadsOnlyTheTail(t *testing.T) {
	long := strings.Repeat("#", 5000)
	for _, s := range []LabelStyle{LabelDecimal, LabelUpperRoman, LabelLowerRoman, LabelUpperLetters, LabelLowerLetters} {
		p, n, ok := s.parse(long + s.format(7))
		if !ok || n != 7 || p != long {
			t.Errorf("style %q: prefix %d bytes, n=%d, ok=%v", s, len(p), n, ok)
		}
	}
	// A decimal number wider than the tail is a literal prefix plus its tail.
	if p, _, ok := LabelDecimal.parse(strings.Repeat("9", maxLabelNumber+1)); !ok || len(p) == 0 {
		t.Fatalf("a number past the tail: prefix %q ok=%v", p, ok)
	}
	// The label of a page can round-trip through the run finder.
	labels := make([]string, 20)
	for i := range labels {
		labels[i] = long + fmt.Sprint(i+1)
	}
	if style, prefix, start, length := runAt(labels, 0); style != LabelDecimal || prefix != long || start != 1 || length != 20 {
		t.Fatalf("runAt: %q %d %d %d", style, len(prefix), start, length)
	}
}

// r13OutlineChain: k bookmarks in one /Next chain, each of which names the same
// chain as its /First: k to the power of the depth to visit.
func r13OutlineChain(k int) []byte {
	var f strings.Builder
	f.WriteString("%PDF-1.7\n1 0 obj<</Type/Catalog/Pages 2 0 R/Outlines 3 0 R>>endobj\n")
	f.WriteString("2 0 obj<</Type/Pages/Count 1/Kids[4 0 R]>>endobj\n3 0 obj<</First 10 0 R>>endobj\n")
	f.WriteString("4 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 10 10]>>endobj\n")
	for i := 0; i < k; i++ {
		fmt.Fprintf(&f, "%d 0 obj<</Title(b)/First 10 0 R", 10+i)
		if i+1 < k {
			fmt.Fprintf(&f, "/Next %d 0 R", 11+i)
		}
		f.WriteString(">>endobj\n")
	}
	f.WriteString("trailer<</Root 1 0 R>>\n")
	return []byte(f.String())
}

func TestR13OutlineChainIsChargedPerNode(t *testing.T) {
	file := r13OutlineChain(6)
	d, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	var err2 error
	alloc, wall := r13Alloc(func() { _, err2 = d.Bytes() })
	// Since round 14 the write may also be refused by the output budget, which
	// is the bound of a chain that makes maxOutlineItems bookmarks from 350 B.
	if err2 != nil && !errors.Is(err2, reader.ErrOutputBudget) {
		t.Fatalf("Bytes: %v", err2)
	}
	// 6^32 visits uncharged. Charged: at most maxOutlineItems nodes.
	if limit := 128 * int64(maxOutlineItems) * 1024; alloc > limit || wall > 10*time.Second {
		t.Fatalf("allocated %d B in %v for a %d B file", alloc, wall, len(file))
	}
}

// The prefix charge of the number-tree walk: one unit per 16 bytes, refused
// into an empty budget.
func TestR13NumberTreePrefixIsCharged(t *testing.T) {
	file := r13Prefixed(3, 1600, "/S/D")
	d, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(d.PageLabels()); got != 3 {
		t.Fatalf("a 1600 B prefix: %d labels", got)
	}
	// 1600 bytes cost 100 units; a walk allowed fewer yields nothing.
	src := d.pages[0].src
	catalog, _ := src.Catalog()
	root := catalog["PageLabels"]
	for _, c := range []struct {
		budget int
		runs   int
	}{{1 << 20, 1}, {99, 0}} {
		b := c.budget
		got := numberTree(src, root, 0, &b)
		if len(got) != c.runs {
			t.Errorf("budget %d: %d runs, want %d", c.budget, len(got), c.runs)
		}
		if c.runs == 0 && b != 0 {
			t.Errorf("a refused prefix leaves budget %d, want 0", b)
		}
	}
}
