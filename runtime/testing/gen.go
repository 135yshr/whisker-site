package rttesting

import (
	"math"
	"math/rand/v2"
	"strings"

	"github.com/135yshr/whisker/runtime/rt"
)

// MaxLen is the longest a generated string (in characters) or list can be.
// It is a fixed value in this first version.
const MaxLen = 20

// edgeSkip is an index past every generator's edge values.
const edgeSkip = 1000

// edgeListWindow is how many lists, after the empty one and the one-element
// one, take their elements from the element type's edge values.
const edgeListWindow = 8

// Gen makes the inputs of one type for a property, and knows how to make a
// failing one smaller. It uses nothing but the standard library.
type Gen struct {
	// Name is the type's name: "int", "string", "list", ...
	Name string
	// Generate makes the i-th input of a run. The first inputs of a run are
	// the type's edge values, so a run of a few dozen inputs always meets
	// them; the rest are drawn from r. The same r state and i give the same
	// value.
	Generate func(r *rand.Rand, i int) rt.Value
	// Shrink lists values simpler than v, the simplest first. It is empty
	// when v cannot be made simpler.
	Shrink func(v rt.Value) []rt.Value
}

// NewRand makes the random source of a run from its seed: the same seed gives
// the same sequence of values.
func NewRand(seed uint64) *rand.Rand {
	return rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
}

// GenFor returns the generator of a type by name: int, uint, float, bool, string,
// list (of int), or list[T] for a list whose elements are T, which may itself
// be a list: "list[string]", "list[list[uint]]". The bool result is false for
// a type it does not know.
func GenFor(typeName string) (Gen, bool) {
	if elem, ok := strings.CutPrefix(typeName, "list["); ok {
		inner, ok := strings.CutSuffix(elem, "]")
		if !ok {
			return Gen{}, false
		}
		eg, ok := GenFor(inner)
		if !ok {
			return Gen{}, false
		}
		return ListGen(eg), true
	}
	switch typeName {
	case "int":
		return IntGen(), true
	case "uint":
		return UIntGen(), true
	case "rune":
		return RuneGen(), true
	case "float":
		return FloatGen(), true
	case "bool":
		return BoolGen(), true
	case "string":
		return StringGen(), true
	case "list":
		return ListGen(IntGen()), true
	}
	return Gen{}, false
}

// pick returns the i-th edge value while there are some left, and reports
// whether it did.
func pick[T any](edges []T, i int) (T, bool) {
	if i >= 0 && i < len(edges) {
		return edges[i], true
	}
	var zero T
	return zero, false
}

// IntGen generates ints. Edges: 0, -1, 1, the smallest and the largest.
func IntGen() Gen {
	edges := []int64{0, -1, 1, math.MinInt64, math.MaxInt64}
	return Gen{
		Name: "int",
		Generate: func(r *rand.Rand, i int) rt.Value {
			if v, ok := pick(edges, i); ok {
				return rt.NewInt(v)
			}
			if r.IntN(2) == 0 {
				return rt.NewInt(int64(r.IntN(201)) - 100)
			}
			return rt.NewInt(int64(r.Uint64()))
		},
		Shrink: func(v rt.Value) []rt.Value {
			n, ok := v.(*rt.Int)
			if !ok {
				return nil
			}
			var out []rt.Value
			for _, c := range shrinkInt64(n.Val) {
				out = append(out, rt.NewInt(c))
			}
			return out
		},
	}
}

// UIntGen generates unsigned ints over the full range 0 to 2^64-1. Edges: 0,
// 1, the largest and one below it, one past the largest Int (2^63), and the
// largest Int.
func UIntGen() Gen {
	edges := []uint64{0, 1, math.MaxUint64, math.MaxUint64 - 1, math.MaxInt64 + 1, math.MaxInt64}
	return Gen{
		Name: "uint",
		Generate: func(r *rand.Rand, i int) rt.Value {
			if v, ok := pick(edges, i); ok {
				return rt.NewUInt(v)
			}
			if r.IntN(2) == 0 {
				return rt.NewUInt(uint64(r.IntN(201)))
			}
			return rt.NewUInt(r.Uint64())
		},
		Shrink: func(v rt.Value) []rt.Value {
			n, ok := v.(*rt.UInt)
			if !ok {
				return nil
			}
			var out []rt.Value
			for _, c := range shrinkUint64(n.Val) {
				out = append(out, rt.NewUInt(c))
			}
			return out
		},
	}
}

// RuneGen generates code points: 0 to 0x10FFFF, never a surrogate. That is a
// choice of the generator, not a rule of the type: a Rune from Go may hold any
// int32, but a property is tried on the values a program makes. Edges: 0, 'a',
// 0x7F and 0x80 (the last one-byte code point of UTF-8 and the first of two),
// 0xD7FF and 0xE000 (either side of the surrogates), 0xFFFF and 0x10000 (the
// last of the Basic Multilingual Plane and the first beyond it), and 0x10FFFF.
// A run shrinks toward 'a'.
func RuneGen() Gen {
	edges := []rune{0, 'a', 0x7F, 0x80, 0xD7FF, 0xE000, 0xFFFF, 0x10000, 0x10FFFF}
	return Gen{
		Name: "rune",
		Generate: func(r *rand.Rand, i int) rt.Value {
			if v, ok := pick(edges, i); ok {
				return rt.NewRune(v)
			}
			switch r.IntN(4) {
			case 0:
				return rt.NewRune(rune(0x20 + r.IntN(0x5F)))
			case 1:
				return rt.NewRune(multibyte[r.IntN(len(multibyte))])
			}
			// Anywhere in the range: a draw that lands in the surrogates
			// moves past them.
			n := r.IntN(0x110000 - 0x800)
			if n >= 0xD800 {
				n += 0x800
			}
			return rt.NewRune(rune(n))
		},
		Shrink: func(v rt.Value) []rt.Value {
			c, ok := v.(*rt.Rune)
			if !ok {
				return nil
			}
			var out []rt.Value
			for _, n := range shrinkRune(c.Val) {
				out = append(out, rt.NewRune(n))
			}
			return out
		},
	}
}

// FloatGen generates finite floats. Edges: 0, 1, -1.
func FloatGen() Gen {
	edges := []float64{0, 1, -1}
	return Gen{
		Name: "float",
		Generate: func(r *rand.Rand, i int) rt.Value {
			if v, ok := pick(edges, i); ok {
				return rt.NewFloat(v)
			}
			if r.IntN(2) == 0 {
				return rt.NewFloat(float64(r.IntN(2001)-1000) / 10)
			}
			return rt.NewFloat((r.Float64()*2 - 1) * 1e9)
		},
		Shrink: func(v rt.Value) []rt.Value {
			f, ok := v.(*rt.Float)
			if !ok || f.Val == 0 || math.IsNaN(f.Val) || math.IsInf(f.Val, 0) {
				return nil
			}
			cands := []float64{0}
			if t := math.Trunc(f.Val); t != f.Val {
				cands = append(cands, t)
			}
			if f.Val < 0 {
				cands = append(cands, -f.Val)
			}
			cands = append(cands, f.Val/2)
			var out []rt.Value
			for _, c := range cands {
				out = append(out, rt.NewFloat(c))
			}
			return out
		},
	}
}

// BoolGen generates bools; false is the simpler one.
func BoolGen() Gen {
	return Gen{
		Name: "bool",
		Generate: func(r *rand.Rand, i int) rt.Value {
			if i >= 0 && i < 2 {
				return rt.NewBool(i == 1)
			}
			return rt.NewBool(r.IntN(2) == 1)
		},
		Shrink: func(v rt.Value) []rt.Value {
			if b, ok := v.(*rt.Bool); ok && b.Val {
				return []rt.Value{rt.NewBool(false)}
			}
			return nil
		},
	}
}

var multibyte = []rune("éüñあいう日本語字語🙂😀")

// StringGen generates strings of 0 to MaxLen characters, some with
// multi-byte characters. Edges: the empty string, a lone multi-byte one.
func StringGen() Gen {
	edges := []string{"", "字", " ", "a"}
	return Gen{
		Name: "string",
		Generate: func(r *rand.Rand, i int) rt.Value {
			if s, ok := pick(edges, i); ok {
				return rt.NewString(s)
			}
			rs := make([]rune, r.IntN(MaxLen+1))
			for j := range rs {
				if r.IntN(4) == 0 {
					rs[j] = multibyte[r.IntN(len(multibyte))]
				} else {
					rs[j] = rune(0x20 + r.IntN(0x5f))
				}
			}
			return rt.NewString(string(rs))
		},
		Shrink: func(v rt.Value) []rt.Value {
			s, ok := v.(*rt.String)
			if !ok {
				return nil
			}
			var out []rt.Value
			for _, c := range shrinkSlice([]rune(s.Val), func(r rune) []rune {
				if r == 'a' {
					return nil
				}
				return []rune{'a'}
			}) {
				out = append(out, rt.NewString(string(c)))
			}
			return out
		},
	}
}

// ListGen generates lists of 0 to MaxLen elements made by elem. Edges: the
// empty list, a one-element list.
func ListGen(elem Gen) Gen {
	return Gen{
		Name: "list",
		Generate: func(r *rand.Rand, i int) rt.Value {
			n := r.IntN(MaxLen + 1)
			switch i {
			case 0:
				n = 0
			case 1:
				n = 1
			}
			items := make([]rt.Value, n)
			for j := range items {
				// The first lists after the two length edges walk through the
				// element's edge values, so that a list meets them too.
				idx := edgeSkip
				if i >= 2 && i < 2+edgeListWindow {
					idx = i - 2 + j
				}
				items[j] = elem.Generate(r, idx)
			}
			return rt.NewList(items...)
		},
		Shrink: func(v rt.Value) []rt.Value {
			l, ok := v.(*rt.List)
			if !ok {
				return nil
			}
			var out []rt.Value
			for _, c := range shrinkSlice(l.Items, elem.Shrink) {
				out = append(out, rt.NewList(c...))
			}
			return out
		},
	}
}

// shrinkSlice lists smaller slices than xs, the smallest first: empty, the
// halves, each element dropped, then each element replaced by a simpler one.
func shrinkSlice[T any](xs []T, shrinkElem func(T) []T) [][]T {
	if len(xs) == 0 {
		return nil
	}
	out := [][]T{{}}
	if len(xs) > 2 {
		out = append(out, append([]T(nil), xs[:len(xs)/2]...), append([]T(nil), xs[len(xs)/2:]...))
	}
	for i := range xs {
		c := make([]T, 0, len(xs)-1)
		c = append(c, xs[:i]...)
		c = append(c, xs[i+1:]...)
		out = append(out, c)
	}
	for i := range xs {
		for _, e := range shrinkElem(xs[i]) {
			c := append([]T(nil), xs...)
			c[i] = e
			out = append(out, c)
		}
	}
	return out
}
