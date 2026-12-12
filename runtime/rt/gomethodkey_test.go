package rt_test

import (
	"strings"
	"testing"
	"unicode"

	"github.com/135yshr/whisker/runtime/rt"
)

func TestMethodKeyNamesAMethodOfTheGoValueAValueCameFrom(t *testing.T) {
	held := rt.FromGo(strings.NewReader("x"))
	if got := rt.MethodKey(held, "readRune"); got != "strings.Reader.readrune" {
		t.Errorf("a held pointer: %q", got)
	}
	named := rt.FromGo(unicode.TurkishCase)
	if got := rt.MethodKey(named, "to_upper"); got != "unicode.SpecialCase.toupper" {
		t.Errorf("a named slice: %q", got)
	}
	if got := rt.MethodKey(rt.NewInt(1), "x"); got != "" {
		t.Errorf("a plain value: %q", got)
	}
}
