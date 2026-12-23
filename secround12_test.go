// Copyright (c) 2026, the go-pdfkit/ops authors
// All rights reserved.
//
// SPDX-License-Identifier: BSD-3-Clause

package ops

import (
	"bytes"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

// r12Labelled is a file of n pages whose catalogue has the given /PageLabels
// value, followed by extra objects.
func r12Labelled(n int, labels, extra string) []byte {
	var f bytes.Buffer
	f.WriteString("%PDF-1.7\n1 0 obj<</Type/Catalog/Pages 2 0 R/PageLabels " + labels + ">>endobj\n")
	var kids bytes.Buffer
	for i := 0; i < n; i++ {
		fmt.Fprintf(&kids, "%d 0 R ", 100+i)
	}
	f.WriteString("2 0 obj<</Type/Pages/Count " + fmt.Sprint(n) + "/Kids[" + kids.String() + "]>>endobj\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&f, "%d 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 10 10]>>endobj\n", 100+i)
	}
	f.WriteString(extra)
	f.WriteString("trailer<</Root 1 0 R>>\n")
	return f.Bytes()
}

// r12Labels opens the file and returns its labels, with the time and the bytes
// allocated reading them.
func r12Labels(t *testing.T, file []byte) ([]string, time.Duration, uint64) {
	t.Helper()
	d, err := Open(file)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	labels := d.PageLabels()
	wall := time.Since(start)
	runtime.ReadMemStats(&after)
	return labels, wall, after.TotalAlloc - before.TotalAlloc
}

// A negative key starts at page zero by arithmetic, not by counting up to it.
func TestR12PageLabelNegativeKey(t *testing.T) {
	for _, key := range []int64{-1, -1_600_000_000} {
		labels, wall, _ := r12Labels(t, r12Labelled(2, fmt.Sprintf("<</Nums[%d <</S/D>>]>>", key), ""))
		if len(labels) != 2 || labels[0] != "1" || labels[1] != "2" {
			t.Fatalf("key %d: labels %q", key, labels)
		}
		if wall > 2*time.Second {
			t.Fatalf("key %d: %v", key, wall)
		}
	}
}

// A large /St in a letter style stays a short label.
func TestR12PageLabelLetterStart(t *testing.T) {
	labels, _, alloc := r12Labels(t, r12Labelled(20, "<</Nums[0 <</S/a/St 26000000>>]>>", ""))
	if len(labels) != 20 {
		t.Fatalf("%d labels", len(labels))
	}
	for i, l := range labels {
		if len(l) > 16 {
			t.Fatalf("label %d is %d bytes", i, len(l))
		}
	}
	if alloc > 8<<20 {
		t.Fatalf("%d bytes allocated for 20 labels", alloc)
	}
}

func TestR12LettersAreBounded(t *testing.T) {
	if got := letters(maxLetterNumber); len(got) != 256 {
		t.Fatalf("at the bound: %d letters", len(got))
	}
	if got := letters(maxLetterNumber + 1); got != fmt.Sprint(maxLetterNumber+1) {
		t.Fatalf("past the bound: %q", got)
	}
	if n, ok := fromLetters(strings.Repeat("Z", 256)); !ok || n != maxLetterNumber {
		t.Fatalf("at the bound: %d %v", n, ok)
	}
	if n, ok := fromLetters(strings.Repeat("A", 257)); ok {
		t.Fatalf("past the bound: %d accepted", n)
	}
}

// A number tree whose every node names the next one four times costs 4^levels
// visits without a visit bound.
func TestR12PageLabelTreeFanOut(t *testing.T) {
	const fan, levels = 4, 14
	var extra bytes.Buffer
	for l := 0; l < levels; l++ {
		num := 10 + l
		if l == levels-1 {
			fmt.Fprintf(&extra, "%d 0 obj<</Nums[0 <</S/D>>]>>endobj\n", num)
			break
		}
		fmt.Fprintf(&extra, "%d 0 obj<</Kids[%s]>>endobj\n", num, strings.Repeat(fmt.Sprintf("%d 0 R ", num+1), fan))
	}
	_, wall, alloc := r12Labels(t, r12Labelled(1, "10 0 R", extra.String()))
	if wall > 5*time.Second || alloc > 256<<20 {
		t.Fatalf("%v, %d bytes", wall, alloc)
	}
}

// The visit budget is spent by every /Nums pair and refuses once empty.
func TestR12SpendTree(t *testing.T) {
	b := 2
	if !spendTree(&b) || !spendTree(&b) || spendTree(&b) || b != 0 {
		t.Fatalf("budget %d", b)
	}
	if spendTree(&b) || b != 0 {
		t.Fatalf("an empty budget went to %d", b)
	}
}
