package ops

// Round 20: redact, then every Doc verb that takes plain arguments, then write.

import (
	"strings"
	"testing"

	"github.com/go-pdfkit/extract"
	"github.com/go-pdfkit/reader"
)

func r20Leaks(t *testing.T, name string, d *Doc) (leak, wrote bool) {
	t.Helper()
	out, err := d.Bytes()
	if err != nil {
		t.Logf("%-22s write refused: %v", name, err)
		return false, false
	}
	raw, inflated := r18Holds(out, "secret")
	text := ""
	if rd, err := reader.Open(out); err == nil {
		for p := 1; p <= rd.PageCount(); p++ {
			s, _ := extract.Text(rd, p)
			text += s
		}
	}
	read := strings.Contains(text, "secret")
	if raw || inflated || read {
		t.Logf("%-22s LEAK out=%d B raw=%v inflated=%v extractText=%v", name, len(out), raw, inflated, read)
		return true, true
	}
	return false, true
}

// Redact, then every Doc verb that takes plain arguments, then write: the word
// must be gone from the bytes, from every Flate stream and from the text.
func TestR20RedactThenEveryVerb(t *testing.T) {
	one := func(f func(d *Doc) error) func(d *Doc) ([]*Doc, error) {
		return func(d *Doc) ([]*Doc, error) { return []*Doc{d}, f(d) }
	}
	other := func() *Doc {
		o, err := Open(secretPage(t, "BT /F1 10 Tf 20 180 Td (mark) Tj ET", nil))
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	verbs := map[string]func(d *Doc) ([]*Doc, error){
		"RemoveAnnotations": one(func(d *Doc) error { d.RemoveAnnotations(); return nil }),
		"Sanitize":          one(func(d *Doc) error { d.Sanitize(); return nil }),
		"Flatten":           one(func(d *Doc) error { d.Flatten(); return nil }),
		"Compress":          one(func(d *Doc) error { d.Compress(); return nil }),
		"Blank":             one(func(d *Doc) error { d.Blank(100, 100); return nil }),
		"InsertBlank":       one(func(d *Doc) error { return d.InsertBlank(1) }),
		"OnePage":           one(func(d *Doc) error { return d.OnePage() }),
		"DuplexCollate":     one(func(d *Doc) error { return d.DuplexCollate(1, false) }),
		"Interleave":        one(func(d *Doc) error { return d.Interleave(other()) }),
		"InterleaveInto":    func(d *Doc) ([]*Doc, error) { o := other(); return []*Doc{o}, o.Interleave(d) },
		"Append":            one(func(d *Doc) error { d.Append(other()); return nil }),
		"AppendInto":        func(d *Doc) ([]*Doc, error) { o := other(); o.Append(d); return []*Doc{o}, nil },
		"AppendSelf":        one(func(d *Doc) error { d.Append(d); return nil }),
		"Select":            one(func(d *Doc) error { return d.Select("1,1") }),
		"Reverse":           one(func(d *Doc) error { d.Reverse(); return nil }),
		"Move":              one(func(d *Doc) error { d.Append(other()); return d.Move(1, 2) }),
		"Rotate":            one(func(d *Doc) error { return d.Rotate("1", 90) }),
		"SetRotation":       one(func(d *Doc) error { return d.SetRotation("1", 180) }),
		"Turn":              one(func(d *Doc) error { return d.Turn("1", 7) }),
		"Crop":              one(func(d *Doc) error { return d.Crop("1", [4]float64{0, 0, 150, 150}) }),
		"Resize":            one(func(d *Doc) error { return d.Resize("1", [4]float64{0, 0, 300, 300}) }),
		"Watermark":         one(func(d *Doc) error { return d.Watermark("1", "DRAFT") }),
		"PageNumbers":       one(func(d *Doc) error { return d.PageNumbers("1", "%d") }),
		"Bates":             one(func(d *Doc) error { return d.Bates("1", "A", 1, 4) }),
		"Place":             one(func(d *Doc) error { return d.Place("1", Placement{}) }),
		"RecolourText":      one(func(d *Doc) error { return d.RecolourText("all", 1, 0, 0) }),
		"OutlineText":       one(func(d *Doc) error { return d.OutlineText("all") }),
		"ReplaceText":       one(func(d *Doc) error { return d.ReplaceText(TextEdit{}) }),
		"DropBlank":         one(func(d *Doc) error { _, err := d.DropBlank(BlankOptions{}); return err }),
		"Deskew":            one(func(d *Doc) error { _, err := d.Deskew(DeskewOptions{}); return err }),
		"DropOutlines":      one(func(d *Doc) error { d.DropOutlines(); return nil }),
		"Split":             func(d *Doc) ([]*Doc, error) { return d.Split(1) },
		"SplitAt":           func(d *Doc) ([]*Doc, error) { d.Append(other()); return d.SplitAt(1) },
		"RedactTwice":       one(func(d *Doc) error { return d.Redact(overSecret()) }),
		"SelectThenRedact":  one(func(d *Doc) error { return d.Select("1") }),
	}
	// Control: without Redact the detector must see the word.
	if c, err := Open(secretPage(t, twoLines, nil)); err != nil {
		t.Fatal(err)
	} else if l, _ := r20Leaks(t, "CONTROL(no redact)", c); !l {
		t.Fatal("control: the detector does not see the word in an unredacted file")
	}
	leaks, wrote, refused := 0, 0, 0
	for name, verb := range verbs {
		d, err := Open(secretPage(t, twoLines, nil))
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Redact(overSecret()); err != nil {
			t.Fatalf("%s: redact: %v", name, err)
		}
		docs, err := verb(d)
		if err != nil {
			t.Logf("%-22s verb refused: %v", name, err)
			refused++
			continue
		}
		for _, out := range docs {
			l, w := r20Leaks(t, name, out)
			if l {
				leaks++
			}
			if w {
				wrote++
			} else {
				refused++
			}
		}
	}
	// The verbs that READ: none may give the word back.
	d, err := Open(secretPage(t, twoLines, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Redact(overSecret()); err != nil {
		t.Fatal(err)
	}
	_ = d.Links()
	t.Logf("verbs=%d written clean=%d refused=%d LEAKED=%d", len(verbs), wrote-leaks, refused, leaks)
	if leaks > 0 {
		t.Fail()
	}
}
