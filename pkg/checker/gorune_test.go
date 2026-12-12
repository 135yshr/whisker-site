package checker_test

import (
	"strings"
	"testing"

	"github.com/135yshr/whisker/pkg/types"
)

var runeGo = fakeGo{
	"unicode.isUpper":   goFn("unicode", "IsUpper", types.GoFunc{Params: []types.GoParam{{Type: types.RuneType{}, Go: "rune"}}, Results: []types.Type{types.BoolType{}}}),
	"unicode.toUpper":   goFn("unicode", "ToUpper", types.GoFunc{Params: []types.GoParam{{Type: types.RuneType{}, Go: "rune"}}, Results: []types.Type{types.RuneType{}}}),
	"strings.lenOfRune": goFn("strings", "LenOfRune", types.GoFunc{Params: []types.GoParam{prm(tInt)}, Results: []types.Type{tInt}}),
}

func runeErrs(t *testing.T, pkg, expr string) string {
	t.Helper()
	_, errs := goCheck(t, "import go \""+pkg+"\"\nx := "+expr+"\n", runeGo)
	return messages(errs)
}

// A Go rune is a Rune. An Int where Go wants a rune, and a rune used as an
// Int, are refused with how to rewrite them.
func TestGoRuneIsARuneAndTheErrorSaysHowToRewrite(t *testing.T) {
	tests := []struct{ pkg, expr, want string }{
		{"unicode", "unicode.isUpper('A')", ""},
		{"unicode", "unicode.isUpper(65)", "Argument 1: expected Rune but got Int; Go's rune is a Rune here: write 'A', or intToRune(n) and match the Option"},
		{"unicode", "unicode.toUpper('a') + 1", "runeToInt"},
		{"strings", "strings.lenOfRune('a')", "Argument 1: expected Int but got Rune; runeToInt(c) gives the Int"},
		{"strings", "strings.lenOfRune(runeToInt('a'))", ""},
	}
	for _, tc := range tests {
		got := runeErrs(t, tc.pkg, tc.expr)
		if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.expr, got, tc.want)
		}
	}
}
