// Copyright (c) 2026, the go-pdfkit/ops authors
// All rights reserved.
//
// SPDX-License-Identifier: BSD-3-Clause

package ops

// maxTreeNodes is what one walk of a PDF tree (a number tree, a name tree) may
// spend in visits and entries together.
//
// ⛔ A depth bound alone is not a bound. A node may name the next one four
// times, so a tree 32 deep has 4^32 visits for a few hundred bytes of file
// (780 bytes, 1.26 GB measured in round 12), and one array shared by every
// node is read once per node. Every walk of a tree in this package therefore
// takes ONE budget, spends it on each node and each entry, and stops when it
// is gone.
const maxTreeNodes = 1 << 16

// spendTree takes one unit from a walk's budget and says whether there was one.
func spendTree(budget *int) bool {
	if *budget <= 0 {
		return false
	}
	*budget--
	return true
}
