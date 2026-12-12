package checker_test

import (
	"strings"
	"testing"
)

// A Go package is imported by its path, with or without a name of its own.
func TestGoPackagesAreImported(t *testing.T) {
	src := "import go \"os\"\nimport go \"net/http\"\nimport go j \"encoding/json\"\nprint(1)\n"
	if _, errs := check(t, src); len(errs) > 0 {
		t.Errorf("%q: %v", src, errs)
	}
}

// The extra conversions are not builtins: the core has parseInt, parseFloat,
// toString, toFloat and truncate. Writing one of the others says what to write.
func TestWhiskerRefusesTheConversionsOutsideTheCore(t *testing.T) {
	tests := []struct {
		src  string
		want string
	}{
		{`print(to_int("4"))`, `to_int is not part of Whisker: parseInt(s) reads text, truncate(x) drops the fraction of a Float`},
		{`print(to_bytes("a"))`, `to_bytes is not part of Whisker: write toBytes(s)`},
		{`print(to_runes("a"))`, `to_runes is not part of Whisker: write toRunes(s)`},
		{`print(round(2.5, 0))`, `round is not part of Whisker: rounding is Go's: import go "math" and write math.round(x)`},
		{`print(map([1.5], round))`, `round is not part of Whisker: rounding is Go's: import go "math" and write math.round(x)`},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			_, errs := check(t, tt.src)
			if len(errs) == 0 || !strings.Contains(errs[0].Message, "undefined variable") || !strings.Contains(errs[0].Message, tt.want) {
				t.Fatalf("got %v, want an undefined name saying %q", errs, tt.want)
			}
		})
	}
}

// A program that defines a name of its own is unaffected.
func TestAProgramMayStillDefineRound(t *testing.T) {
	if _, errs := check(t, "fn round(x Int) Int { x }\nprint(round(2))\n"); len(errs) > 0 {
		t.Errorf("a function named round: %v", errs)
	}
}

// The seven conversions are still there.
func TestTheSevenConversionsAreStillBuiltins(t *testing.T) {
	src := "print(parseInt(\"4\"))\nprint(parseFloat(\"4.5\"))\nprint(toString(4))\nprint(toFloat(4))\nprint(truncate(4.5))\nprint(toUInt(4))\nprint(toInt(4u))\n"
	if _, errs := check(t, src); len(errs) > 0 {
		t.Errorf("got %v", errs)
	}
}
