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
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-images/ocr/traineddata"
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
	// The refusal names the quality; it is not a digest mismatch.
	if err := Verify("huge", nil); err == nil || errors.Is(err, ErrDigest) || !strings.Contains(err.Error(), "huge") {
		t.Errorf("verify of an unknown quality: %v", err)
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
	if _, err := Fetch(context.Background(), nil, "huge"); err == nil || !strings.Contains(err.Error(), "huge") {
		t.Errorf("Fetch of an unknown quality: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Fetch(ctx, srv.Client(), Fast); err == nil {
		t.Error("a cancelled context fetched")
	}
}

func TestFetchFromSaysATruncatedBodyIsNotAWrongDigest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100000")
		w.Write([]byte("short"))
	}))
	defer srv.Close()
	_, err := fetchFrom(context.Background(), srv.Client(), srv.URL, Fast)
	if err == nil || errors.Is(err, ErrDigest) {
		t.Errorf("a body cut short: %v", err)
	}
}

// realModel returns the pinned fast model: from the cache when it is there, from
// the network otherwise, and skips when neither is possible. Call it before a
// test moves the cache directory.
func realModel(t *testing.T) []byte {
	t.Helper()
	data, err := Cached(Fast)
	if err == nil {
		return data
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	data, err = Fetch(ctx, nil, Fast)
	if err != nil {
		t.Skipf("the pinned model is neither cached nor fetchable: %v", err)
	}
	if err := Store(Fast, data); err != nil {
		t.Logf("the model was not cached: %v", err)
	}
	return data
}

func TestThePinnedBytesAreAcceptedEverywhere(t *testing.T) {
	data := realModel(t)
	if err := Verify(Fast, data); err != nil {
		t.Fatalf("verify: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(data) }))
	defer srv.Close()
	got, err := fetchFrom(context.Background(), srv.Client(), srv.URL, Fast)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("fetchFrom: %d bytes, %v", len(got), err)
	}
	if _, err := Load(data); err != nil {
		t.Fatalf("load: %v", err)
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	// The empty quality is the fast one, for the store and for the read.
	if err := Store("", data); err != nil {
		t.Fatalf("store: %v", err)
	}
	got, err = Cached("")
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("cached: %d bytes, %v", len(got), err)
	}
}

func TestCachedReportsAnOpenThatFailsForAnotherReason(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	dir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	// A file where a directory of the path should be: ENOTDIR, which is not
	// "does not exist".
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(filepath.Dir(parent), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(parent, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Cached(Fast); err == nil || errors.Is(err, ErrAbsent) {
		t.Errorf("an open that failed: %v", err)
	}
}

func TestLoadEnforcesMaxBytesItself(t *testing.T) {
	_, err := Load(bytes.Repeat([]byte{1}, MaxBytes+1))
	if err == nil || !strings.Contains(err.Error(), "over the") {
		t.Errorf("a model over MaxBytes: %v", err)
	}
}

func TestLoadRefusesWhatIsNotAModel(t *testing.T) {
	_, err := Load([]byte("nope"))
	_, want := traineddata.Parse([]byte("nope"))
	if err == nil || want == nil || err.Error() != want.Error() {
		t.Errorf("Load says %v, Parse says %v", err, want)
	}
}

func TestNoCacheDirectoryIsAnErrorNotACurrentDirectoryCache(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("HOME", "")
	if _, err := Dir(); err == nil {
		t.Fatal("a cache directory was made up")
	}
	if _, err := Cached(Fast); err == nil || errors.Is(err, ErrAbsent) {
		t.Errorf("Cached: %v", err)
	}
	t.Chdir(t.TempDir())
	if err := Store(Fast, nil); err == nil || errors.Is(err, ErrDigest) {
		t.Errorf("Store without a directory: %v", err)
	}
}

func TestCachedReportsAFileItCannotRead(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	dir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	// A directory where the file should be: it opens, and cannot be read.
	if err := os.MkdirAll(filepath.Join(dir, cacheName(Fast)), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Cached(Fast); err == nil || errors.Is(err, ErrAbsent) {
		t.Errorf("an unreadable cache entry: %v", err)
	}
}

func TestStoreWritesWholeFilesAndSaysWhyItCannot(t *testing.T) {
	base := t.TempDir()
	// Success: the bytes land under the cache name and no part file stays.
	if err := store(filepath.Join(base, "a", "b"), Fast, []byte("data")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(base, "a", "b", cacheName(Fast)))
	if err != nil || string(got) != "data" {
		t.Fatalf("%q %v", got, err)
	}
	left, _ := filepath.Glob(filepath.Join(base, "a", "b", "*.part"))
	if len(left) != 0 {
		t.Errorf("part files left: %v", left)
	}
	// The directory cannot be made: a file is in the way.
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := store(filepath.Join(file, "sub"), Fast, []byte("x")); err == nil || !strings.Contains(err.Error(), "mkdir") {
		t.Errorf("a directory under a file: %v", err)
	}
	// The file cannot be written: the directory is read-only.
	ro := filepath.Join(base, "ro")
	if err := os.MkdirAll(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(ro, 0o700)
	if os.Geteuid() != 0 {
		if err := store(ro, Fast, []byte("x")); err == nil || strings.Contains(err.Error(), "rename") {
			t.Errorf("a read-only directory: %v, want the write to be what failed", err)
		}
	}
	// The rename cannot be done: a non-empty directory holds the final name.
	full := filepath.Join(base, "full")
	if err := os.MkdirAll(filepath.Join(full, cacheName(Fast), "inside"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := store(full, Fast, []byte("x")); err == nil {
		t.Error("a directory was replaced by a file")
	}
	left, _ = filepath.Glob(filepath.Join(full, "*.part"))
	if len(left) != 0 {
		t.Errorf("a failed store left %v", left)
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
