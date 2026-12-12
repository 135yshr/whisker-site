package checker_test

import (
	"strings"
	"testing"
)

// A pattern is of the type of what is matched: an Int against a Rune would
// never match at run time, and a proof that said it did would be wrong.
func TestRunePatternsAreOfTheScrutineesType(t *testing.T) {
	for name, tc := range map[string]struct{ src, want string }{
		"int literal on a Rune":  {"fn f(c Rune) Int {\n  match c {\n    97 => 1\n    _ => 0\n  }\n}\n", "The pattern 97 is an Int, but what is matched is a Rune; write 'a', or match on runeToInt(c)"},
		"rune literal on an Int": {"fn f(n Int) Int {\n  match n {\n    'a' => 1\n    _ => 0\n  }\n}\n", "The pattern 'a' is a Rune, but what is matched is an Int; write 97, or match on intToRune(n)"},
		"mixed range":            {"fn f(c Rune) Int {\n  match c {\n    'a'..100 => 1\n    _ => 0\n  }\n}\n", "The range 'a'..100 mixes a Rune and an Int"},
		"int range on a Rune":    {"fn f(c Rune) Int {\n  match c {\n    1..9 => 1\n    _ => 0\n  }\n}\n", "The range 1..9 is of Int, but what is matched is a Rune"},
		"rune range on an Int":   {"fn f(n Int) Int {\n  match n {\n    'a'..'z' => 1\n    _ => 0\n  }\n}\n", "The range 'a'..'z' is of Rune, but what is matched is an Int"},
		// The low end's type is not a scalar, so only the high end says
		// what the range is of; it is checked all the same.
		"rune high end on an Int": {"fn f(n Int, lo List[Int]) Int {\n  match n {\n    lo..'z' => 1\n    _ => 0\n  }\n}\n", "The range lo..'z' is of Rune, but what is matched is an Int"},
	} {
		errs := wskCheck(t, tc.src)
		if !strings.Contains(messages(errs), tc.want) {
			t.Errorf("%s: errors %q, want %q", name, messages(errs), tc.want)
		}
	}
	ok := "fn f(c Rune) Int {\n  match c {\n    'a'..'z' => 1\n    'A' => 2\n    _ => 0\n  }\n}\nfn g(n Int) Int {\n  match n {\n    1..9 => 1\n    10 => 2\n    _ => 0\n  }\n}\n"
	if errs := wskCheck(t, ok); len(errs) > 0 {
		t.Errorf("errors on matching patterns: %v", errs)
	}
}
