package gotable_test

import (
	"strings"
	"testing"
)

// The compiled program refuses an Int where Go wants a rune, and a Rune where
// Go wants a number, before it runs, in these words. The playground has no
// signatures to check against, so it refuses them when the call is made, in the
// same words.
func TestPlaygroundRefusesAnIntWhereGoWantsARuneAndTheOtherWayAround(t *testing.T) {
	const wantRune = "Argument 1: expected Rune but got Int; Go's rune is a Rune here: write 'A', or intToRune(n) and match the Option"
	tests := []struct{ imports, call, want string }{
		{`import go "unicode"`, `unicode.isUpper(65)`, wantRune},
		{`import go "unicode"`, `unicode.toUpper(97)`, wantRune},
		{`import go "unicode"`, `unicode.toUpper(55296)`, wantRune},
		{`import go "unicode"`, `65 |> unicode.isUpper`, wantRune},
		{`import go "unicode/utf8"`, `utf8.runeLen(65)`, wantRune},
		{`import go "strconv"`, `strconv.unquoteChar("x", 'a')`, "Argument 2: expected Int but got Rune; runeToInt(c) gives the Int"},
		{`import go "strconv"`, `strconv.itoa('a')`, "Argument 1: expected Int but got Rune; runeToInt(c) gives the Int"},
		// A name written in another case is the Go name it finds, and is
		// checked as that one.
		{`import go "unicode"`, `unicode.isupper(65)`, wantRune},
		// A method held as a value is checked when it is called.
		{`import go "unicode"`, `unicode.turkishCase.toUpper |> fn(upper) { upper(97) }`, wantRune},
	}
	for _, tt := range tests {
		out, err := run(t, tt.imports+"\nprint("+tt.call+")\n")
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: printed %q, error %v; want an error with %q", tt.call, out, err, tt.want)
		}
	}
	// What is allowed stays allowed.
	for _, ok := range []string{`unicode.isUpper('A')`, `unicode.isUpper(intToRune(65) |> unwrapOr('x'))`, `unicode.turkishCase.toUpper |> fn(upper) { upper('i') }`} {
		if out, err := run(t, `import go "unicode"`+"\nprint("+ok+")\n"); err != nil {
			t.Errorf("%s: printed %q, error %v", ok, out, err)
		}
	}
	// What a name written in another case answers is read as the Go name it
	// finds answers: toupper is ToUpper, which answers a rune.
	if out, err := run(t, `import go "unicode"`+"\nprint(unicode.toupper('a'))\n"); err != nil || out != "A\n" {
		t.Errorf("unicode.toupper('a'): printed %q, error %v; want A", out, err)
	}
}
