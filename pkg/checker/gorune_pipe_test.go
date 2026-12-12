package checker_test

import (
	"strings"
	"testing"
)

// A pipe into a Go function is a call of it, so it has the type the call has:
// `'a' |> unicode.toUpper` is a Rune, and not an Int or a Dynamic.
func TestAPipeIntoAGoFunctionHasTheTypeOfTheCall(t *testing.T) {
	for name, tc := range map[string]struct{ src, want string }{
		"into an Int":    {"n Int := 'a' |> unicode.toUpper\n", "Rune"},
		"into a Rune":    {"c Rune := 'a' |> unicode.toUpper\n", ""},
		"result is used": {"x := 'a' |> unicode.toUpper\nn := x + 1\n", "Cannot add Rune and Int"},
		"a bool":         {"b Bool := 'a' |> unicode.isUpper\n", ""},
	} {
		_, errs := goCheck(t, "import go \"unicode\"\n"+tc.src, runeGo)
		got := messages(errs)
		if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}
