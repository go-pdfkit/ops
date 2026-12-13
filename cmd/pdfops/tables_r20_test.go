// Copyright (c) 2026, the go-pdfkit/ops authors
// All rights reserved.
//
// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"bytes"
	"compress/zlib"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

func r20Deflate(b []byte) []byte {
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	_, _ = zw.Write(b)
	_ = zw.Close()
	return buf.Bytes()
}

// A page whose content the delivery ceiling refuses is not "a page that cannot
// be read": the verb fails with that error instead of listing it and exiting 0.
func TestTablesVerbAbortsOnACeilingRefusal(t *testing.T) {
	w := reader.NewWriter("1.7")
	pagesRef := w.Reserve()
	bomb := w.Add(&reader.Stream{
		Dict: reader.Dict{"Filter": reader.Array{reader.Name("FlateDecode"), reader.Name("FlateDecode")}},
		Raw:  r20Deflate(r20Deflate(make([]byte, 64<<20))),
	})
	page := w.Add(reader.Dict{
		"Type": reader.Name("Page"), "Parent": pagesRef,
		"MediaBox": reader.Array{reader.Integer(0), reader.Integer(0),
			reader.Integer(200), reader.Integer(200)},
		"Contents": bomb,
	})
	w.Put(pagesRef, reader.Dict{"Type": reader.Name("Pages"),
		"Kids": reader.Array{page}, "Count": reader.Integer(1)})
	root := w.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef})
	out, err := w.Finish(reader.Dict{"Root": root})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "bomb.pdf")
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := exec("tables", path)
	if code == 0 || !strings.Contains(errOut, "page 1") {
		t.Errorf("a refused page: exit %d, stderr %q", code, errOut)
	}
}
