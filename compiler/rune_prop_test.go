package compiler_test

import (
	"regexp"
	"strings"
	"testing"
)

// A property may take a Rune: it is run on code points, edges first, never on a
// surrogate, and a failure shrinks toward 'a'.
func TestPropTakesRune(t *testing.T) {
	pass := "fn propRuneOk(c Rune) {\n  n := runeToInt(c)\n  assert(n >= 0 && n <= 1114111)\n  assert(n < 55296 || n > 57343)\n  assertEq(intToRune(n), Some(c))\n}\n"
	out, failed := runPropsWith(t, whiskerCompiler(), "p_test.wsk", pass)
	if failed || !strings.Contains(out, "(100 cases)") {
		t.Fatalf("should pass:\n%s", out)
	}
	out, failed = runPropsWith(t, whiskerCompiler(), "p_test.wsk", "fn propSmall(c Rune) {\n  assert(c < 'k')\n}\n", "WHISKER_PROP_SEED=42")
	if !failed || !regexp.MustCompile(`c = k\b`).MatchString(out) {
		t.Fatalf("should fail and shrink c to k:\n%s", out)
	}
}

// The edge phase reaches the last code point.
func TestPropMeetsTheLastCodePoint(t *testing.T) {
	out, failed := runPropsWith(t, whiskerCompiler(), "p_test.wsk",
		"fn propNotLast(c Rune) {\n  assert(runeToInt(c) != 1114111)\n}\n", "WHISKER_PROP_SEED=1")
	if !failed || !strings.Contains(out, "falsified") {
		t.Fatalf("the last code point should be generated:\n%s", out)
	}
}

// A seed example of a property may be a Rune literal.
func TestPropSeedRune(t *testing.T) {
	out, failed := runPropsWith(t, whiskerCompiler(), "p_test.wsk",
		"fn propSeeded(c Rune) {\n  seed('x')\n  assert(c != 'x')\n}\n", "WHISKER_PROP_SEED=1")
	if !failed || !strings.Contains(out, "falsified by an example") {
		t.Fatalf("the example 'x' should fail first:\n%s", out)
	}
}

// A fuzz target may take a Rune, and a seed 'x' is a corpus entry reported by
// its code point.
func TestFuzzTakesRune(t *testing.T) {
	path := fuzzUIntFile(t, "fuzz_r.wsk", "fn fuzzRune(c Rune) {\n  seed('x')\n  assert(c != 'x')\n}\n")
	var err error
	out := captureStdio(t, func() { err = whiskerCompiler().RunFuzz(path, fuzzTime) })
	if err == nil {
		t.Fatalf("the seed 'x' should fail the target:\n%s", out)
	}
	if !strings.Contains(out, "c=U+0078") {
		t.Errorf("the report should name the input as U+0078:\n%s", out)
	}
	path = fuzzUIntFile(t, "fuzz_ok.wsk", "fn fuzzOk(c Rune) {\n  seed('a')\n  n := runeToInt(c)\n  assert(n < 55296 || n > 57343)\n  assert(n <= 1114111)\n}\n")
	out = captureStdio(t, func() { err = whiskerCompiler().RunFuzz(path, fuzzTime) })
	if err != nil {
		t.Fatalf("fuzz run failed: %v\n%s", err, out)
	}
}
