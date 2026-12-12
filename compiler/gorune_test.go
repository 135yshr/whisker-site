package compiler_test

import (
	"strings"
	"testing"
)

// Go's rune is a Rune. An Int where Go wants a rune, and a rune used where Go
// wants an Int, are refused before anything is built, with how to rewrite
// them. This goes through the real loader.
func TestGoRuneAndIntDoNotMeetAndTheErrorSaysHowToRewrite(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{
			"an Int for a rune",
			"import go \"unicode\"\nprint(unicode.isUpper(65))\n",
			"Argument 1: expected Rune but got Int; Go's rune is a Rune here: write 'A', or intToRune(n) and match the Option",
		},
		{
			"a rune result used as an Int",
			"import go \"unicode\"\nprint(unicode.toUpper('a') + 1)\n",
			"runeToInt",
		},
		{
			"a rune for a byte",
			"import go \"strconv\"\nprint(strconv.unquoteChar(\"x\", 'a'))\n",
			"Argument 2: expected Int but got Rune; runeToInt(c) gives the Int",
		},
		{
			"an Int for a named Go rune",
			"import go \"github.com/135yshr/whisker/testdata/gopkg/runepkg\"\nprint(runepkg.takeLetter(1))\n",
			"Argument 1: expected runepkg.Letter but got Int; Go's rune is a Rune here: write 'A', or intToRune(n) and match the Option",
		},
		{
			"an Int pattern on a named Go rune",
			"import go \"github.com/135yshr/whisker/testdata/gopkg/runepkg\"\nmatch runepkg.makeLetter() {\n  76 => print(1)\n  _ => print(0)\n}\n",
			"The pattern 76 is an Int, but what is matched is a Rune",
		},
		{
			"an Int range on a named Go rune",
			"import go \"github.com/135yshr/whisker/testdata/gopkg/runepkg\"\nmatch runepkg.makeLetter() {\n  65..90 => print(1)\n  _ => print(0)\n}\n",
			"The range 65..90 is of Int, but what is matched is a Rune",
		},
		{
			"an Int for a held method's rune",
			"import go \"unicode\"\nupper := unicode.turkishCase.toUpper\nprint(upper(97))\n",
			"Argument 1: expected Rune but got Int",
		},
		{
			"an Int for a held method's named rune",
			"import go \"github.com/135yshr/whisker/testdata/gopkg/runepkg\"\ng := runepkg.makeGlyph()\nhas := g.has\nprint(has(103))\n",
			"Argument 1: expected runepkg.Letter but got Int",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := whiskerCompiler().CompileToGo(tt.src, "p.wsk")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want an error with %q", err, tt.want)
			}
		})
	}
}
