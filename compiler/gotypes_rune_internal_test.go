package compiler

import (
	"strings"
	"testing"

	"github.com/135yshr/whisker/pkg/types"
)

const runeGo = `package p

type R rune
type I int32

const C = 'x'
const T rune = 'y'

func IsUpper(r rune) bool { return r > 64 }
func Next(r rune) rune { return r + 1 }
func Int32(n int32) int32 { return n }
func Decode(s string) (rune, int) { return 0, 0 }
func Runes(s string) []rune { return nil }
func Plain(n I) I { return n }
`

// Go's rune crosses as a Rune; a typed int32 stays an Int, and an untyped
// rune constant is a Rune. This goes through the real loader.
func TestGoRuneCrossesAsRune(t *testing.T) {
	m := memSource{"example.com/p": memPackage(t, "example.com/p", runeGo)}
	gp := newGoPackages(m, m.load)
	for written, want := range map[string]string{"c": "rune", "t": "rune"} {
		got, err := gp.Member("example.com/p", written)
		if err != nil {
			t.Fatal(err)
		}
		if got.Kind != types.GoConstMember || got.Type == nil || got.Type.String() != want {
			t.Errorf("%s has type %v, want %s", written, got.Type, want)
		}
	}
	for written, want := range map[string]string{
		"is_upper": "(rune) -> bool",
		"next":     "(rune) -> rune",
		"int32":    "(int) -> int",
		"decode":   "(string) -> (rune, int)",
		"runes":    "(string) -> List[rune]",
		"plain":    "(p.I) -> p.I",
	} {
		got, err := gp.Member("example.com/p", written)
		if err != nil {
			t.Fatal(err)
		}
		if got.Func == nil {
			t.Fatalf("%s is not a function", written)
		}
		if s := goFuncShape(got.Func); !strings.Contains(s, want) {
			t.Errorf("%s is %s, want %s", written, s, want)
		}
	}
}

func goFuncShape(f *types.GoFunc) string {
	var ps, rs []string
	for _, p := range f.Params {
		ps = append(ps, p.Type.String())
	}
	for _, r := range f.Results {
		rs = append(rs, r.String())
	}
	res := strings.Join(rs, ", ")
	if len(rs) > 1 {
		res = "(" + res + ")"
	}
	return "(" + strings.Join(ps, ", ") + ") -> " + res
}
