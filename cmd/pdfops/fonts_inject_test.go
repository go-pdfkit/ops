package main

import (
	"strings"
	"testing"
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
	for s, want := range map[string]bool{
		"": false, "\x00cut:ab": false, "ab": false, "x\x00cut:0123456789abcdef": true,
		"\x00cut:0123456789abcdef": true, "\x00cut:0123456789abcdeg": false, "x\x01cut:0123456789abcdef": false,
		"\x00cut:0123456789abcdef!": false,
	} {
		if isCut(s) != want {
			t.Errorf("isCut(%q) = %t", s, !want)
		}
	}
	// real names that look like a tag
	shown := map[string]string{}
	for _, real := range []string{
		"Font...(cut)",
		`Font\cut:0123456789abcdef`,
		"Font\x00cut:0123456789abcdef",
		"Font\x00cut:0123456789abcdef" + strings.Repeat("z", 200),
	} {
		k := w.keep(real)
		s := w.show(k)
		if prev, dup := shown[s]; dup {
			t.Errorf("%q and %q both print as %q", prev, real, s)
		}
		shown[s] = real
		if strings.HasSuffix(real, "0123456789abcdef") && strings.Count(s, `\cut:`) == 1 && !strings.Contains(s, `\\cut:`) && !strings.Contains(s, `\x00cut:`) {
			t.Errorf("a real name %q prints as a genuine cut: %q", real, s)
		}
	}
	// the genuine cut and the real name spelled like it differ
	genuine := w.show(w.keep(pre))
	if lookalike := w.show(w.keep(genuine)); lookalike == genuine {
		t.Errorf("the printed form of a cut name is forgeable: %q", genuine)
	}
}
