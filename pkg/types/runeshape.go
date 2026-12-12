package types

import "strings"

// RuneShape says where a Rune sits in a type that came from Go, in the words
// runtime/rt.Runes reads: r for a rune, [s] for a list, {s} for a dict, (s,s)
// for a tuple, F(s) for a function that answers s, O(s) for an Option and R(s) for a Result, and _ for what holds none. It is
// empty when the type holds no Rune at all, so there is nothing to do.
//
// Reflection cannot tell a Go rune from an int32, so a value that came from
// Go is made a Rune by this shape, in a compiled program and in the
// interpreter alike.
func RuneShape(t Type) string {
	s := runeShape(t)
	if !strings.Contains(s, "r") {
		return ""
	}
	return s
}

func runeShape(t Type) string {
	if t == nil {
		return "_"
	}
	switch t := Peel(t).(type) {
	case RuneType:
		return "r"
	case ListType:
		if e := runeShape(t.Elem); strings.Contains(e, "r") {
			return "[" + e + "]"
		}
	case FuncType:
		// A function that answers a rune: what it answers is read as it is
		// called (a Go method held as a value, f := rd.readRune).
		if t.Return != nil {
			if e := runeShape(t.Return); strings.Contains(e, "r") {
				return "F(" + e + ")"
			}
		}
	case MapType:
		if e := runeShape(t.Val); strings.Contains(e, "r") {
			return "{" + e + "}"
		}
	case TupleType:
		parts := make([]string, len(t.Elems))
		hasRune := false
		for i, e := range t.Elems {
			parts[i] = runeShape(e)
			hasRune = hasRune || strings.Contains(parts[i], "r")
		}
		if hasRune {
			return "(" + strings.Join(parts, ",") + ")"
		}
	case SumType:
		if len(t.Args) == 0 {
			return "_"
		}
		e := runeShape(t.Args[0])
		if !strings.Contains(e, "r") {
			return "_"
		}
		switch t.Name {
		case "__Option":
			return "O(" + e + ")"
		case "__Result":
			return "R(" + e + ")"
		}
	}
	return "_"
}

// What a message says to do about an Int where Go wants a rune, and a Rune where
// Go wants a number. The checker says it of a call before the program is built,
// and the playground, which has no types of Go's to check against, of a call as
// it is made.
const (
	RuneWantedNote = "; Go's rune is a Rune here: write 'A', or intToRune(n) and match the Option"
	IntWantedNote  = "; runeToInt(c) gives the Int"
)
