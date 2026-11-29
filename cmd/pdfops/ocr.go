// Copyright (c) 2026, the go-pdfkit/ops authors
// All rights reserved.
//
// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	stdcontext "context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-images/ocr/lstm"
	"github.com/go-pdfkit/ops"
	"github.com/go-pdfkit/ops/ocrmodel"
)

// runOCR reads a scan and writes it back searchable.
//
// It is the whole of BentoPDF's "OCR PDF" (src/js/utils/ocr.ts), less the
// character whitelist, which the recogniser does not have, and with a skip of
// the pages that already have text, which BentoPDF does not do.
//
// ⛔ THE MODEL IS NOT PART OF THIS PROGRAM AND IS NEVER FETCHED UNASKED. A scan
// is somebody's private paper, a model is a download from a third party, and a
// tool that reached for the net while reading the first would be telling a stranger
// that somebody is reading a scan. -model names a file; -fetch-model is the one
// way this program opens a connection, to the one pinned address, and the bytes
// are kept only if they are the pinned ones. Without either, the verb stops and
// says what to do.
func runOCR(c *context, args []string) error {
	fs := flags("ocr")
	lang := fs.String("lang", "eng", "the language of the text; only eng, which is the model the program can fetch (use -model for another)")
	dpi := fs.Float64("dpi", 0, "how finely to draw each page before reading it; 0 means 300")
	binarize := fs.Bool("binarize", false, "turn each drawn page to black and white first: helps a faint scan, hurts a photograph")
	pages := fs.String("pages", "", "the pages to read, e.g. 1-3,7; empty means all")
	force := fs.Bool("force", false, "read pages that already have text too (they are skipped by default)")
	timeout := fs.Duration("timeout", 0, "the most time one page may take; 0 means 5m, negative no limit")
	quality := fs.String("quality", "fast", "which model to use: fast or best")
	model := fs.String("model", "", "a .traineddata file to use instead of the pinned model")
	fetch := fs.Bool("fetch-model", false, "download the pinned model once, if it is not cached, and keep it (the only time this program uses the network)")
	maxPixels := fs.Int("max-pixels", 0, "the most pixels one drawn page may have; 0 means 16 million, at most 268435456; a larger page is drawn at a lower DPI")
	total := fs.Duration("total-timeout", 0, "the most time the whole run may take, every page included; 0 means 30m, negative no limit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	// The cheap refusals come before the model is read.
	if *maxPixels < 0 || *maxPixels > ops.MaxOCRPixels {
		return fmt.Errorf("-max-pixels %d: negative or over the ceiling, which is at most %d", *maxPixels, ops.MaxOCRPixels)
	}
	if *lang != "eng" {
		return fmt.Errorf("-lang %q: only eng is available (the recogniser reads Tesseract LSTM models; for another language pass its .traineddata file with -model)", *lang)
	}
	rec, err := loadRecognizer(c, *model, ocrmodel.Quality(*quality), *fetch)
	if err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	// An interrupt, or the total timeout, cancels the run; the output is written
	// only after it, so a cancelled run leaves none.
	ctx, stop := interruptContext()
	defer stop()
	if *total >= 0 {
		if *total == 0 {
			*total = defaultOCRTotalTimeout
		}
		var cancel stdcontext.CancelFunc
		ctx, cancel = stdcontext.WithTimeout(ctx, *total)
		defer cancel()
	}
	res, err := d.OCR(ctx, rec, ops.OCROptions{
		DPI: *dpi, Binarize: *binarize, Pages: *pages, Force: *force,
		Timeout: *timeout, MaxPixels: *maxPixels,
	})
	if res != nil {
		reportOCR(c, res)
	}
	if err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

// defaultOCRTotalTimeout bounds a whole run when -total-timeout is not given:
// -timeout bounds a page, and a document has as many pages as its file says.
const defaultOCRTotalTimeout = 30 * time.Minute

// notifyContext is signal.NotifyContext; a test replaces it.
var notifyContext = signal.NotifyContext

// interruptContext is cancelled by SIGINT and SIGTERM; a test replaces it.
//
// It catches the FIRST signal only. signal.NotifyContext keeps swallowing
// signals until its stop function is called, so a run that does not end
// promptly on the first Ctrl-C could not be ended by a second; the stop is
// called as soon as the context is cancelled, which gives the signals back to
// the default handler, and the second one kills the process.
var interruptContext = func() (stdcontext.Context, stdcontext.CancelFunc) {
	ctx, stop := notifyContext(stdcontext.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		stop()
	}()
	return ctx, stop
}

// fetchModel is the one network call of this verb; a test replaces it.
var fetchModel = func(ctx stdcontext.Context, q ocrmodel.Quality) ([]byte, error) {
	return ocrmodel.Fetch(ctx, nil, q)
}

// loadRecognizer finds the model: the file asked for, else the cache, else (only
// if told to) the network.
func loadRecognizer(c *context, file string, q ocrmodel.Quality, fetch bool) (*lstm.Recognizer, error) {
	if q != ocrmodel.Fast && q != ocrmodel.Best {
		return nil, fmt.Errorf("-quality %q: fast or best", q)
	}
	if file != "" {
		if fetch {
			return nil, errors.New("-model and -fetch-model together: one says which file, the other to download")
		}
		// readBounded opens first and looks at what it opened: a FIFO or a
		// device (/dev/zero) is refused, and a file is never read past the limit.
		data, err := readBounded(file, ocrmodel.MaxBytes)
		if err != nil {
			return nil, fmt.Errorf("-model: %w", err)
		}
		return ocrmodel.Load(data)
	}
	data, err := ocrmodel.Cached(q)
	if errors.Is(err, ocrmodel.ErrAbsent) {
		url, sum, _ := ocrmodel.Source(q)
		if !fetch {
			dir, _ := ocrmodel.Dir()
			return nil, fmt.Errorf("no OCR model: pass -model <file.traineddata>, or -fetch-model to download the %s one once (%s, sha256 %s) into %s", q, url, sum, dir)
		}
		fmt.Fprintf(c.out, "fetching %s (sha256 %s)\n", url, sum)
		ctx, cancel := stdcontext.WithTimeout(stdcontext.Background(), 3*time.Minute)
		defer cancel()
		if data, err = fetchModel(ctx, q); err != nil {
			return nil, err
		}
		if err := ocrmodel.Store(q, data); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	return ocrmodel.Load(data)
}

func reportOCR(c *context, res *ops.OCRResult) {
	words, read := 0, 0
	for _, p := range res.Pages {
		switch {
		case p.Skipped != "":
			fmt.Fprintf(c.out, "page %d: skipped, %s\n", p.Page, p.Skipped)
		case p.Words == 0:
			fmt.Fprintf(c.out, "page %d: no words found\n", p.Page)
		default:
			fmt.Fprintf(c.out, "page %d: %d word(s) at %.0f dpi\n", p.Page, p.Words, p.DPI)
			words += p.Words
			read++
		}
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(c.out, "warning: page %d: %s: %s\n", w.Page, w.Kind, w.Message)
	}
	fmt.Fprintf(c.out, "%d page(s) read, %d word(s), %d warning(s)\n", read, words, len(res.Warnings))
}
