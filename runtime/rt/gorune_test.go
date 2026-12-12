package rt_test

import (
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/135yshr/whisker/runtime/rt"
)

// reflect cannot tell a rune from an int32, so what a Go call answers is made a
// Rune where the program's types say so.
func TestRunesRetypesWhatTheShapeSaysIsARune(t *testing.T) {
	got := rt.Runes(rt.CallGo("unicode.toUpper", unicode.ToUpper, rt.NewRune('a')), "r")
	if r, ok := got.(*rt.Rune); !ok || r.Val != 'A' {
		t.Fatalf("toUpper('a') = %v (%T), want the Rune 'A'", got, got)
	}

	got = rt.Runes(rt.CallGo("utf8.decodeRuneInString", utf8.DecodeRuneInString, rt.NewString("字x")), "(r,_)")
	tup, ok := got.(*rt.Tuple)
	if !ok || len(tup.Elems) != 2 {
		t.Fatalf("got %v (%T), want a pair", got, got)
	}
	if r, ok := tup.Elems[0].(*rt.Rune); !ok || r.Val != '字' {
		t.Errorf("first is %v (%T), want the Rune 字", tup.Elems[0], tup.Elems[0])
	}
	if n, ok := tup.Elems[1].(*rt.Int); !ok || n.Val != 3 {
		t.Errorf("second is %v (%T), want the Int 3", tup.Elems[1], tup.Elems[1])
	}

	list := rt.Runes(rt.NewList(rt.NewInt('a'), rt.NewInt('b')), "[r]").(*rt.List)
	for i, want := range "ab" {
		if r, ok := list.Items[i].(*rt.Rune); !ok || r.Val != want {
			t.Errorf("item %d is %v, want %q", i, list.Items[i], want)
		}
	}

	opt := rt.Runes(rt.Some(rt.NewInt('z')), "O(r)")
	if v, ok := rt.UnwrapOr(opt, rt.NewInt(0)).(*rt.Rune); !ok || v.Val != 'z' {
		t.Errorf("Some(z) is %v", opt)
	}
	res := rt.Runes(rt.Ok(rt.NewInt('y')), "R(r)")
	if v, ok := rt.UnwrapOr(res, rt.NewInt(0)).(*rt.Rune); !ok || v.Val != 'y' {
		t.Errorf("Ok(y) is %v", res)
	}
	if e := rt.Runes(rt.Err(rt.NewString("no")), "R(r)"); !rt.IsErr(e) {
		t.Errorf("an Err stays an Err, got %v", e)
	}
	if v := rt.Runes(rt.NewInt(5), "_"); v.Type() != "Int" {
		t.Errorf("a shape of _ leaves %v alone", v)
	}
}

// A Go rune that is no code point is carried as it is, as Go carries it.
func TestRunesCarriesWhatIsNoCodePoint(t *testing.T) {
	for _, n := range []int64{-1, -32, 0xD800, 0x110000} {
		r, ok := rt.Runes(rt.NewInt(n), "r").(*rt.Rune)
		if !ok || int64(r.Val) != n {
			t.Errorf("%#x: got %v", n, r)
		}
	}
}

// A function that answers a rune answers a Rune, as the function it came from
// is called.
func TestRunesRetypesWhatAFunctionAnswers(t *testing.T) {
	f := rt.NewFunc("f", func(args ...rt.Value) rt.Value { return rt.Ok(rt.NewTuple(rt.NewInt('x'), rt.NewInt(1))) })
	g := rt.Runes(f, "F(R((r,_)))").(*rt.Func)
	res := rt.Call(g)
	v := rt.UnwrapOr(res, rt.NewInt(0)).(*rt.Tuple)
	if r, ok := v.Elems[0].(*rt.Rune); !ok || r.Val != 'x' {
		t.Errorf("got %v (%T)", v.Elems[0], v.Elems[0])
	}
	if n, ok := v.Elems[1].(*rt.Int); !ok || n.Val != 1 {
		t.Errorf("got %v", v.Elems[1])
	}
}

// A Go map of runes is a Dict of Runes.
func TestRunesRetypesTheValuesOfADict(t *testing.T) {
	m := rt.NewMap(map[string]rt.Value{"a": rt.NewInt('A')})
	got := rt.Runes(m, "{r}").(*rt.Map)
	if r, ok := got.Items["a"].(*rt.Rune); !ok || r.Val != 'A' {
		t.Errorf("got %v", got.Items["a"])
	}
}

// A Rune goes where Go asks for a rune, and into an any as one.
func TestARuneGoesWhereGoWantsARune(t *testing.T) {
	got := rt.CallGo("unicode.isUpper", unicode.IsUpper, rt.NewRune('A'))
	if b, ok := got.(*rt.Bool); !ok || !b.Val {
		t.Errorf("isUpper('A') = %v", got)
	}
	got = rt.CallGo("utf8.runeLen", utf8.RuneLen, rt.NewRune('字'))
	if n, ok := got.(*rt.Int); !ok || n.Val != 3 {
		t.Errorf("runeLen('字') = %v", got)
	}
	boxed := rt.CallGo("fmt.sprint", typeName, rt.NewRune('a'))
	if s, ok := boxed.(*rt.String); !ok || s.Val != "int32" {
		t.Errorf("a Rune in an any is %v, want an int32", boxed)
	}
}

func typeName(v any) string {
	if _, ok := v.(int32); ok {
		return "int32"
	}
	return "other"
}
