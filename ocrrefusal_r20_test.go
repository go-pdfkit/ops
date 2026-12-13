// Copyright (c) 2026, the go-pdfkit/ops authors
// All rights reserved.
//
// SPDX-License-Identifier: BSD-3-Clause

package ops

import (
	"context"
	"errors"
	"testing"

	"github.com/go-gfx/gfx/raster"
	"github.com/go-pdfkit/extract"
	"github.com/go-pdfkit/reader"
	"github.com/go-pdfkit/render"
)

// A ceiling refusal while reading a page's text, or while drawing it, aborts
// OCR with that error: it is not a page that has text, nor a page that failed.
func TestR20OCRRefusalAborts(t *testing.T) {
	rec := testRecognizer(t)
	pdf := scanPDF(t, scanLines, 0, 0)

	defer func(o func(context.Context, *reader.Document, int) (string, error)) { ocrExtract = o }(ocrExtract)
	ocrExtract = func(context.Context, *reader.Document, int) (string, error) { return "", reader.ErrOverBudget }
	if _, err := openDoc(t, pdf).OCR(context.Background(), rec, OCROptions{}); !errors.Is(err, reader.ErrOverBudget) {
		t.Errorf("a refused text read: %v", err)
	}
	ocrExtract = extract.TextContext

	realRender := ocrRender
	defer func() { ocrRender = realRender }()
	ocrRender = func(d *reader.Document, i int, o render.Options) (*raster.Image, error) {
		return nil, render.ErrTooLarge
	}
	if _, err := openDoc(t, pdf).OCR(context.Background(), rec, OCROptions{}); !errors.Is(err, render.ErrTooLarge) {
		t.Errorf("a refused drawing: %v", err)
	}
}
