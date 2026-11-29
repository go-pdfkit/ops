// Copyright (c) 2026, the go-pdfkit/ops authors
// All rights reserved.
//
// SPDX-License-Identifier: BSD-3-Clause

package ocrmodel

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestSourceNamesTwoQualitiesAndNothingElse(t *testing.T) {
	for q, want := range map[Quality]string{Fast: FastSHA256, "": FastSHA256, Best: BestSHA256} {
		url, sum, err := Source(q)
		if err != nil || sum != want || !strings.HasPrefix(url, "https://raw.githubusercontent.com/tesseract-ocr/") {
			t.Errorf("%q: %q %q %v", q, url, sum, err)
		}
	}
	if _, _, err := Source("huge"); err == nil {
		t.Error("an unknown quality was accepted")
	}
	if err := Verify("huge", nil); err == nil {
		t.Error("verify accepted an unknown quality")
	}
	if len(FastSHA256) != 64 || len(BestSHA256) != 64 {
		t.Error("a digest is not 64 hex digits")
	}
}

func TestVerifyRefusesOtherBytes(t *testing.T) {
	err := Verify(Fast, []byte("not a model"))
	if !errors.Is(err, ErrDigest) {
		t.Fatalf("%v", err)
	}
}

func TestFetchFromRefuses(t *testing.T) {
	big := bytes.Repeat([]byte{1}, MaxBytes+10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/big":
			w.Write(big)
		case "/wrong":
			w.Write([]byte("something else"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	for path, want := range map[string]string{"/big": "over", "/wrong": "pinned model", "/missing": "404"} {
		_, err := fetchFrom(context.Background(), srv.Client(), srv.URL+path, Fast)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want it to say %q", path, err, want)
		}
	}
	if _, err := fetchFrom(context.Background(), nil, "http://127.0.0.1:1/", Fast); err == nil {
		t.Error("a refused connection was not an error")
	}
	if _, err := fetchFrom(context.Background(), nil, "http://bad host/", Fast); err == nil {
		t.Error("a bad URL was not an error")
	}
	if _, err := Fetch(context.Background(), nil, "huge"); err == nil {
		t.Error("Fetch accepted an unknown quality")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Fetch(ctx, srv.Client(), Fast); err == nil {
		t.Error("a cancelled context fetched")
	}
}

func TestLoadRefusesWhatIsNotAModel(t *testing.T) {
	if _, err := Load([]byte("nope")); err == nil {
		t.Error("garbage loaded")
	}
}

func TestCacheNeverFetchesAndOnlyKeepsThePinnedBytes(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	if _, err := Cached(Fast); !errors.Is(err, ErrAbsent) {
		t.Fatalf("empty cache: %v", err)
	}
	if _, err := Cached("huge"); err == nil || errors.Is(err, ErrAbsent) {
		t.Fatalf("unknown quality: %v", err)
	}
	if err := Store(Fast, []byte("junk")); !errors.Is(err, ErrDigest) {
		t.Fatalf("a store of the wrong bytes: %v", err)
	}
	if err := Store("huge", nil); err == nil {
		t.Fatal("a store of an unknown quality")
	}
	// A cached file that is not the pinned bytes is as good as absent.
	dir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/"+cacheName(Fast), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Cached(Fast); !errors.Is(err, ErrAbsent) {
		t.Fatalf("tampered cache: %v", err)
	}
	if err := os.WriteFile(dir+"/"+cacheName(Best), bytes.Repeat([]byte{1}, MaxBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Cached(Best); !errors.Is(err, ErrAbsent) {
		t.Fatalf("oversize cache: %v", err)
	}
}
