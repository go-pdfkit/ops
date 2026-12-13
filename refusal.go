// Copyright (c) 2026, the go-pdfkit/ops authors
// All rights reserved.
//
// SPDX-License-Identifier: BSD-3-Clause

package ops

import (
	"errors"

	"github.com/go-pdfkit/extract"
	"github.com/go-pdfkit/reader"
	"github.com/go-pdfkit/render"
)

// IsRefusal says err is a ceiling refusing the work: the reader's decode budget,
// the renderer's memory account or the extractor's limit. It is the answer of a
// document that is over what one call may spend, and no verb turns it into
// per-item data: it aborts the verb with that error. TestR20RefusalsAbort finds
// every place this module collects a per-item error and requires it to ask this
// question first.
func IsRefusal(err error) bool {
	return errors.Is(err, reader.ErrOverBudget) ||
		errors.Is(err, render.ErrTooLarge) ||
		errors.Is(err, extract.ErrTooLarge)
}
