package goreader_test

import (
	"strings"
	"testing"
)

// A rune is not read yet: it is a code point of its own type, which the model
// does not have a reading for. A function with one as a parameter, a result or
// a local is refused, and says so. An int32 is still read as the number it is.
func TestAFunctionWithARuneIsRefused(t *testing.T) {
	r := newReader(t, map[string]string{
		"rn/rn.go": "package rn\n\n" +
			"func Param(r rune) int { return 1 }\n" +
			"func Result(n int) rune { return 'a' }\n" +
			"func Local(n int) int {\n\tr := 'a'\n\tif n > 0 {\n\t\treturn 1\n\t}\n\treturn n + int(r)\n}\n" +
			"func Literal(n int) bool { return n == 'a' }\n" +
			"func Int32(n int32) int32 { return n + 1 }\n",
	})
	for _, name := range []string{"Param", "Result", "Local", "Literal"} {
		_, rej := r.Read(module+"/rn", name)
		if rej == nil || !strings.Contains(rej.Error(), "a rune is not read yet") {
			t.Errorf("%s: got %v, want the reason \"a rune is not read yet\"", name, rej)
		}
	}
	if _, rej := r.Read(module+"/rn", "Int32"); rej != nil {
		t.Errorf("an int32 is a number and is read: %v", rej)
	}
}
