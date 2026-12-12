package rt

import (
	"reflect"
	"strings"
)

// Runes makes a Rune of what a Go call or member answered where the program's
// types say Go gave a rune.
//
// The bridge reads Go values by reflection, and reflection cannot tell a rune
// from an int32: both come back as an Int. The checker can, since it reads the
// types Go declares. It writes the shape of the type, and the generated
// program and the interpreter both call this with it, so that a compiled
// program and the playground read the same Go value the same way.
//
// A shape is one of
//
//	r        a rune
//	[s]      a list or slice of s
//	(s,s)    a tuple
//	{s}      a dict of s
//	F(s)     a function that answers s
//	O(s)     an Option of s
//	R(s)     a Result of s
//	_        anything else, left as it is
//
// A Go rune that is not a code point (-1, a surrogate, 0x110000) is carried as
// it is: a Rune holds any int32, as Go's rune does.
func Runes(v Value, shape string) Value {
	out, _ := retype(v, shape)
	return out
}

// retype applies the shape that starts shape to v, and returns what is left of
// shape after it.
func retype(v Value, shape string) (out Value, rest string) {
	if shape == "" {
		return v, ""
	}
	switch shape[0] {
	case 'r':
		if n, ok := v.(*Int); ok {
			// What Go remembered of the value (a named type's methods) stays.
			return &Rune{Val: rune(n.Val), origin: n.origin}, shape[1:]
		}
		return v, shape[1:]
	case '[':
		inner := shape[1:]
		rest := skipShape(inner)
		l, ok := v.(*List)
		if !ok {
			return v, rest[1:]
		}
		items := make([]Value, len(l.Items))
		for i, it := range l.Items {
			items[i], _ = retype(it, inner)
		}
		cp := *l
		cp.Items = items
		return &cp, rest[1:]
	case '{':
		inner := shape[1:]
		rest := skipShape(inner)
		m, ok := v.(*Map)
		if !ok {
			return v, rest[1:]
		}
		items := make(map[string]Value, len(m.Items))
		for k, it := range m.Items {
			items[k], _ = retype(it, inner)
		}
		cp := *m
		cp.Items = items
		return &cp, rest[1:]
	case '(':
		rest := shape[1:]
		t, ok := v.(*Tuple)
		var elems []Value
		for i := 0; rest != "" && rest[0] != ')'; i++ {
			var e Value
			if ok && i < len(t.Elems) {
				e, rest = retype(t.Elems[i], rest)
				elems = append(elems, e)
			} else {
				rest = skipShape(rest)
			}
			if rest != "" && rest[0] == ',' {
				rest = rest[1:]
			}
		}
		if !ok {
			return v, rest[1:]
		}
		return NewTuple(elems...), rest[1:]
	case 'F':
		inner := shape[2:]
		rest := skipShape(inner)
		f, ok := v.(*Func)
		if !ok {
			return v, rest[1:]
		}
		return &Func{Name: f.Name, Arity: f.Arity, Fn: func(args ...Value) Value {
			return Runes(f.Fn(args...), inner)
		}}, rest[1:]
	case 'O', 'R':
		inner := shape[2:]
		rest := skipShape(inner)
		k, ok := v.(*Struct)
		if !ok || len(k.FieldNames) != 1 || k.Sum == "" {
			return v, rest[1:]
		}
		isSome := shape[0] == 'O' && k.Sum == SumOption && k.TypeName == VariantSome
		isOk := shape[0] == 'R' && k.Sum == SumResult && k.TypeName == VariantOk
		if !isSome && !isOk {
			return v, rest[1:]
		}
		got, _ := retype(k.Fields[k.FieldNames[0]], inner)
		if isSome {
			return Some(got), rest[1:]
		}
		return Ok(got), rest[1:]
	}
	return v, shape[1:]
}

// skipShape returns what follows the first shape in s.
func skipShape(s string) string {
	if s == "" {
		return ""
	}
	switch s[0] {
	case '[', '{':
		return skipShape(s[1:])[1:]
	case 'O', 'R', 'F':
		return skipShape(s[2:])[1:]
	case '(':
		rest := s[1:]
		for rest != "" && rest[0] != ')' {
			rest = skipShape(rest)
			rest = strings.TrimPrefix(rest, ",")
		}
		return rest[1:]
	}
	return s[1:]
}

// MethodKey names a method of the Go value v was read out of, as the table of
// the playground does: the Go type without its pointer, a dot, and the method's
// name in lower case with no underscores, which is how a program may write it
// ("unicode.SpecialCase.toupper"). It is empty when v was not read out of a Go
// value of a named type. The playground has no types of Go's to read a rune
// from, so it looks a method up by this.
func MethodKey(v Value, name string) string {
	var from any
	switch x := v.(type) {
	case *Opaque:
		from = x.V
	case Origin:
		from = x.Origin()
	}
	if from == nil {
		return ""
	}
	t := reflect.TypeOf(from)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Name() == "" {
		return ""
	}
	return t.PkgPath() + "." + t.Name() + "." + strings.ToLower(strings.ReplaceAll(name, "_", ""))
}
