package ops

import "github.com/go-pdfkit/reader"

// ⛔ ONE OUTPUT BUDGET PER WRITE. Every walk that copies the input graph into
// the output — structure tree, outlines, labels, whatever is added next — draws
// on the writer's budget, bytes emitted and objects visited alike, and the
// write is refused with reader.ErrOutputBudget when it runs out. Five rounds in
// a row found one more walk whose cost followed something other than the input;
// bounding the writer means a walk nobody remembered is still bounded.
const (
	// outputFactor is how many units a write may spend per byte of input. A
	// unit stands for about a byte of memory or of output, and a compressed
	// file holds far more than its own size of objects once they are read.
	outputFactor = 64
	// outputSlack is what any write may spend whatever the input, for the
	// fonts, stamps and pictures a caller adds that no input file accounts for.
	outputSlack = 16 << 20
)

// guards is a variable only so that a test can take a guard away and show that
// the oracle then goes red: the output budget, and the two walks that were
// given a bound of their own.
var guards = struct{ budget, direct, roots bool }{true, true, true}

// inputSize is what a write is scaled by: the bytes of every distinct source
// file, and the pixels or stored bytes of every picture made into a page.
func (d *Doc) inputSize() int64 {
	var n int64
	seen := map[*reader.Document]bool{}
	var add func(p Page)
	add = func(p Page) {
		if p.src != nil && !seen[p.src] {
			seen[p.src] = true
			n += int64(p.src.Size())
		}
		n += pictureSize(p.picture)
		for _, pp := range p.pictures {
			n += pictureSize(pp.pic)
		}
		for _, t := range p.tiles {
			add(t.from)
		}
	}
	for _, p := range d.pages {
		add(p)
	}
	return n
}

// pictureSize is what an image weighs as input: the bytes it was stored as, or
// four per pixel of the decoded one.
func pictureSize(p *picture) int64 {
	if p == nil {
		return 0
	}
	n := int64(len(p.stored))
	if p.pix != nil {
		n += int64(p.width) * int64(p.height) * 4
	}
	return n
}

// setBudget puts the write under its budget.
func (d *Doc) setBudget(w *reader.Writer) {
	if guards.budget {
		w.SetBudget(outputFactor*d.inputSize() + outputSlack)
	}
}
