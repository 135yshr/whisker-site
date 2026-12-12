package cli

import (
	"strings"
	"testing"
)

// A Rune holds any int32, so the solver may answer one that is no code point,
// such as -1, which no rune literal writes. The counterexample is still one:
// it is run in Go on that Rune, not on the Int of the same number, which the
// function would not take.
func TestARuneThatIsNoCodePointIsRunInGoAsARune(t *testing.T) {
	needZ3(t)
	offlineGo(t)
	path := calcApp(t, "fn code(c Rune) Int\n  ensures result >= 0\n{\n  calc.max(runeToInt(c), runeToInt(c))\n}\n")
	out, errs, code := verifyIn(t, path)
	if code != 1 || !strings.Contains(out, "counterexample: code (c = -") || !strings.Contains(out, "  breaks: ensures result >= 0\n") {
		t.Fatalf("code %d\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}
}
