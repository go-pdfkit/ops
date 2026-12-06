// Copyright (c) 2026, the go-pdfkit/ops authors
// All rights reserved.
//
// SPDX-License-Identifier: BSD-3-Clause

package ops

import (
	"errors"
	"math"
	"testing"
)

// across and down are the caller's, and pages*across*down is what is
// allocated: a grid past MaxGridPages is refused before any of it is.
func TestGridsPastTheBoundAreRefused(t *testing.T) {
	huge := []struct{ across, down int }{
		{MaxGridPages + 1, 1}, {1, MaxGridPages + 1}, {2048, 2048},
		{math.MaxInt, 2}, {2, math.MaxInt}, {math.MaxInt, math.MaxInt},
	}
	for _, c := range huge {
		d, err := Open(simple(t, 2))
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Divide(c.across, c.down); !errors.Is(err, ErrTooManyPages) {
			t.Errorf("Divide(%d, %d) = %v, want ErrTooManyPages", c.across, c.down, err)
		}
		if err := d.Poster(c.across, c.down); !errors.Is(err, ErrTooManyPages) {
			t.Errorf("Poster(%d, %d) = %v, want ErrTooManyPages", c.across, c.down, err)
		}
		if d.PageCount() != 2 {
			t.Errorf("a refused %dx%d grid changed the document: %d pages", c.across, c.down, d.PageCount())
		}
	}
	// The bound is on the product with the page count, and is inclusive.
	if err := gridBound(MaxGridPages+1, 1, 1); !errors.Is(err, ErrTooManyPages) {
		t.Errorf("more pages than the bound: %v", err)
	}
	if err := gridBound(2, MaxGridPages/2, 1); err != nil {
		t.Errorf("a grid exactly at the bound was refused: %v", err)
	}
	if err := gridBound(2, MaxGridPages/2, 2); !errors.Is(err, ErrTooManyPages) {
		t.Errorf("a grid past the bound by a factor: %v", err)
	}
}
