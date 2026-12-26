// Copyright (c) 2026, the go-pdfkit/ops authors
// All rights reserved.
//
// SPDX-License-Identifier: BSD-3-Clause

// The file is named to run first: what these tests assert, the ones after them
// would only meet as a crash or as a suite that never ends.

package ops

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-pdfkit/extract"
	"github.com/go-pdfkit/reader"
)

// answered redacts one region and gives back what Redact said. A crash and an
// answer that never comes are failures of their own, not the suite's end.
func answered(t *testing.T, pdf []byte) error {
	t.Helper()
	d, err := Open(pdf)
	if err != nil {
		t.Fatal(err)
	}
	type answer struct {
		err     error
		crashed any
	}
	done := make(chan answer, 1)
	go func() {
		var a answer
		defer func() {
			a.crashed = recover()
			done <- a
		}()
		a.err = d.Redact(Redaction{Page: 1, Quads: []Quad{QuadOf(15, 95, 60, 115)}})
	}()
	select {
	case a := <-done:
		if a.crashed != nil {
			t.Fatalf("Redact crashed: %v", a.crashed)
		}
		return a.err
	case <-time.After(time.Minute):
		t.Fatal("Redact did not answer")
		return nil
	}
}

func TestRedactAnswersForOperatorsThatDrawNothing(t *testing.T) {
	for name, body := range map[string]string{
		"a string of no bytes, before any font": "BT () Tj ET " + twoLines,
		"a Do that names nothing":               "Do " + twoLines,
	} {
		t.Run(name, func(t *testing.T) {
			if err := answered(t, placedPage(t, smallPage, body, nil)); err != nil {
				t.Errorf("err = %v, want the page redacted", err)
			}
		})
	}
}

func TestRedactRefusesTextShownWithNoFont(t *testing.T) {
	err := answered(t, placedPage(t, smallPage, "BT (x) Tj ET "+twoLines, nil))
	if err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Errorf("err = %v, want the refusal about the font", err)
	}
}

func TestRedactRefusesARunNoOperatorDrew(t *testing.T) {
	was := extractRuns
	extractRuns = func(*reader.Document, int) ([]extract.Run, error) {
		return []extract.Run{{Text: "secret", X: 20, Y: 100, Width: 30, Size: 10, Op: extract.Span{From: 1, To: 2}}}, nil
	}
	t.Cleanup(func() { extractRuns = was })
	err := answered(t, placedPage(t, smallPage, twoLines, nil))
	if err == nil || !strings.Contains(err.Error(), "not found again") {
		t.Errorf("err = %v, want the placing's refusal", err)
	}
}

// A form whose stream ends in an image filter holds samples, not operators:
// reading them as content would refuse the page for text it does not show.
func TestRedactDoesNotReadAPictureCodedFormAsContent(t *testing.T) {
	coded := func(w *reader.Writer, res reader.Dict) {
		res["XObject"] = reader.Dict{"Fm": w.Add(&reader.Stream{Dict: reader.Dict{
			"Type": reader.Name("XObject"), "Subtype": reader.Name("Form"),
			"Filter": reader.Name("DCTDecode"),
		}, Raw: []byte("BT (x) Tj ET")})}
	}
	if err := answered(t, placedPage(t, smallPage, "/Fm Do "+twoLines, coded)); err != nil {
		t.Errorf("err = %v, want the page redacted", err)
	}
}

// A page reported unreadable says nothing of where it starts, whatever came
// back beside the error.
func TestRedactPageOriginOfAnUnreadPage(t *testing.T) {
	was := originPage
	originPage = func(*reader.Document, int) (reader.Dict, error) {
		return reader.Dict{"MediaBox": reader.Array{
			reader.Integer(50), reader.Integer(60), reader.Integer(150), reader.Integer(250),
		}}, errTest
	}
	t.Cleanup(func() { originPage = was })
	src, err := reader.Open(placedPage(t, smallPage, twoLines, nil))
	if err != nil {
		t.Fatal(err)
	}
	if x, y := pageOrigin(src, 1); x != 0 || y != 0 {
		t.Errorf("origin = %v, %v, want none from a page that was not read", x, y)
	}
}

// On a page whose box starts elsewhere the pictures have to be read to know
// that none is near: a reading that fails is not an answer that none is.
func TestRedactUnreadPicturesOfAMovedPageBox(t *testing.T) {
	src, err := reader.Open(placedPage(t, [4]int{50, 50, 150, 250}, twoLines, nil))
	if err != nil {
		t.Fatal(err)
	}
	was := extractImages
	extractImages = func(*reader.Document, int) ([]extract.Image, error) { return nil, errTest }
	t.Cleanup(func() { extractImages = was })
	if err := unplacedPictures(src, 1, []Quad{QuadOf(65, 145, 105, 165)}); !errors.Is(err, errTest) {
		t.Errorf("err = %v, want the reading's failure", err)
	}
}
