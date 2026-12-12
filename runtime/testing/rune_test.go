package rttesting

import (
	"testing"

	"github.com/135yshr/whisker/runtime/rt"
)

func runes(xs ...rune) []rt.Value {
	out := make([]rt.Value, len(xs))
	for i, x := range xs {
		out[i] = rt.NewRune(x)
	}
	return out
}

func TestGenForRune(t *testing.T) {
	g, ok := GenFor("rune")
	if !ok || g.Name != "rune" {
		t.Fatalf("GenFor(rune) = %v, %v", g.Name, ok)
	}
	lg, ok := GenFor("list[rune]")
	if !ok || lg.Generate == nil {
		t.Fatalf("GenFor(list[rune]) = %v, %v", lg.Name, ok)
	}
}

// The edge phase meets the code points where an encoding changes, in order,
// and nothing generated is ever a surrogate or past the last code point.
func TestRuneGenMeetsEdgesFirstAndIsAlwaysValid(t *testing.T) {
	edges := []rune{0, 'a', 0x7F, 0x80, 0xD7FF, 0xE000, 0xFFFF, 0x10000, 0x10FFFF}
	vals := genN(t, "rune", 8, 5000)
	for i, e := range edges {
		if got := vals[i].(*rt.Rune).Val; got != e {
			t.Errorf("input %d = %U, want %U", i, got, e)
		}
	}
	var ascii, bmp, astral bool
	for _, v := range vals {
		r := v.(*rt.Rune).Val
		if !rt.ValidRune(int64(r)) {
			t.Fatalf("generated %#x, which is no code point", r)
		}
		switch {
		case r < 0x80:
			ascii = true
		case r < 0x10000:
			bmp = true
		default:
			astral = true
		}
	}
	if !ascii || !bmp || !astral {
		t.Errorf("ranges met: ascii %v, bmp %v, astral %v", ascii, bmp, astral)
	}
}

func TestShrinkRuneTowardA(t *testing.T) {
	prop := func(a []rt.Value) *Failure { return failIf(a[0].(*rt.Rune).Val >= 'k') }
	got, _, _ := Shrink(prop, []Gen{RuneGen()}, runes(0x10FFFF), &Failure{Kind: FailAssert})
	if got[0].String() != "k" {
		t.Errorf("shrunk to %s, want k", got[0])
	}
	// What fails above the surrogates shrinks to the first code point that does.
	prop = func(a []rt.Value) *Failure { return failIf(a[0].(*rt.Rune).Val >= 0xE000) }
	got, _, _ = Shrink(prop, []Gen{RuneGen()}, runes(0x10FFFF), &Failure{Kind: FailAssert})
	if r := got[0].(*rt.Rune).Val; r != 0xE000 {
		t.Errorf("shrunk to %#x, want 0xe000", r)
	}
}

func TestShrinkRuneNeverASurrogateAndAlwaysNearer(t *testing.T) {
	dist := func(r rune) int64 {
		if r < 'a' {
			return int64('a' - r)
		}
		return int64(r - 'a')
	}
	for _, x := range []rune{0, 1, 'b', 'z', 0x7F, 0xD7FF, 0xE000, 0xFFFF, 0x10000, 0x10FFFF} {
		for _, c := range shrinkRune(x) {
			if !rt.ValidRune(int64(c)) {
				t.Errorf("shrinkRune(%#x) gave %#x, no code point", x, c)
			}
			if dist(c) >= dist(x) {
				t.Errorf("shrinkRune(%#x) gave %#x, not nearer a", x, c)
			}
		}
	}
	if len(shrinkRune('a')) != 0 {
		t.Error("a shrinks to nothing")
	}
}

// A failure report shows a Rune that cannot be seen, NUL among the edges, as a
// rune literal is written; one that can be seen is shown as it was.
func TestAFailureShowsARuneThatCannotBeSeenEscaped(t *testing.T) {
	for _, tc := range []struct {
		r    rune
		want string
	}{
		{0, `c = '\u{0}'`},
		{'\n', `c = '\n'`},
		{' ', `c = ' '`},
		{0x200B, `c = '\u{200b}'`},
		{'k', `c = k`},
		{'字', `c = 字`},
	} {
		if got := formatArgs([]string{"c"}, runes(tc.r)); got != tc.want {
			t.Errorf("%U: got %q, want %q", tc.r, got, tc.want)
		}
	}
	// In a list, and in a list in a list, too; other elements print as before.
	nested := rt.NewList(rt.NewRune('a'), rt.NewRune(0), rt.NewList(rt.NewRune('\n')), rt.NewString("s"))
	if got, want := formatArgs([]string{"cs"}, []rt.Value{nested}), `cs = [a, '\u{0}', ['\n'], s]`; got != want {
		t.Errorf("a list: got %q, want %q", got, want)
	}
	if got := rt.NewRune(0).String(); got != "\x00" {
		t.Errorf("String() of NUL = %q, want it unchanged", got)
	}
}
