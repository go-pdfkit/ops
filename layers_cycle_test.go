package ops

import (
	"testing"
	"time"

	"github.com/go-pdfkit/reader"
)

// r16rSelfOrder is a document whose /Order is one indirect array holding two
// references to ITSELF: no layer is ever counted, so only the recursion's own
// charge can end the walk.
func r16rSelfOrder(t *testing.T) []byte {
	t.Helper()
	w := reader.NewWriter("1.7")
	pagesRef := w.Reserve()
	pageRef := w.Add(reader.Dict{"Type": reader.Name("Page"), "Parent": pagesRef,
		"MediaBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(10), reader.Integer(10)},
		"Contents": w.Add(&reader.Stream{Dict: reader.Dict{}, Raw: []byte{}})})
	w.Put(pagesRef, reader.Dict{"Type": reader.Name("Pages"), "Kids": reader.Array{pageRef}, "Count": reader.Integer(1)})
	self := w.Reserve()
	w.Put(self, reader.Array{self, self})
	out, err := w.Finish(reader.Dict{"Root": w.Add(reader.Dict{
		"Type": reader.Name("Catalog"), "Pages": pagesRef,
		"OCProperties": reader.Dict{"OCGs": reader.Array{}, "D": reader.Dict{"Order": self}},
	})})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// layersWithin runs Layers() and fails when it has not returned in limit.
func layersWithin(t *testing.T, pdf []byte, limit time.Duration) {
	t.Helper()
	d, err := Open(pdf)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() { done <- len(d.Layers()) }()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("Layers() on a %d-byte self-referencing /Order had not returned in %v (maxLayerDepth %d)", len(pdf), limit, maxLayerDepth)
	}
}

// At the shipped ceiling the walk must end: 2^64 steps otherwise.
func TestR16ROrderCycleAtTheShippedCeiling(t *testing.T) {
	layersWithin(t, r16rSelfOrder(t), 10*time.Second)
}

// With the ceiling out of the way (deeper than the visit budget allows) the
// charge alone must still end the walk.
func TestR16ROrderCycleIsBoundedByTheVisitCharge(t *testing.T) {
	defer func(n int) { maxLayerDepth = n }(maxLayerDepth)
	maxLayerDepth = 1 << 20
	layersWithin(t, r16rSelfOrder(t), 10*time.Second)
}
