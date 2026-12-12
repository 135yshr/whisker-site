package leanexport_test

import (
	"strings"
	"testing"
)

// A Rune holds any int32 and a Lean Char only a code point, so a function that
// has a Rune in it is left out, with the reason: a theorem about Chars would not
// be one about every Rune.
func TestARuneIsNotExported(t *testing.T) {
	for name, src := range map[string]string{
		"param":  "fn isLower(c Rune) Bool {\n  c >= 'a' && c <= 'z'\n}\n",
		"result": "fn f() Rune { 'a' }\n",
		"match":  "fn k(c Rune) Int {\n  match c {\n    'a' => 1\n    _ => 3\n  }\n}\n",
		// A Rune that only the body holds: Lean would read the tuple's other
		// part as a Nat, and 1 - 2 would be 0.
		"tuple in a binding": "fn f() Bool {\n  p := ('a', 1 - 2)\n  match p {\n    (c, n) => n < 0\n  }\n}\n",
		"list from a string": "fn g(s String) Int {\n  len(toRunes(s))\n}\n",
		"lambda parameter":   "fn h(xs List[Int]) Int {\n  isA := fn(c Rune) { c == 'a' }\n  len(xs)\n}\n",
	} {
		r := export(t, src, withTheorems)
		if len(r.Exported) != 0 || len(r.Skipped) == 0 || !strings.Contains(r.Skipped[0].Reason, "a Rune holds any int32") {
			t.Errorf("%s: exported %v, skipped %+v", name, r.Exported, r.Skipped)
		}
	}
}
