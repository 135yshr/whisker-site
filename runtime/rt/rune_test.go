package rt

import (
	"strings"
	"testing"
)

func TestRuneValuePrintsAsTheCharacter(t *testing.T) {
	r := NewRune('あ')
	if r.Type() != "Rune" || r.String() != "あ" {
		t.Errorf("Type %q String %q", r.Type(), r.String())
	}
	if got := NewList(NewRune('a'), NewRune('b')).String(); got != "[a, b]" {
		t.Errorf("list prints %q", got)
	}
	if got := ToString(NewRune('a')).(*String).Val; got != "a" {
		t.Errorf("toString = %q", got)
	}
	if got := ToJSON(NewRune('a')); got != `"a"` {
		t.Errorf("ToJSON = %s", got)
	}
}

// A Rune may hold any int32, as Go's rune does: what is no code point is
// carried as it is, runeToInt gives it back, and as text it is U+FFFD.
func TestARuneCarriesWhatIsNoCodePoint(t *testing.T) {
	for _, n := range []rune{-1, -32, 0xD800, 0xDFFF, 0x110000, 0x7FFFFFFF, 0, 'a', 0x10FFFF} {
		r := NewRune(n)
		if r.Val != n {
			t.Errorf("NewRune(%#x) holds %#x", n, r.Val)
		}
		if got := RuneToInt(r).(*Int).Val; got != int64(n) {
			t.Errorf("runeToInt(%#x) = %d", n, got)
		}
	}
	for _, n := range []rune{-1, 0xD800, 0x110000} {
		if got := NewRune(n).String(); got != "\uFFFD" {
			t.Errorf("%#x as text is %q, want U+FFFD", n, got)
		}
		if got := RunesToString(NewList(NewRune('a'), NewRune(n))).(*String).Val; got != "a\uFFFD" {
			t.Errorf("runesToString with %#x is %q", n, got)
		}
		if k, ok := IntToRune(NewInt(int64(n))).(*Struct); !ok || k.TypeName != VariantNone {
			t.Errorf("intToRune(%#x) must stay None", n)
		}
	}
}

func TestRuneOperators(t *testing.T) {
	r := func(x rune) Value { return NewRune(x) }
	if !Equal(r('a'), r('a')).(*Bool).Val || NotEqual(r('a'), r('a')).(*Bool).Val || !NotEqual(r('a'), r('b')).(*Bool).Val {
		t.Error("equality")
	}
	if !LessThan(r('a'), r('b')).(*Bool).Val || !GreaterThan(r(0x10FFFF), r('b')).(*Bool).Val ||
		!LessEqual(r('a'), r('a')).(*Bool).Val || !GreaterEqual(r('b'), r('a')).(*Bool).Val ||
		LessThan(r('b'), r('a')).(*Bool).Val {
		t.Error("ordering")
	}
	expectDefect(t, "Cannot compare Rune and Int", func() Value { return Equal(r('a'), NewInt(97)) })
	expectDefect(t, "Cannot add Rune and Rune", func() Value { return Add(r('a'), r('b')) })
	expectDefect(t, "Cannot negate Rune", func() Value { return Negate(r('a')) })
}

func TestRuneRange(t *testing.T) {
	r := func(x rune) Value { return NewRune(x) }
	if !MatchRangeValue(r('c'), r('a'), r('z')) || MatchRangeValue(r('A'), r('a'), r('z')) {
		t.Error("a Rune in range")
	}
	if MatchRangeValue(r('c'), NewInt(1), NewInt(200)) || MatchRangeValue(NewInt(99), r('a'), r('z')) {
		t.Error("a Rune and an Int never match")
	}
}

func TestSortRunes(t *testing.T) {
	got := Sort(NewList(NewRune('c'), NewRune('a'), NewRune('b'))).String()
	if got != "[a, b, c]" {
		t.Errorf("sort = %s", got)
	}
	expectDefect(t, "holding both Rune and", func() Value { return Sort(NewList(NewRune('a'), NewString("b"))) })
}

func TestShowValueQuotesARune(t *testing.T) {
	// A Rune from Go that is no code point has no literal; it is the number
	// runeToInt gives, not a \u{...} that does not parse.
	for r, want := range map[rune]string{
		'a': `'a'`, '\n': `'\n'`, '\'': `'\''`, 0: `'\u{0}'`, 'あ': `'あ'`,
		-1: `-1`, 0xD800: `55296`, 0x110000: `1114112`,
	} {
		if got := showValue(NewRune(r)); got != want {
			t.Errorf("showValue(%U) = %s, want %s", r, got, want)
		}
	}
}

// A list in a structured error prints as it does, except that a Rune that is
// no code point, which has no text, is its number at any depth.
func TestShowValueWritesAListsRuneThatIsNoCodePointAsANumber(t *testing.T) {
	v := NewList(NewRune('a'), NewRune(-1), NewList(NewRune(0xD800)), NewString("s"))
	if got := showValue(v); got != "[a, -1, [55296], s]" {
		t.Errorf("showValue = %s", got)
	}
}

func TestToRunes(t *testing.T) {
	got := ToRunes(NewString("aあ😀")).(*List)
	if len(got.Items) != 3 || got.Items[1].(*Rune).Val != 'あ' || got.Items[2].(*Rune).Val != 0x1F600 {
		t.Errorf("toRunes = %v", got)
	}
	if len(ToRunes(NewString("")).(*List).Items) != 0 {
		t.Error("empty")
	}
	// An invalid byte is U+FFFD and takes one byte.
	bad := ToRunes(NewString("a\xffb\xe3\x81")).(*List)
	want := []rune("a\xffb\xe3\x81")
	if len(bad.Items) != len(want) {
		t.Fatalf("got %d runes, want %d", len(bad.Items), len(want))
	}
	for i, w := range want {
		if bad.Items[i].(*Rune).Val != w {
			t.Errorf("rune %d = %U, want %U", i, bad.Items[i].(*Rune).Val, w)
		}
	}
	expectDefect(t, "toRunes", func() Value { return ToRunes(NewInt(1)) })
}

func TestRuneToIntAndIntToRune(t *testing.T) {
	if RuneToInt(NewRune('a')).(*Int).Val != 97 || RuneToInt(NewRune(0x10FFFF)).(*Int).Val != 0x10FFFF {
		t.Error("runeToInt")
	}
	for _, n := range []int64{0, 97, 0xD7FF, 0xE000, 0x10FFFF} {
		some := IntToRune(NewInt(n))
		if some.String() == "None" || strings.Contains(some.String(), "None") {
			t.Errorf("intToRune(%#x) = %s", n, some)
		}
	}
	for _, n := range []int64{-1, 0xD800, 0xDFFF, 0x110000, 1 << 40} {
		if got := IntToRune(NewInt(n)); !strings.Contains(got.String(), "None") {
			t.Errorf("intToRune(%#x) = %s, want None", n, got)
		}
	}
	expectDefect(t, "runeToInt takes a Rune", func() Value { return RuneToInt(NewInt(1)) })
	expectDefect(t, "intToRune takes an Int", func() Value { return IntToRune(NewRune('a')) })
}

func TestRunesToString(t *testing.T) {
	got := RunesToString(NewList(NewRune('a'), NewRune('あ'), NewRune(0x1F600))).(*String).Val
	if got != "aあ😀" {
		t.Errorf("runesToString = %q", got)
	}
	if RunesToString(NewList()).(*String).Val != "" {
		t.Error("empty")
	}
	expectDefect(t, "runesToString takes a List of Runes", func() Value { return RunesToString(NewList(NewInt(1))) })
	// What toRunes takes apart, runesToString puts back, for valid UTF-8.
	if s := RunesToString(ToRunes(NewString("héllo, 世界"))).(*String).Val; s != "héllo, 世界" {
		t.Errorf("round trip = %q", s)
	}
}

func TestFuzzRuneIsAlwaysACodePoint(t *testing.T) {
	for _, n := range []int32{0, 'a', 0x7F, 0xD7FF, 0xE000, 0x10FFFF} {
		if FuzzRune(n) != n {
			t.Errorf("FuzzRune(%#x) changed a code point", n)
		}
	}
	for _, n := range []int32{-1, -2147483648, 2147483647, 0xD800, 0xDBFF, 0xDFFF, 0x110000, 0x7FFFFFF} {
		got := FuzzRune(n)
		if !ValidRune(int64(got)) {
			t.Errorf("FuzzRune(%#x) = %#x, no code point", n, got)
		}
		if FuzzRune(n) != got {
			t.Errorf("FuzzRune(%#x) is not the same each time", n)
		}
	}
}
