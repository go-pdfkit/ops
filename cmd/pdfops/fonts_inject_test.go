package main

import (
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

// escapeText is injective: no two distinct names print alike. The pairs are the
// adversarial ones, each a name that spells what another one escapes to.
func TestEscapeTextIsInjective(t *testing.T) {
	pairs := [][2]string{
		{`A\x20B`, "A B"},
		{`A\x5cB`, `A\B`},
		{`\\`, `\`},
		{`é`, "\u0085"},
		{`\x01`, "\x01"},
		{`\xff`, "\xff"},
		{`\U0001f600`, "\U0001F600‮"},
		{`\`, `\\`},
		{`a\`, `a\x`},
	}
	for _, p := range pairs {
		if a, b := escapeText(p[0]), escapeText(p[1]); a == b {
			t.Errorf("%q and %q both print as %q", p[0], p[1], a)
		}
	}
	if got := escapeText(`Lit\x20eral`); got != `Lit\\x20eral` {
		t.Errorf("escapeText(Lit\\x20eral) = %q", got)
	}
	// -set: the same, through the space it escapes and the tag strip.
	got := fontNames([]fontEntry{{names: []string{`A\x20B`, "A B"}}})
	if len(got) != 2 {
		t.Errorf("-set merged %q and %q: %q", `A\x20B`, "A B", got)
	}
}

// A cut name keeps a hash of the FULL name: two names that share their first
// 200 bytes stay two -set entries, and a name spelled like a cut one is never
// printed as one.
func TestACutNameIsDistinctAndUnforgeable(t *testing.T) {
	w := &fontWalker{escaped: map[string]string{}}
	pre := strings.Repeat("P", 200)
	a, b := w.keep(pre+"A"), w.keep(pre+"B")
	if a == b || len(a) > maxNameBytes || !isCut(a) || !isCut(b) {
		t.Fatalf("keep: %q, %q", a, b)
	}
	if set := fontNames([]fontEntry{{names: []string{a, b}}}); len(set) != 2 {
		t.Errorf("two names sharing 200 bytes gave %d -set entries: %q", len(set), set)
	}
	if w.keep(pre+"A") != a {
		t.Error("the tag is not a function of the full name")
	}
	if got := w.show(a); !strings.Contains(got, `\cut:`) || strings.Contains(got, "\x00") {
		t.Errorf("show of a cut name = %q", got)
	}
	const h = "0123456789abcdef0123456789abcdef"
	for s, want := range map[string]bool{
		"": false, "\x00cut:ab": false, "ab": false, "x\x00cut:" + h: true,
		"\x00cut:" + h: true, "\x00cut:0123456789abcdef0123456789abcdeg": false, "x\x01cut:" + h: false,
		"\x00cut:" + h + "!": false, "\x00cut:0123456789abcdef": false,
	} {
		if isCut(s) != want {
			t.Errorf("isCut(%q) = %t", s, !want)
		}
	}
	// real names that look like a tag
	shown := map[string]string{}
	for _, real := range []string{
		"Font...(cut)",
		`Font\cut:` + h,
		"Font\x00cut:" + h,
		"Font\x00cut:" + h + strings.Repeat("z", 200),
	} {
		k := w.keep(real)
		s := w.show(k)
		if prev, dup := shown[s]; dup {
			t.Errorf("%q and %q both print as %q", prev, real, s)
		}
		shown[s] = real
		if strings.HasSuffix(real, h) && strings.Count(s, `\cut:`) == 1 && !strings.Contains(s, `\\cut:`) && !strings.Contains(s, `\x00cut:`) {
			t.Errorf("a real name %q prints as a genuine cut: %q", real, s)
		}
	}
	// the genuine cut and the real name spelled like it differ
	genuine := w.show(w.keep(pre))
	if lookalike := w.show(w.keep(genuine)); lookalike == genuine {
		t.Errorf("the printed form of a cut name is forgeable: %q", genuine)
	}
}

// The "Encoding" suffix is taken off BEFORE the name is cut, so a name that ends
// in a tag and then "Encoding" is not turned into a genuine cut by the trim: it
// is tagged, and prints its own tag after the one it spells.
func TestAForgedTagInTheEncodingColumnIsRetagged(t *testing.T) {
	const h = "0123456789abcdef0123456789abcdef"
	// #00 is a NUL in a PDF name.
	forged := "Foo#00cut:" + h + "Encoding"
	for _, enc := range []string{"/Encoding /" + forged, "/Encoding << /BaseEncoding /" + forged + " >>"} {
		doc, err := reader.Open(rawPDF("<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
			"<< /Type /Page /Parent 2 0 R /Resources << /Font << /F 4 0 R >> >> >>",
			"<< /Type /Font /Subtype /Type1 /BaseFont /A "+enc+" >>"))
		if err != nil {
			t.Fatal(err)
		}
		rows, err := walkFonts(doc, 1, 0)
		if err != nil || len(rows) != 1 {
			t.Fatalf("%s: rows=%d err=%v", enc, len(rows), err)
		}
		got := rows[0].Encoding
		spelled := "Foo\x00cut:" + h
		if want := escapeText(spelled) + `\cut:` + tagOf(spelled); got != want {
			t.Errorf("%s: Encoding = %q, want %q", enc, got, want)
		}
		if got == `Foo\cut:`+h {
			t.Errorf("%s: a forged tag prints as a genuine cut: %q", enc, got)
		}
	}
	// A name that is exactly a cut name plus "Encoding" prints differently from
	// the cut name without it.
	w := &fontWalker{escaped: map[string]string{}}
	plain := w.show(w.keep("Foo\x00cut:" + h))
	trimmed := w.show(w.keep(strings.TrimSuffix("Foo\x00cut:"+h+"Encoding", "Encoding")))
	if plain != trimmed {
		t.Errorf("the same name prints as %q and %q", plain, trimmed)
	}
}
