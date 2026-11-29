// Copyright (c) 2026, the go-pdfkit/ops authors
// All rights reserved.
//
// SPDX-License-Identifier: BSD-3-Clause

// Package ocrmodel is where the recogniser's model comes from.
//
// OCR needs a Tesseract LSTM model, a file of a few megabytes that is not part of
// this module and is never committed. This package knows exactly two of them, the
// English tessdata_fast and tessdata_best models of tag 4.1.0, each by the
// SHA-256 of its bytes, and it will hand over nothing else that it fetched.
//
// ⛔ NOTHING HERE FETCHES UNLESS A CALLER ASKS. [Fetch] is the only function that
// opens a connection, it goes to the one pinned address, and a program that
// calls it has decided to — pdfops does so only for -fetch-model, the playground
// only when the person presses the button that names the address and the size.
// [Cached] reads the cache and says "absent" without ever reaching for the net.
//
// ⛔ A DIGEST, NOT A TRUST. A response is kept only if its bytes hash to the
// pinned value, so a mirror or a middlebox that answers with something else is
// refused, and so is a response over [MaxBytes] — the read stops there rather
// than at the end of a stream somebody else controls.
package ocrmodel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/go-images/ocr/lstm"
	"github.com/go-images/ocr/traineddata"
)

// Quality names one of the pinned models.
type Quality string

// The two models. Fast is 3.9 MB of 8-bit weights and the default; best is 15.4
// MB of float weights, slower and a little more exact.
const (
	Fast Quality = "fast"
	Best Quality = "best"
)

// The pinned models: where each is, how big at most, and the digest of its bytes.
const (
	FastURL    = "https://raw.githubusercontent.com/tesseract-ocr/tessdata_fast/4.1.0/eng.traineddata"
	FastSHA256 = "7d4322bd2a7749724879683fc3912cb542f19906c83bcc1a52132556427170b2"
	BestURL    = "https://raw.githubusercontent.com/tesseract-ocr/tessdata_best/4.1.0/eng.traineddata"
	BestSHA256 = "8280aed0782fe27257a68ea10fe7ef324ca0f8d85bd2fd145d1c2b560bcb66ba"
	// MaxBytes bounds a download and a cached file: the best model is 15.4 MB.
	MaxBytes = 32 << 20
)

// ErrAbsent says a model is not in the cache. It is not a failure of the cache.
var ErrAbsent = errors.New("ocrmodel: the model is not cached")

// ErrDigest says the bytes are not the pinned model.
var ErrDigest = errors.New("ocrmodel: the bytes are not the pinned model")

// Source is the address and the digest of a quality.
func Source(q Quality) (url, sum string, err error) {
	switch q {
	case Fast, "":
		return FastURL, FastSHA256, nil
	case Best:
		return BestURL, BestSHA256, nil
	}
	return "", "", fmt.Errorf("ocrmodel: quality %q is not one of fast and best", q)
}

// Verify checks that data is the pinned model of a quality.
func Verify(q Quality, data []byte) error {
	_, sum, err := Source(q)
	if err != nil {
		return err
	}
	got := sha256.Sum256(data)
	if hex.EncodeToString(got[:]) != sum {
		return fmt.Errorf("%w: sha256 %x, want %s", ErrDigest, got, sum)
	}
	return nil
}

// Fetch downloads the pinned model of a quality and returns its bytes, which
// have been checked against the digest. A nil client is Go's default behaviour
// with a timeout of two minutes; the caller's context can end it sooner.
func Fetch(ctx context.Context, client *http.Client, q Quality) ([]byte, error) {
	url, _, err := Source(q)
	if err != nil {
		return nil, err
	}
	return fetchFrom(ctx, client, url, q)
}

// fetchFrom is Fetch with the address a parameter, for a test's own server.
func fetchFrom(ctx context.Context, client *http.Client, url string, q Quality) ([]byte, error) {
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Minute}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ocrmodel: GET %s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("ocrmodel: the response is over %d bytes", MaxBytes)
	}
	if err := Verify(q, data); err != nil {
		return nil, err
	}
	return data, nil
}

// Load turns the bytes of a .traineddata file into a recogniser. It accepts any
// model package lstm can run, not only the pinned two: a caller that was handed
// a file by its user has already chosen to trust it.
func Load(data []byte) (*lstm.Recognizer, error) {
	// Over MaxBytes is refused here, whatever the caller read it with:
	// traineddata.Parse's own bound is larger than anything this package fetches.
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("ocrmodel: the model is %d bytes, over the %d this package loads", len(data), MaxBytes)
	}
	m, err := traineddata.Parse(data)
	if err != nil {
		return nil, err
	}
	return lstm.New(m)
}

// Dir is the cache directory: under the user's cache directory, which is never
// inside a repository.
func Dir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "pdfops", "ocr"), nil
}

func cacheName(q Quality) string { return "eng-tessdata_" + string(q) + "-4.1.0.traineddata" }

// Cached returns the cached model of a quality, or [ErrAbsent]. A cached file
// that is not the pinned bytes is as good as absent: it is not returned.
func Cached(q Quality) ([]byte, error) {
	if q == "" {
		q = Fast
	}
	if _, _, err := Source(q); err != nil {
		return nil, err
	}
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(dir, cacheName(q)))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrAbsent
		}
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes || Verify(q, data) != nil {
		return nil, ErrAbsent
	}
	return data, nil
}

// Store puts the bytes of a model, already verified, in the cache.
func Store(q Quality, data []byte) error {
	if q == "" {
		q = Fast
	}
	dir, err := Dir()
	if err != nil {
		return err
	}
	if err := Verify(q, data); err != nil {
		return err
	}
	return store(dir, q, data)
}

// store writes data into dir under the cache name of q: a file of its own name
// first, then a rename, so a reader never sees half a model.
func store(dir string, q Quality, data []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	final := filepath.Join(dir, cacheName(q))
	tmp := fmt.Sprintf("%s.%d.part", final, os.Getpid())
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, final); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
