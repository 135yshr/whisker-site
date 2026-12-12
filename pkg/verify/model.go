package verify

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/135yshr/whisker/pkg/token"
)

// sexp is an S-expression of the solver's answer: an atom, or a list of them.
type sexp struct {
	atom string
	list []sexp
}

func (e sexp) isAtom() bool { return e.list == nil }

// readSexps reads every S-expression in text. A symbol quoted with bars is read
// without them.
func readSexps(text string) []sexp {
	var toks []string
	for i := 0; i < len(text); {
		switch text[i] {
		case '(', ')':
			toks = append(toks, text[i:i+1])
			i++
		case ' ', '\t', '\n', '\r':
			i++
		case '"':
			// A string literal, quotes kept; "" inside it is a quote.
			j := i + 1
			for j < len(text) {
				if text[j] == '"' {
					if j+1 < len(text) && text[j+1] == '"' {
						j += 2
						continue
					}
					break
				}
				j++
			}
			end := min(j+1, len(text))
			toks = append(toks, text[i:end])
			i = end
		case '|':
			j := strings.IndexByte(text[i+1:], '|')
			if j < 0 {
				j = len(text) - i - 1
			}
			toks = append(toks, text[i+1:i+1+j])
			i += j + 2
		default:
			j := i
			for j < len(text) && !strings.ContainsRune("() \t\n\r", rune(text[j])) {
				j++
			}
			toks = append(toks, text[i:j])
			i = j
		}
	}
	var out []sexp
	for len(toks) > 0 {
		var e sexp
		e, toks = readSexp(toks)
		out = append(out, e)
	}
	return out
}

func readSexp(toks []string) (e sexp, rest []string) {
	switch toks[0] {
	case "(":
		toks = toks[1:]
		list := []sexp{}
		for len(toks) > 0 && toks[0] != ")" {
			var el sexp
			el, toks = readSexp(toks)
			list = append(list, el)
		}
		if len(toks) > 0 {
			toks = toks[1:]
		}
		return sexp{list: list}, toks
	case ")":
		return sexp{list: []sexp{}}, toks[1:]
	}
	return sexp{atom: toks[0]}, toks[1:]
}

// parseModel reads z3's answer to get-value, `((x #x...) (xs (cons_L #x...
// nil_L)))`, into symbol → value.
func parseModel(text string) map[string]sexp {
	m := map[string]sexp{}
	for _, top := range readSexps(text) {
		for _, pair := range top.list {
			if len(pair.list) == 2 && pair.list[0].isAtom() {
				m[pair.list[0].atom] = pair.list[1]
			}
		}
	}
	return m
}

// formatModel writes a counterexample's parameters as `x = 1, y = -2`: each
// number read as signed or unsigned the way its type is, a list as `[1, 2]`,
// and a tuple, whose elements are parameters of their own, put back together
// as `(1, true)`.
func formatModel(params []Param, model map[string]sexp) string {
	var parts []string
	for i := 0; i < len(params); {
		p := params[i]
		if p.Path == nil {
			parts = append(parts, fmt.Sprintf("%s = %s", p.Name, decode(valueOf(model, p), p)))
			i++
			continue
		}
		j := i + 1
		for j < len(params) && params[j].Name == p.Name && params[j].Path != nil {
			j++
		}
		parts = append(parts, fmt.Sprintf("%s = %s", p.Name, tuple(params[i:j], 0, model, nil)))
		i = j
	}
	return strings.Join(parts, ", ")
}

// modelArgs writes a counterexample's parameters as the arguments of a call,
// one Whisker expression each: a tuple put back together, and an unsigned
// 64-bit number written as a UInt wherever it is, in a tuple, a list, a dict,
// a struct or a variant too. A string that is not valid UTF-8 cannot be written
// in Whisker, which has no escape for a byte: it is a placeholder literal, and
// raw says which bytes each placeholder stands for (see sourceOut). A Rune that
// is no code point is a placeholder too, and runes says which Rune each stands
// for.
func modelArgs(params []Param, model map[string]sexp) (args []string, raw map[string]string, runes map[rune]rune) {
	// A placeholder must be no code point of the model's, or the run could
	// not tell the two apart. Which code points the model's Runes are is known
	// once the arguments are written, so they are written a second time with
	// placeholders that are none of them. Only a model with a Rune at every
	// code point of plane 16 leaves none: its placeholder is then written
	// twice, and the run refuses the call (see compiler.RunCall), so the
	// counterexample is unconfirmed, never wrong.
	args, raw, runes, seen := modelArgsOnce(params, model, nil)
	if len(runes) == 0 || len(seen) == 0 {
		return args, raw, runes
	}
	args, raw, runes, _ = modelArgsOnce(params, model, seen)
	return args, raw, runes
}

func modelArgsOnce(params []Param, model map[string]sexp, taken map[rune]bool) (args []string, raw map[string]string, runes map[rune]rune, seen map[rune]bool) {
	src := &sourceOut{taken: taken}
	for i := 0; i < len(params); {
		p := params[i]
		if p.Path == nil {
			args = append(args, write(valueOf(model, p), p, src))
			i++
			continue
		}
		j := i + 1
		for j < len(params) && params[j].Name == p.Name && params[j].Path != nil {
			j++
		}
		args = append(args, tuple(params[i:j], 0, model, src))
		i = j
	}
	return args, src.raw, src.runes, src.seen
}

// valueOf is the value the model gives a parameter. z3 leaves out a value that
// does not matter: any will do.
func valueOf(model map[string]sexp, p Param) sexp {
	if v, ok := model[p.Sym]; ok {
		return v
	}
	switch {
	case p.Dict != nil:
		return emptyDict(p)
	case p.Data != nil:
		return defaultData(p)
	case p.Elem != nil:
		return sexp{atom: "nil"}
	case p.Float:
		return sexp{list: []sexp{{atom: "_"}, {atom: "+zero"}, {atom: "11"}, {atom: "53"}}}
	case p.Sort == "String":
		return sexp{atom: `""`}
	case p.Bits == 0:
		return sexp{atom: "false"}
	}
	return sexp{atom: "#x0"}
}

// tuple writes the elements of a tuple parameter, whose paths agree before
// depth, as one tuple; as source when src is not nil (see write).
func tuple(elems []Param, depth int, model map[string]sexp, src *sourceOut) string {
	var parts []string
	for i := 0; i < len(elems); {
		if len(elems[i].Path) == depth+1 {
			parts = append(parts, write(valueOf(model, elems[i]), elems[i], src))
			i++
			continue
		}
		j := i + 1
		for j < len(elems) && len(elems[j].Path) > depth+1 && elems[j].Path[depth] == elems[i].Path[depth] {
			j++
		}
		parts = append(parts, tuple(elems[i:j], depth+1, model, src))
		i = j
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

// unwrapAs takes off the sort a constructor is sometimes given, as in
// (as nil_L L).
func unwrapAs(v sexp) sexp {
	if !v.isAtom() && len(v.list) == 3 && v.list[0].atom == "as" {
		return v.list[1]
	}
	return v
}

// decode writes a value of the solver's as the program would.
func decode(v sexp, p Param) string {
	return write(v, p, nil)
}

// write is decode, or, when src is not nil, the value as Whisker source: a
// UInt has its suffix, at any depth, so that a call of the function on it
// type-checks.
func write(v sexp, p Param, src *sourceOut) string {
	if p.Data != nil {
		return decodeData(v, p, src)
	}
	if p.Dict != nil {
		return decodeDict(v, p, src)
	}
	v = unwrapAs(v)
	if p.Fields != nil {
		// (mk_T a b): the fields are the arguments.
		var parts []string
		if !v.isAtom() && len(v.list) == len(p.Fields)+1 {
			for i, f := range p.Fields {
				parts = append(parts, write(v.list[i+1], f, src))
			}
		}
		return "(" + strings.Join(parts, ", ") + ")"
	}
	if p.Elem != nil {
		var items []string
		for !v.isAtom() && len(v.list) == 3 && strings.HasPrefix(v.list[0].atom, "cons_") {
			items = append(items, write(v.list[1], *p.Elem, src))
			v = unwrapAs(v.list[2])
		}
		return "[" + strings.Join(items, ", ") + "]"
	}
	if p.Float {
		return decodeFloat(v)
	}
	if p.Sort == "String" {
		return showString(v, src)
	}
	lit := v.atom
	if lit == "true" || lit == "false" {
		return lit
	}
	if p.Rune {
		// A code point is written as a rune literal, which is also how a
		// program says it, so it serves as source as well.
		n := number(lit, p).Int64()
		if !token.ValidRune(n) {
			// A rune from Go need not be a code point, and no literal
			// writes one: it is shown as the number it is (runeToInt), and
			// as source it is a placeholder a run puts the Rune in place of.
			if src != nil {
				return src.runeSource(rune(n))
			}
			return strconv.FormatInt(n, 10)
		}
		if src != nil {
			src.sawRune(rune(n))
		}
		return token.QuoteRune(rune(n))
	}
	if src != nil && p.Bits == 64 && !p.Signed {
		return number(lit, p).String() + "u"
	}
	return number(lit, p).String()
}

// number reads a bit vector the solver wrote, `#x...` or `#b...`, as the number
// it is for the parameter: signed or unsigned the way its type is.
func number(lit string, p Param) *big.Int {
	n := new(big.Int)
	switch {
	case strings.HasPrefix(lit, "#x"):
		n.SetString(lit[2:], 16)
	case strings.HasPrefix(lit, "#b"):
		n.SetString(lit[2:], 2)
	}
	if p.Signed && p.Bits > 0 && n.Bit(p.Bits-1) == 1 {
		n.Sub(n, new(big.Int).Lsh(big.NewInt(1), uint(p.Bits)))
	}
	return n
}

// decodeFloat writes a Float the solver wrote, `(fp #b0 #b... #x...)` or one of
// `(_ +zero 11 53)`, `(_ -zero 11 53)`, `(_ +oo 11 53)`, `(_ -oo 11 53)` and
// `(_ NaN 11 53)`, the way Go writes a float64, with a point or an exponent so
// that it reads as a Float.
func decodeFloat(v sexp) string {
	var f float64
	switch {
	case len(v.list) == 4 && v.list[0].atom == "_":
		switch v.list[1].atom {
		case "+zero":
			f = 0
		case "-zero":
			f = math.Copysign(0, -1)
		case "+oo":
			f = math.Inf(1)
		case "-oo":
			f = math.Inf(-1)
		default:
			f = math.NaN()
		}
	case len(v.list) == 4 && v.list[0].atom == "fp":
		bits := func(e sexp) uint64 {
			lit := e.atom
			var n uint64
			switch {
			case len(lit) > 2 && lit[:2] == "#x":
				n, _ = strconv.ParseUint(lit[2:], 16, 64)
			case len(lit) > 2 && lit[:2] == "#b":
				n, _ = strconv.ParseUint(lit[2:], 2, 64)
			}
			return n
		}
		f = math.Float64frombits(bits(v.list[1])<<63 | bits(v.list[2])<<52 | bits(v.list[3]))
	default:
		f = math.NaN()
	}
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "+Inf"
	case math.IsInf(f, -1):
		return "-Inf"
	}
	out := strconv.FormatFloat(f, 'g', -1, 64)
	if !strings.ContainsAny(out, ".e") {
		out += ".0"
	}
	return out
}
