package rt

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Rune represents a rune, an int32 as Go's rune is. A rune literal and intToRune
// only make code points (0 up to 0x10FFFF, never a surrogate), but a rune from
// Go is carried as it is, so a Rune may hold -1 or 0x110000 or a surrogate.
// runeToInt gives the value back, and as text it is U+FFFD, as it is in Go.
type Rune struct {
	Val rune
	origin
}

// ValidRune reports whether n is a code point: in range and not a surrogate.
func ValidRune(n int64) bool {
	if n < 0 || n > unicode.MaxRune {
		return false
	}
	return n < 0xD800 || n > 0xDFFF
}

// NewRune creates a Rune of any int32, as Go's rune is. What a program writes
// or intToRune makes is a code point; what Go hands over may not be.
func NewRune(v rune) *Rune {
	return &Rune{Val: v}
}

func (r *Rune) Type() string   { return "Rune" }
func (r *Rune) String() string { return string(r.Val) }
func (r *Rune) IsTruthy() bool { return r.Val != 0 }

// QuoteRune writes r as a rune literal is written in a program.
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
	if !utf8.ValidRune(r) {
		// A rune from Go need not be a code point, and no literal writes
		// one: it is shown as the number it is, as runeToInt gives it.
		return strconv.Itoa(int(r))
	}
	if unicode.IsPrint(r) {
		return "'" + string(r) + "'"
	}
	return fmt.Sprintf(`'\u{%x}'`, r)
}

// TryAsRune extracts a rune from a Value, returning a Failure on type mismatch.
func TryAsRune(v Value) (rune, *Failure) {
	if f, ok := v.(*Failure); ok {
		return 0, f
	}
	if r, ok := v.(*Rune); ok {
		return r.Val, nil
	}
	if v == nil {
		return 0, &Failure{Message: "error: expected rune but got nil"}
	}
	return 0, &Failure{Message: fmt.Sprintf("error: expected rune but got %s", v.Type())}
}

// AsRune extracts a rune from a Value; like AsInt it is a defect on anything
// else.
func AsRune(v Value) rune {
	n, f := TryAsRune(v)
	if f != nil {
		panicWith(f)
	}
	return n
}

// ToRunes returns the code points of s as a List of Runes, in order. It reads
// s as Go's []rune does: a byte that is not valid UTF-8 is U+FFFD and takes
// one byte of s.
func ToRunes(s Value) Value {
	str := requireString("toRunes", "argument", s)
	items := make([]Value, 0, len(str))
	for _, r := range str {
		items = append(items, &Rune{Val: r})
	}
	return NewList(items...)
}

// RuneToInt returns the value of a Rune as an Int: its code point, or what Go
// carried if that is none.
func RuneToInt(c Value) Value {
	refuseFailure(c)
	r, ok := c.(*Rune)
	if !ok {
		return Defect("error: runeToInt takes a Rune, but this is %s", typeNameOf(c))
	}
	return NewInt(int64(r.Val))
}

// IntToRune returns Some of the Rune whose code point is n, or None when n is
// not a code point: negative, a surrogate, or above 0x10FFFF.
func IntToRune(n Value) Value {
	refuseFailure(n)
	i, ok := n.(*Int)
	if !ok {
		return Defect("error: intToRune takes an Int, but this is %s", typeNameOf(n))
	}
	if !ValidRune(i.Val) {
		return None()
	}
	return Some(&Rune{Val: rune(i.Val)})
}

// RunesToString joins a List of Runes into a String, each as its UTF-8.
func RunesToString(cs Value) Value {
	refuseFailure(cs)
	list, ok := cs.(*List)
	if !ok {
		return Defect("error: runesToString takes a List of Runes, but this is %s", typeNameOf(cs))
	}
	var b strings.Builder
	for _, item := range list.Items {
		r, ok := item.(*Rune)
		if !ok {
			return Defect("error: runesToString takes a List of Runes, but it holds a %s", typeNameOf(item))
		}
		b.WriteRune(r.Val)
	}
	return NewString(b.String())
}

// FuzzRune turns an int32 Go's fuzzer made into a code point. One that already
// is a code point is itself, so a seed such as 'a' reaches the target as it
// was written; any other is mapped to one, always the same one, so that a
// fuzzer can mutate freely and no Rune is ever a surrogate or out of range.
func FuzzRune(n int32) rune {
	if ValidRune(int64(n)) {
		return n
	}
	const valid = unicode.MaxRune + 1 - 0x800
	u := rune(uint32(n) % valid)
	if u >= 0xD800 {
		u += 0x800
	}
	return u
}
