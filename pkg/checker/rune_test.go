package checker_test

import (
	"strings"
	"testing"
)

func TestRuneChecks(t *testing.T) {
	src := `fn isLower(c Rune) Bool { c >= 'a' && c <= 'z' }
fn kind(c Rune) String {
	match c {
		'a' => "a"
		'b'..'z' => "lower"
		_ => "other"
	}
}
a Rune := 'x'
b Bool := a == 'x'
c Bool := a != 'y'
d Bool := a < 'z'
e List[Rune] := toRunes("hello")
f Int := runeToInt('a')
g Option[Rune] := intToRune(97)
h String := runesToString(e)
i String := toString('a')
`
	if errs := wskCheck(t, src); len(errs) > 0 {
		t.Errorf("errors: %v", errs)
	}
}

func TestRuneNeverMixes(t *testing.T) {
	for name, tc := range map[string]struct{ src, want string }{
		"add":         {"x := 'a' + 'b'\n", "Cannot add Rune and Rune; a Rune is a code point, not a number: write runeToInt(c)"},
		"add int":     {"x := 'a' + 1\n", "Cannot add Rune and Int; a Rune is not an Int: write runeToInt(c)"},
		"add int rev": {"x := 1 + 'a'\n", "Cannot add Int and Rune; a Rune is not an Int: write runeToInt(c) to get its code point, or intToRune(n)"},
		"add string":  {"x := \"a\" + 'b'\n", "Cannot add String and Rune; a Rune is not text: write runesToString([c])"},
		"subtract":    {"x := 'b' - 'a'\n", "Cannot subtract Rune and Rune; a Rune is a code point, not a number: write runeToInt(c)"},
		"multiply":    {"x := 'b' * 2\n", "Cannot multiply Rune and Int"},
		"divide":      {"x := 'b' / 2\n", "Cannot divide Rune and Int"},
		"modulo":      {"x := 'b' % 2\n", "Cannot modulo Rune and Int"},
		"negate":      {"x := -'a'\n", "Cannot negate Rune; a Rune is a code point, not a number"},
		"compare int": {"x := 'a' < 97\n", "Cannot compare Rune and Int; a Rune is not an Int: write runeToInt(c)"},
		"equal int":   {"x := 'a' == 97\n", "Cannot compare Rune and Int"},
		"equal str":   {"x := 'a' == \"a\"\n", "Cannot compare Rune and String; a Rune is not text: write runesToString([c])"},
		"binding":     {"x Int := 'a'\n", "Rune"},
		"binding rev": {"x Rune := 97\n", "Int"},
	} {
		errs := wskCheck(t, tc.src)
		if !strings.Contains(messages(errs), tc.want) {
			t.Errorf("%s: errors %q, want %q", name, messages(errs), tc.want)
		}
	}
}

func TestRuneBuiltinArguments(t *testing.T) {
	for name, tc := range map[string]struct{ src, want string }{
		"toRunes":       {"x := toRunes(1)\n", "toRunes takes a String, but this is Int"},
		"runeToInt":     {"x := runeToInt(97)\n", "runeToInt takes a Rune, but this is Int"},
		"intToRune":     {"x := intToRune('a')\n", "intToRune takes an Int, but this is Rune"},
		"runesToString": {"x := runesToString([1, 2])\n", "runesToString takes a List[Rune], but this is List[Int]"},
		"result":        {"x Int := toRunes(\"a\")\n", "List[Rune]"},
		"option":        {"x Rune := intToRune(97)\n", "Option[Rune]"},
	} {
		errs := wskCheck(t, tc.src)
		if !strings.Contains(messages(errs), tc.want) {
			t.Errorf("%s: errors %q, want %q", name, messages(errs), tc.want)
		}
	}
}

func TestRuneIsNotADictKeyOrFuzzable(t *testing.T) {
	errs := wskCheck(t, "fn fuzzA(c Rune) {\n  assert(true)\n}\n")
	if len(errs) > 0 {
		t.Errorf("a Rune is fuzzable: %v", errs)
	}
	errs = wskCheck(t, "fn fuzzB(c List[Rune]) {\n  assert(true)\n}\n")
	if !strings.Contains(messages(errs), "Int, UInt, Rune, Float, String or Bool") {
		t.Errorf("errors %q", messages(errs))
	}
}

func TestRuneSeedsAreRunes(t *testing.T) {
	ok := "fn fuzzA(c Rune) {\n  seed('a')\n  assert(true)\n}\n"
	if errs := wskCheck(t, ok); len(errs) > 0 {
		t.Errorf("errors: %v", errs)
	}
	errs := wskCheck(t, "fn fuzzA(c Rune) {\n  seed(97)\n}\n")
	if !strings.Contains(messages(errs), "parameter c is Rune but this value is Int") {
		t.Errorf("errors %q", messages(errs))
	}
}

func TestLowercaseRuneNameSaysWhatToWrite(t *testing.T) {
	errs := wskCheck(t, "x := rune(65)\n")
	if !strings.Contains(messages(errs), "rune is gone: a code point is a Rune") {
		t.Errorf("errors %q", messages(errs))
	}
}
