// Copyright (c) 2026, the go-pdfkit/ops authors
// All rights reserved.
//
// SPDX-License-Identifier: BSD-3-Clause

package ops

import (
	"fmt"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

// A second reading of a content stream meets the things the first one bounds or
// refuses: a state stack past its ceiling, a form that draws itself, and a form
// that cannot be read.
func TestTheSecondWalkIsBoundedAndSaysWhatItCannotRead(t *testing.T) {
	forms := func(w *reader.Writer, res reader.Dict) {
		self := w.Reserve()
		w.Put(self, &reader.Stream{Dict: reader.Dict{
			"Subtype":   reader.Name("Form"),
			"Resources": reader.Dict{"XObject": reader.Dict{"Self": self}},
		}, Raw: []byte("/Self Do")})
		form := func(filter, body string) reader.Object {
			d := reader.Dict{"Subtype": reader.Name("Form")}
			if filter != "" {
				d["Filter"] = reader.Name(filter)
			}
			return w.Add(&reader.Stream{Dict: d, Raw: []byte(body)})
		}
		loop := w.Reserve()
		w.Put(loop, loop)
		res["XObject"] = reader.Dict{
			"Self":    self,
			"Text":    form("", "BT /F1 10 Tf (in) Tj ET"),
			"Broken":  form("FlateDecode", "not deflated"),
			"Picture": form("DCTDecode", "not a form"),
			"NoFont":  form("", "BT (in) Tj ET"),
			"Loop":    loop,
		}
	}
	src, err := reader.Open(placedPage(t, smallPage, "", forms))
	if err != nil {
		t.Fatal(err)
	}
	page, err := src.Page(1)
	if err != nil {
		t.Fatal(err)
	}
	resources, _ := resolveDict(src, page.Get("Resources"))
	walk := func(content string) (*placer, error) {
		w := &placer{src: src, tm: linear{a: 1, d: 1}, places: map[shown][]drawnAt{}}
		return w, w.walk([]byte(content), resources, placeState{ctm: linear{a: 1, d: 1}, th: 1}, 0)
	}

	deep := strings.Repeat("q ", 300) + "2 0 0 2 0 0 cm " + strings.Repeat("Q ", 300) +
		"BT /F1 10 Tf (after) Tj ET"
	w, err := walk(deep)
	if err != nil {
		t.Fatal(err)
	}
	for _, places := range w.places {
		if !places[0].m.upright() || places[0].m.a != 1 {
			t.Errorf("the state was not restored past the ceiling: %+v", places[0].m)
		}
	}
	w, err = walk("/Text Do /Text Do /Self Do /Picture Do")
	if err != nil {
		t.Fatal(err)
	}
	if len(w.places) != 1 {
		t.Fatalf("places = %v", w.places)
	}
	for _, places := range w.places {
		if len(places) != 1 {
			t.Errorf("one drawing done twice is kept %d times", len(places))
		}
	}
	for _, content := range []string{"/Broken Do", "/NoFont Do", "/Loop Do"} {
		if _, err := walk(content); err == nil {
			t.Errorf("%s was followed", content)
		}
	}
}

// ⛔ What is kept of one string is bounded: a string drawn under ever new
// transforms would be compared with each of them once per drawing. Where it is
// drawn does not count.
func TestOneStringIsKeptUnderABoundedNumberOfTransforms(t *testing.T) {
	form := func(w *reader.Writer, res reader.Dict) {
		res["XObject"] = reader.Dict{"Fm": w.Add(&reader.Stream{
			Dict: reader.Dict{"Subtype": reader.Name("Form")},
			Raw:  []byte("BT /F1 1 Tf (x) Tj ET"),
		})}
	}
	var turned, moved strings.Builder
	for i := 1; i <= 2*maxDrawings; i++ {
		fmt.Fprintf(&turned, "q %d 0 0 1 0 0 cm /Fm Do Q ", i)
		fmt.Fprintf(&moved, "q 1 0 0 1 %d 0 cm /Fm Do Q ", i)
	}
	region := func(body string) error {
		_, err := redactPlaced(t, placedPage(t, smallPage, body+"BT /F1 10 Tf 20 100 Td (secret) Tj ET"+apart, form), 15, 95, 60, 115)
		return err
	}
	if err := region(turned.String()); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Errorf("err = %v, want the bound", err)
	}
	if err := region(moved.String()); err != nil && strings.Contains(err.Error(), "too many") {
		t.Errorf("moving a drawing is not a new transform: %v", err)
	}
}

// The corner is read where the page has one, and is the origin where it has not.
func TestThePageOriginDefaultsToTheOrigin(t *testing.T) {
	w := reader.NewWriter("1.7")
	pages := w.Reserve()
	page := w.Add(reader.Dict{"Type": reader.Name("Page"), "Parent": pages})
	w.Put(pages, reader.Dict{"Type": reader.Name("Pages"), "Kids": reader.Array{page}, "Count": reader.Integer(1)})
	pdf, err := w.Finish(reader.Dict{"Root": w.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pages})})
	if err != nil {
		t.Fatal(err)
	}
	src, err := reader.Open(pdf)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1, 99} {
		if x, y := pageOrigin(src, n); x != 0 || y != 0 {
			t.Errorf("page %d: origin %v, %v", n, x, y)
		}
	}
}
