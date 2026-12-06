package ops

import (
	"context"

	"github.com/go-pdfkit/forms"
)

// The methods that read a page or build content while they run (round 14).
// Until now they sat in oracleExempt as a debt; each is driven here with the
// smallest argument that gets past its own checks, and then the document is
// written, because that is where the cost of anything a method recorded is paid.
//
// ⛔ A method that is refused by its own checks is still driven: Doc.Bytes runs
// after it either way, and a hostile file is what the oracle feeds in.
func viaDoc(fn func(d *Doc) error) func([]byte) error {
	return func(f []byte) error {
		return onDoc(f, func(d *Doc) {
			_ = fn(d)
			_, _ = d.Bytes()
		})
	}
}

func init() {
	box := QuadOf(0, 0, 5, 5)
	for name, fn := range map[string]func(d *Doc) error{
		"AddFields": func(d *Doc) error { return d.AddFields(forms.Field{}) },
		"DropBlank": func(d *Doc) error { _, err := d.DropBlank(BlankOptions{}); return err },
		"Deskew":    func(d *Doc) error { _, err := d.Deskew(DeskewOptions{}); return err },
		"ContentsPage": func(d *Doc) error {
			_, err := d.ContentsPage([]Bookmark{{Title: "t", Page: 1}}, ContentsOptions{})
			return err
		},
		"DeskewContext": func(d *Doc) error {
			_, err := d.DeskewContext(context.Background(), DeskewOptions{})
			return err
		},
		"Mark":             func(d *Doc) error { return d.Mark(Markup{Page: 1, Quads: []Quad{box}}) },
		"AddInvisibleText": func(d *Doc) error { return d.AddInvisibleText(1, []Word{{Text: "x", Box: [4]float64{0, 0, 5, 5}}}) },
		"AddNotes":         func(d *Doc) error { return d.AddNotes(Note{Page: 1, Contents: "x"}) },
		"AddFreeText":      func(d *Doc) error { return d.AddFreeText(FreeText{Page: 1, X1: 5, Y1: 5, Text: "x"}) },
		"AddShapes":        func(d *Doc) error { return d.AddShapes(Shape{Page: 1, X1: 5, Y1: 5}) },
		"OutlineText":      func(d *Doc) error { return d.OutlineText("all") },
		"RecolourText":     func(d *Doc) error { return d.RecolourText("all", 1, 0, 0) },
		"Place":            func(d *Doc) error { return d.Place("all", Placement{Data: []byte("not a picture")}) },
		"Picture":          func(d *Doc) error { return d.Picture([]byte("not a picture"), 72) },
		"Redact":           func(d *Doc) error { return d.Redact(Redaction{Page: 1, Quads: []Quad{box}}) },
		"Stamp":            func(d *Doc) error { return d.Stamp("all", Stamp{Text: "x"}) },
		"Watermark":        func(d *Doc) error { return d.Watermark("all", "x") },
		"PageNumbers":      func(d *Doc) error { return d.PageNumbers("all", "%d") },
		"Bates":            func(d *Doc) error { return d.Bates("all", "P", 1, 6) },
		"ReplaceText":      func(d *Doc) error { return d.ReplaceText(TextEdit{Page: 1, Now: "x"}) },
	} {
		oracleDrivers["Doc."+name] = viaDoc(fn)
	}
}
