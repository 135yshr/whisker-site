package token

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ValidRune reports whether n is a Unicode code point: 0 up to 0x10FFFF and
// not a surrogate. A Rune is never anything else.
func ValidRune(n int64) bool {
	if n < 0 || n > unicode.MaxRune {
		return false
	}
	return n < 0xD800 || n > 0xDFFF
}

// UnquoteRune reads the text between the quotes of a rune literal: one code
// point, written as itself or as \n \t \r \\ \' or \u{hex}. A surrogate, a
// value above 0x10FFFF and anything that is not exactly one code point are
// refused, each with the reason.
func UnquoteRune(lit string) (rune, error) {
	if lit == "" {
		return 0, fmt.Errorf("a rune literal holds one code point, and this one is empty")
	}
	if lit[0] != '\\' {
		r, size := utf8.DecodeRuneInString(lit)
		if r == utf8.RuneError && size <= 1 {
			return 0, fmt.Errorf("a rune literal must be valid UTF-8")
		}
		if size != len(lit) {
			return 0, errMoreThanOne
		}
		return r, nil
	}
	if len(lit) < 2 {
		return 0, fmt.Errorf("a rune literal ends with a lone backslash")
	}
	switch lit[1] {
	case 'n':
		return '\n', runeEnd(lit, 2)
	case 't':
		return '\t', runeEnd(lit, 2)
	case 'r':
		return '\r', runeEnd(lit, 2)
	case '\\':
		return '\\', runeEnd(lit, 2)
	case '\'':
		return '\'', runeEnd(lit, 2)
	case 'u':
		return unicodeEscape(lit)
	}
	r, _ := utf8.DecodeRuneInString(lit[1:])
	return 0, fmt.Errorf("unknown escape \\%c in a rune literal", r)
}

var errMoreThanOne = fmt.Errorf("a rune literal holds one code point, and this one holds more; write a String in double quotes")

func runeEnd(lit string, n int) error {
	if len(lit) != n {
		return errMoreThanOne
	}
	return nil
}

func unicodeEscape(lit string) (rune, error) {
	errForm := fmt.Errorf(`a \u escape is written \u{hex}`)
	if !strings.HasPrefix(lit, `\u{`) || !strings.HasSuffix(lit, "}") {
		return 0, errForm
	}
	hex := lit[3 : len(lit)-1]
	if hex == "" || len(hex) > 8 {
		return 0, errForm
	}
	n, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return 0, errForm
	}
	switch {
	case n >= 0xD800 && n <= 0xDFFF:
		return 0, fmt.Errorf("\\u{%s} is a surrogate, and a Rune is never one", hex)
	case n > unicode.MaxRune:
		return 0, fmt.Errorf("\\u{%s} is above 0x10FFFF, the last code point", hex)
	}
	return rune(n), nil
}

// QuoteRune writes r as a rune literal: a printable character as itself,
// otherwise \n \t \r \\ \' or \u{hex}.
func QuoteRune(r rune) string {
	switch r {
	case '\n':
		return `'\n'`
	case '\t':
		return `'\t'`
	case '\r':
		return `'\r'`
	case '\\':
		return `'\\'`
	case '\'':
		return `'\''`
	}
	if unicode.IsPrint(r) {
		return "'" + string(r) + "'"
	}
	return fmt.Sprintf(`'\u{%x}'`, r)
}
