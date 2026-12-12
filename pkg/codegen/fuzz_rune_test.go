package codegen_test

import (
	"strings"
	"testing"
)

// A Rune parameter is fuzzed as a Go int32, seeded with int32 literals, made a
// code point by FuzzRune and boxed with NewRune; the report writes it as U+0061.
func TestAFuzzParameterMayBeARune(t *testing.T) {
	_, tests := generateFuzz(t, "fn fuzzR(c Rune) {\n  seed('a')\n  assert(c == c)\n}\n")
	for _, want := range []string{"f.Add(int32(97))", "c_raw int32", "rt.NewRune(rt.FuzzRune(c_raw))", "c=%U", "rt.FuzzRune(c_raw), __"} {
		if !strings.Contains(tests, want) {
			t.Errorf("missing %q in:\n%s", want, tests)
		}
	}
}
