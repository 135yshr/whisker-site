// Package builtins names the functions a Whisker program may call without an
// `import`, and says how many arguments each of them takes, which Go function
// generated code calls for it, what the interpreter runs for it, and whether a
// pure function may call it.
//
// All of that is written down once, here, because three components need it
// and each of them used to keep its own copy: `pkg/checker` decides
// which names a program may write, `pkg/codegen` turns a name into a call on a
// `runtime/*` function, and `pkg/interpreter` runs one for the playground. A
// name in one table and not another type-checks and then dies at run time —
// that is what #140 and #141 were — and an arity in one and not another is the
// same failure a step later, which is what #155 was.
package builtins

import (
	"maps"
	"slices"

	rt "github.com/135yshr/whisker/runtime/rt"
	rttesting "github.com/135yshr/whisker/runtime/testing"
)

// Variadic is the arity of a builtin that takes what it is given and decides
// for itself whether that was enough. `print` prints however many values it is
// handed; `assert` takes a condition and an optional message.
const Variadic = -1

// Purity says whether a builtin has side effects: a pure function may call
// only the builtins rated Pure.
type Purity int

const (
	// Pure builtins have no side effects.
	Pure Purity = iota
	// Impure builtins perform I/O or leave by a route other than returning.
	Impure
)

// Builtin is everything the compiler knows about one builtin.
type Builtin struct {
	// Name is the builtin's name: the one a Whisker program writes, and the one
	// every stage sees.
	Name string
	// Arity is how many arguments it takes, or [Variadic].
	Arity int
	// Go is the Go function generated code calls.
	Go string
	// Run is that same function, for the interpreter to call. It is the
	// runtime's own function rather than a second reading of it.
	Run func(args ...rt.Value) rt.Value
	// Purity says whether a pure function may call it.
	Purity Purity
	// Const marks a builtin that is a value and not a function: it is written
	// as a name, never called (`asInt`, not `asInt()`). Go is then the
	// Go variable generated code reads, Value is what the interpreter reads,
	// and Arity is 0. Run is nil.
	Const bool
	Value rt.Value
}

// constant is a builtin that is a value.
func constant(name, goName string, v rt.Value, p Purity) Builtin {
	return Builtin{Name: name, Arity: 0, Go: goName, Purity: p, Const: true, Value: v}
}

// nary is a builtin of a fixed count too long for the helpers above; run is
// handed exactly that many arguments.
func nary(name, goName string, arity int, run func(a []rt.Value) rt.Value, p Purity) Builtin {
	return Builtin{Name: name, Arity: arity, Go: goName, Purity: p,
		Run: func(a ...rt.Value) rt.Value { return run(a) }}
}

func variadic(name, goName string, fn func(...rt.Value) rt.Value, p Purity) Builtin {
	return Builtin{Name: name, Arity: Variadic, Go: goName, Run: fn, Purity: p}
}

func unary(name, goName string, fn func(rt.Value) rt.Value, p Purity) Builtin {
	return Builtin{Name: name, Arity: 1, Go: goName, Purity: p,
		Run: func(a ...rt.Value) rt.Value { return fn(a[0]) }}
}

func binary(name, goName string, fn func(a, b rt.Value) rt.Value, p Purity) Builtin {
	return Builtin{Name: name, Arity: 2, Go: goName, Purity: p,
		Run: func(a ...rt.Value) rt.Value { return fn(a[0], a[1]) }}
}

func ternary(name, goName string, fn func(a, b, c rt.Value) rt.Value, p Purity) Builtin {
	return Builtin{Name: name, Arity: 3, Go: goName, Purity: p,
		Run: func(a ...rt.Value) rt.Value { return fn(a[0], a[1], a[2]) }}
}

// table is the one table. Every count below is checked against the real Go
// signature by `testdata/builtin_value_arity`, which names each builtin as a
// value and lets `go build` disagree if a number here is wrong. Run is built
// by the same helper as the count, so it cannot take a different number.
var table = index(
	variadic("print", "rt.Print", rt.Print, Impure),
	variadic("exit", "rt.Exit", rt.Exit, Impure),
	// seed marks one entry of a fuzz corpus. `whisker test -fuzz` reads the calls
	// off the AST before a body is generated and everywhere else compiles one
	// to (), so nothing here ever counts its arguments.
	variadic("seed", "rt.Seed", rt.Seed, Impure),
	// The assertions take a condition (or a pair of values) and an optional
	// message, so the count is theirs to judge rather than ours.
	variadic("assert", "rt_testing.Assert", rttesting.Assert, Impure),
	variadic("assertEq", "rt_testing.AssertEq", rttesting.AssertEq, Impure),
	variadic("assertNot", "rt_testing.AssertNot", rttesting.AssertNot, Impure),
	// assertViolates runs a function and passes when it breaks a contract, answering
	// with the report of the break. It is the one way a program looks at a
	// defect, which nothing else can catch, so it belongs to tests; it is not
	// refused elsewhere, the way assert is not.
	unary("assertViolates", "rt_testing.AssertViolates", rttesting.AssertViolates, Impure),
	// test and describe make a test as a value, and run nothing: the test
	// runner runs the ones a test file binds at its top level. Making one is
	// pure, so a test can be made in the function map is handed. The checker
	// lets only a Whisker test file call them.
	binary("test", "rt_testing.NewTest", rttesting.NewTest, Pure),
	binary("describe", "rt_testing.Describe", rttesting.Describe, Pure),

	unary("len", "rt.Len", rt.Len, Pure),
	unary("head", "rt.Head", rt.Head, Pure),
	unary("tail", "rt.Tail", rt.Tail, Pure),
	unary("toFloat", "rt.ToFloat", rt.ToFloat, Pure),
	unary("toString", "rt.ToString", rt.ToString, Pure),
	// The core has exactly seven conversions: toString, toFloat, parseInt,
	// parseFloat, truncate, toUInt and toInt.
	unary("parseInt", "rt.ParseInt", rt.ParseInt, Pure),
	unary("parseFloat", "rt.ParseFloat", rt.ParseFloat, Pure),
	unary("truncate", "rt.Truncate", rt.Truncate, Pure),
	// toUInt and toInt turn an Int into a UInt and back; each answers
	// with an Option, since the value may not fit.
	unary("toUInt", "rt.ToUInt", rt.ToUInt, Pure),
	unary("toInt", "rt.UIntToInt", rt.UIntToInt, Pure),
	unary("upper", "rt.Upper", rt.Upper, Pure),
	// toBytes is the bytes of a String, each 0 to 255, as a List of Ints.
	unary("toBytes", "rt.ToBytes", rt.ToBytes, Pure),
	// toRunes is the code points of a String as a List of Runes; runeToInt and
	// intToRune cross between a Rune and an Int, and runesToString joins them.
	unary("toRunes", "rt.ToRunes", rt.ToRunes, Pure),
	unary("runeToInt", "rt.RuneToInt", rt.RuneToInt, Pure),
	unary("intToRune", "rt.IntToRune", rt.IntToRune, Pure),
	unary("runesToString", "rt.RunesToString", rt.RunesToString, Pure),
	unary("lower", "rt.Lower", rt.Lower, Pure),
	unary("trim", "rt.Trim", rt.Trim, Pure),
	unary("sort", "rt.Sort", rt.Sort, Pure),
	unary("reverse", "rt.Reverse", rt.Reverse, Pure),
	// keys lists a Dict's keys in sorted order, the one way to walk a Dict.
	unary("keys", "rt.Keys", rt.Keys, Pure),

	binary("append", "rt.Append", rt.Append, Pure),
	// find is head with a condition: Some of the first element the function
	// answers true for, or None.
	binary("find", "rt.Find", rt.Find, Pure),
	// unwrapOr takes the value out of an Option, or of a Result, or the default
	// for None and for Err.
	// get reads a Dict by key as an Option: Some(value), or None when the
	// key is absent. Indexing an absent key is a defect.
	binary("get", "rt.Get", rt.Get, Pure),
	binary("unwrapOr", "rt.UnwrapOr", rt.UnwrapOr, Pure),
	binary("range", "rt.Range", rt.Range, Pure),
	// each exists to run effects: a call of it is never dropped or reordered.
	binary("each", "rt.Each", rt.Each, Impure),
	binary("flatMap", "rt.FlatMap", rt.FlatMap, Pure),
	// partition splits a List of Result values into the values of the Ok ones
	// and the errors of the Err ones, in order: a tuple of two Lists.
	unary("partition", "rt.Partition", rt.Partition, Pure),
	binary("map", "rt.MapList", rt.MapList, Pure),
	// parMap is map on several goroutines. Compiled code calls ParMap; the
	// interpreter runs it in order, for the same answer and the same defect.
	binary("parMap", "rt.ParMap", rt.ParMapInOrder, Pure),
	binary("filter", "rt.Filter", rt.Filter, Pure),
	binary("contains", "rt.Contains", rt.Contains, Pure),
	binary("indexOf", "rt.IndexOf", rt.IndexOf, Pure),
	binary("split", "rt.Split", rt.Split, Pure),
	binary("join", "rt.Join", rt.Join, Pure),
	binary("pad", "rt.Pad", rt.Pad, Pure),

	// The decoders (see runtime/rt/decoder.go): constants for the four
	// scalar types, and functions that build, combine and apply them. All are
	// pure: a decoder only reads what it is applied to.
	constant("asInt", "rt.DecodeInt", rt.DecodeInt, Pure),
	constant("asFloat", "rt.DecodeFloat", rt.DecodeFloat, Pure),
	constant("asString", "rt.DecodeString", rt.DecodeString, Pure),
	constant("asBool", "rt.DecodeBool", rt.DecodeBool, Pure),
	unary("asList", "rt.DecodeList", rt.DecodeList, Pure),
	unary("asDict", "rt.DecodeDict", rt.DecodeDict, Pure),
	binary("field", "rt.Field", rt.Field, Pure),
	binary("optionalField", "rt.OptionalField", rt.OptionalField, Pure),
	binary("decode", "rt.Decode", rt.Decode, Pure),
	binary("decodeMap", "rt.DecodeMap", rt.DecodeMap, Pure),
	binary("decodeAndThen", "rt.DecodeAndThen", rt.DecodeAndThen, Pure),
	unary("decodeSucceed", "rt.DecodeSucceed", rt.DecodeSucceed, Pure),
	unary("decodeFail", "rt.DecodeFail", rt.DecodeFail, Pure),
	unary("decodeOneOf", "rt.DecodeOneOf", rt.DecodeOneOf, Pure),
	ternary("decodeMap2", "rt.DecodeMap2", rt.DecodeMap2, Pure),
	nary("decodeMap3", "rt.DecodeMap3", 4, func(a []rt.Value) rt.Value { return rt.DecodeMap3(a[0], a[1], a[2], a[3]) }, Pure),
	nary("decodeMap4", "rt.DecodeMap4", 5, func(a []rt.Value) rt.Value { return rt.DecodeMap4(a[0], a[1], a[2], a[3], a[4]) }, Pure),
	nary("decodeMap5", "rt.DecodeMap5", 6, func(a []rt.Value) rt.Value {
		return rt.DecodeMap5(a[0], a[1], a[2], a[3], a[4], a[5])
	}, Pure),
	nary("decodeMap6", "rt.DecodeMap6", 7, func(a []rt.Value) rt.Value {
		return rt.DecodeMap6(a[0], a[1], a[2], a[3], a[4], a[5], a[6])
	}, Pure),
	nary("decodeMap7", "rt.DecodeMap7", 8, func(a []rt.Value) rt.Value {
		return rt.DecodeMap7(a[0], a[1], a[2], a[3], a[4], a[5], a[6], a[7])
	}, Pure),
	nary("decodeMap8", "rt.DecodeMap8", 9, func(a []rt.Value) rt.Value {
		return rt.DecodeMap8(a[0], a[1], a[2], a[3], a[4], a[5], a[6], a[7], a[8])
	}, Pure),

	ternary("fold", "rt.Fold", rt.Fold, Pure),
	ternary("slice", "rt.Slice", rt.Slice, Pure),
	ternary("replace", "rt.Replace", rt.Replace, Pure),
)

func index(bs ...Builtin) map[string]Builtin {
	m := make(map[string]Builtin, len(bs))
	for _, b := range bs {
		m[b.Name] = b
	}
	return m
}

// Lookup returns the builtin of that name.
func Lookup(name string) (Builtin, bool) {
	b, ok := table[name]
	return b, ok
}

// Known reports whether name is a builtin.
func Known(name string) bool {
	_, ok := table[name]
	return ok
}

// Arity answers how many arguments the builtin of that name takes, and whether
// there is such a builtin at all. A [Variadic] count means the builtin decides
// for itself.
func Arity(name string) (int, bool) {
	b, ok := table[name]
	return b.Arity, ok
}

// Names lists every builtin, in order.
func Names() []string {
	return slices.Sorted(maps.Keys(table))
}

// Wrong reports whether a call of the builtin `name` with `got` arguments is
// the wrong number, and what the right number is. A name that is not a builtin
// and a builtin that counts for itself are both reported as fine, since
// neither is this table's to refuse.
func Wrong(name string, got int) (want int, wrong bool) {
	b, ok := table[name]
	if !ok || b.Arity == Variadic || b.Arity == got {
		return b.Arity, false
	}
	return b.Arity, true
}
