package token_test

import (
	"strings"
	"testing"

	"github.com/135yshr/whisker/pkg/token"
)

func TestUnquoteRune(t *testing.T) {
	ok := map[string]rune{
		"a": 'a', "あ": 'あ', `\n`: '\n', `\t`: '\t', `\r`: '\r', `\\`: '\\', `\'`: '\'',
		`\u{3042}`: 'あ', `\u{0}`: 0, `\u{10FFFF}`: 0x10FFFF, `\u{1F600}`: 0x1F600, "😀": 0x1F600,
	}
	for lit, want := range ok {
		got, err := token.UnquoteRune(lit)
		if err != nil || got != want {
			t.Errorf("UnquoteRune(%q) = %U, %v; want %U", lit, got, err, want)
		}
	}
	bad := map[string]string{
		"":           "empty",
		"ab":         "one code point",
		`\na`:        "one code point",
		`\u{D800}`:   "surrogate",
		`\u{DFFF}`:   "surrogate",
		`\u{110000}`: "0x10FFFF",
		`\u3042`:     `\u{hex}`,
		`\u{}`:       `\u{hex}`,
		`\q`:         "unknown escape",
		`\`:          "lone backslash",
		"\xff":       "UTF-8",
	}
	for lit, why := range bad {
		_, err := token.UnquoteRune(lit)
		if err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("UnquoteRune(%q) err = %v, want one with %q", lit, err, why)
		}
	}
}

func TestQuoteRune(t *testing.T) {
	cases := map[rune]string{
		'a': `'a'`, 'あ': `'あ'`, '\n': `'\n'`, '\t': `'\t'`, '\r': `'\r'`, '\\': `'\\'`, '\'': `'\''`,
		0: `'\u{0}'`, 0x7F: `'\u{7f}'`, 0x200B: `'\u{200b}'`, 0x10FFFF: `'\u{10ffff}'`, ' ': `' '`,
	}
	for r, want := range cases {
		if got := token.QuoteRune(r); got != want {
			t.Errorf("QuoteRune(%U) = %s, want %s", r, got, want)
		}
		back, err := token.UnquoteRune(want[1 : len(want)-1])
		if err != nil || back != r {
			t.Errorf("round trip of %U: %U, %v", r, back, err)
		}
	}
}

func TestValidRune(t *testing.T) {
	for n, want := range map[int64]bool{-1: false, 0: true, 0xD7FF: true, 0xD800: false, 0xDFFF: false, 0xE000: true, 0x10FFFF: true, 0x110000: false} {
		if token.ValidRune(n) != want {
			t.Errorf("ValidRune(%#x) = %v", n, !want)
		}
	}
}
