package ops

import "testing"

// The delivery ceiling refuses page k and every page after it. A refusal is not
// per-page data: Deskew and SkewAngles abort with it instead of folding it into
// PageSkew.Err and returning nil beside an output that skipped those pages.
func TestR20DeskewDoesNotSwallowTheCeiling(t *testing.T) {
	file := r20File(40, 1024, 7168)
	d, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	skews, serr := d.Deskew(DeskewOptions{})
	over := 0
	for _, s := range skews {
		if IsRefusal(s.Err) {
			over++
		}
	}
	if serr == nil {
		t.Errorf("Deskew returned nil with %d of %d pages refused by the delivery ceiling", over, len(skews))
	} else if !IsRefusal(serr) {
		t.Errorf("Deskew err = %v, want a refusal", serr)
	}

	angles, aerr := SkewAngles(file, DeskewOptions{})
	over2 := 0
	for _, s := range angles {
		if IsRefusal(s.Err) {
			over2++
		}
	}
	if aerr == nil {
		t.Errorf("SkewAngles returned nil with %d of %d pages refused by the delivery ceiling", over2, len(angles))
	} else if !IsRefusal(aerr) {
		t.Errorf("SkewAngles err = %v, want a refusal", aerr)
	}
}
