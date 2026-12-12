package verify

import (
	"fmt"
	"strings"
	"testing"

	"github.com/135yshr/whisker/pkg/token"
)

var runeParams = []Param{
	{Name: "c", Sym: "c", Sort: "(_ BitVec 32)", Bits: 32, Signed: true, Rune: true},
	{Name: "d", Sym: "d", Sort: "(_ BitVec 32)", Bits: 32, Signed: true, Rune: true},
	{Name: "e", Sym: "e", Sort: "(_ BitVec 32)", Bits: 32, Signed: true, Rune: true},
}

// A placeholder for a Rune that is no code point is a code point of plane 16,
// and a Rune of the model's may be one too. The placeholder is never one of
// those, so the run can tell the two apart: every code point a placeholder can
// be is tried as d.
func TestARunePlaceholderIsNoRuneOfTheModel(t *testing.T) {
	for d := firstRunePlaceholder; d <= lastRunePlaceholder; d++ {
		m := parseModel(fmt.Sprintf("((c #xffffffff) (d #x%08x) (e #x00000061))", d))
		args, _, runes := modelArgs(runeParams, m)
		if len(runes) != 1 {
			t.Fatalf("d=%U: got %d placeholders, want 1", d, len(runes))
		}
		for p := range runes {
			if p == d {
				t.Fatalf("the placeholder for -1 is d, %U: %v", d, args)
			}
			if n := strings.Count(strings.Join(args, " "), token.QuoteRune(p)); n != 1 {
				t.Fatalf("d=%U: the placeholder %U is written %d times: %v", d, p, n, args)
			}
		}
		if args[1] != token.QuoteRune(d) {
			t.Fatalf("d=%U is written %s", d, args[1])
		}
	}
}

// Two Runes that are no code point get two placeholders, both past a Rune of
// the model's that is the first code point of the plane.
func TestRunePlaceholdersStepOverTheModelsRunes(t *testing.T) {
	m := parseModel("((c #xffffffff) (d #x00100000) (e #x0000d800))")
	args, _, runes := modelArgs(runeParams, m)
	want := map[rune]rune{0x100001: -1, 0x100002: 0xD800}
	if fmt.Sprint(runes) != fmt.Sprint(want) {
		t.Fatalf("runes = %v, want %v", runes, want)
	}
	if got := strings.Join(args, ", "); got != `'\u{100001}', '\u{100000}', '\u{100002}'` {
		t.Fatalf("args = %s", got)
	}
}

// When every code point of plane 16 is a Rune of the model's, no placeholder
// is left: the Rune is written as one the model has too, which the run finds
// twice and refuses (compiler.RunCall), so nothing is run with it in the wrong
// place.
func TestARunePlaceholderWithThePlaneFullIsWrittenTwice(t *testing.T) {
	taken := map[rune]bool{}
	for r := firstRunePlaceholder; r <= lastRunePlaceholder; r++ {
		taken[r] = true
	}
	src := &sourceOut{taken: taken}
	if got := src.runeSource(-1); got != token.QuoteRune(lastRunePlaceholder) {
		t.Fatalf("runeSource = %s", got)
	}
	if src.runes[lastRunePlaceholder] != -1 {
		t.Fatalf("runes = %v", src.runes)
	}
}
