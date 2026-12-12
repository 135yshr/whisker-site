// Package runepkg is a throwaway Go package for probing the Rune bridge.
package runepkg

import "fmt"

type Glyph struct {
	Ch    rune
	Code  int32
	Chars []rune
}

func MakeGlyph() Glyph { return Glyph{Ch: 'g', Code: 7, Chars: []rune{'x', 'y'}} }

func PtrGlyph() *Glyph { return &Glyph{Ch: 'p', Code: 8} }

func Neg() rune { return -1 }

func RuneMap() map[string]rune { return map[string]rune{"a": 'A'} }

func KeyedByRune() map[rune]string { return map[rune]string{'a': "A"} }

func OptRune(ok bool) *rune {
	if !ok {
		return nil
	}
	r := 'z'
	return &r
}

func TakeRunes(rs []rune) string { return string(rs) }

func TakeMap(m map[string]rune) int { return len(m) }

func Pair() (rune, rune) { return 'a', 'b' }

func Nested() [][]rune { return [][]rune{{'a'}, {'b', 'c'}} }

func Arr() [2]rune { return [2]rune{'q', 'r'} }

type Letter rune

func MakeLetter() Letter { return Letter('L') }

func Echo(r rune) rune { return r }

func Int32s() []int32 { return []int32{1, 2} }

var Var rune = 'v'

const Big = 0x110000

func Variadic(rs ...rune) int { return len(rs) }

func (g Glyph) First() rune { return g.Ch }

func Fn() func(rune) rune { return func(r rune) rune { return r + 1 } }

type Holder struct{ R rune }

func (h *Holder) Get() rune { return h.R }

func NewHolder() *Holder { return &Holder{R: 'h'} }

func RuneErr() (rune, error) { return 'e', nil }

func TakeInt32(n int32) int32 { return n }

func TakeAny(v any) string { return fmt.Sprintf("%T %v", v, v) }

func TakeLetter(l Letter) string { return string(l) }

func TakeGlyph(g Glyph) string { return string(g.Ch) }

func (l Letter) Upper() Letter { return l - 32 }

func (l Letter) Name() string { return "letter " + string(l) }

func (g Glyph) Has(l Letter) bool { return g.Ch == rune(l) }

type Letters []rune

func MakeLetters() Letters { return Letters{'a', 'b'} }
