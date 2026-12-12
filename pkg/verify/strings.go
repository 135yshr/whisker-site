package verify

import (
	"crypto/rand"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/135yshr/whisker/pkg/ast"
	"github.com/135yshr/whisker/pkg/token"
)

// A String is translated to the SMT-LIB sort String, with the solver set to
// its 8-bit alphabet (set-option :encoding ascii), in which every character is
// 0 to 255. So a character of the solver's is a byte of the program's, and a
// string is a sequence of bytes, as it is in the runtime: equality,
// concatenation and length mean there what they mean here. A string need not
// be valid UTF-8, and no literal is refused. A literal is its UTF-8 bytes.

// hasStrings reports whether the script being written uses the theory of
// strings: a parameter, a local or a datatype of String, or a literal.
func (t *translator) hasStrings() bool {
	if t.usesStrings {
		return true
	}
	for _, group := range [][]string{t.datatypes, t.funs, t.decls, t.defs} {
		for _, d := range group {
			if strings.Contains(d, "String") {
				return true
			}
		}
	}
	return false
}

// stringLit writes a string as a literal of SMT-LIB, a character for each of
// its bytes: a quote is doubled, a printable ASCII byte stands for itself, and
// any other byte, a backslash included, is \u{...} of its value, which is also
// how the solver writes it back.
func stringLit(v string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(v); i++ {
		switch c := v[i]; {
		case c == '"':
			b.WriteString(`""`)
		case c >= 0x20 && c <= 0x7E && c != '\\':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, `\u{%x}`, c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// stringOp translates a concatenation of two strings; == and != are the same
// for every sort and are not here. The checker allows no other operator on
// strings (< and its kin compare numbers only), so there is no ordering to
// translate.
func (t *translator) stringOp(e *ast.BinaryExpr, l, r val) (val, error) {
	if e.Op == token.PLUS {
		term := fmt.Sprintf("(str.++ %s %s)", l.term, r.term)
		if t.concats == nil {
			t.concats = map[string][2]val{}
		}
		t.concats[term] = [2]val{l, r}
		return val{term: term, sort: stringSort}, nil
	}
	return val{}, unsup("the operator in %s is not supported on strings", ast.ExprString(e))
}

// readString reads a string the solver wrote, `"a""b\u{e9}"`, as the text it
// is, a byte for each character. ok is false for anything that is not such a literal.
func readString(lit string) (s string, ok bool) {
	if len(lit) < 2 || lit[0] != '"' || lit[len(lit)-1] != '"' {
		return "", false
	}
	body := lit[1 : len(lit)-1]
	var b strings.Builder
	for i := 0; i < len(body); {
		switch {
		case body[i] == '"' && i+1 < len(body) && body[i+1] == '"':
			b.WriteByte('"')
			i += 2
		case body[i] == '\\' && i+2 < len(body) && body[i+1] == 'u' && body[i+2] == '{':
			end := strings.IndexByte(body[i:], '}')
			if end < 0 {
				return "", false
			}
			n, err := strconv.ParseUint(body[i+3:i+end], 16, 32)
			if err != nil || n > 0xFF {
				return "", false
			}
			b.WriteByte(byte(n))
			i += end + 1
		case body[i] == '\\' && i+5 < len(body) && body[i+1] == 'u':
			n, err := strconv.ParseUint(body[i+2:i+6], 16, 32)
			if err != nil || n > 0xFF {
				return "", false
			}
			b.WriteByte(byte(n))
			i += 6
		default:
			b.WriteByte(body[i])
			i++
		}
	}
	return b.String(), true
}

// showString writes a string of the solver's the way the program would write
// it: quoted, with what is not printable escaped. When src is not nil it is
// written as Whisker source instead (see quoteSource).
func showString(v sexp, src *sourceOut) string {
	if s, ok := stringValue(v); ok {
		return quote(s, src)
	}
	return "(a string the solver did not write out)"
}

// quote writes s quoted: as Go escapes it to be shown, bytes that are not
// UTF-8 as \x.., or, when src is not nil, as Whisker source (see quoteSource).
func quote(s string, src *sourceOut) string {
	if src != nil {
		return src.quoteSource(s)
	}
	return strconv.Quote(s)
}

// sourceOut collects what the arguments of a call, written as Whisker source,
// cannot say. Whisker has no escape for a byte, and must not get one, so a
// string that is not valid UTF-8 is written as a placeholder literal, and raw
// maps each placeholder to the bytes it stands for. The run that confirms the
// counterexample (see compiler.RunCall) puts the bytes in its Go.
//
// A Rune that is no code point, -1 or a surrogate, which a rune from Go may
// be, has no literal either: it is a placeholder rune literal, a code point of
// the private use plane 16 that no Rune of the model's is (see modelArgs), and
// runes says which Rune each placeholder stands for.
type sourceOut struct {
	raw map[string]string
	// nonce is in every placeholder's name, so that a string of the model's
	// that is valid UTF-8 does not read as one.
	nonce string
	runes map[rune]rune
	// taken are the code points of plane 16 the model's Runes are, which no
	// placeholder may be; seen collects them as the arguments are written.
	taken, seen map[rune]bool
	// next is the code point the next placeholder is looked for from.
	next rune
}

// The code points a placeholder for a Rune may be: the private use plane 16.
const (
	firstRunePlaceholder rune = 0x100000
	lastRunePlaceholder  rune = 0x10FFFF
)

// sawRune notes a code point of the model's written as a rune literal.
func (o *sourceOut) sawRune(r rune) {
	if r < firstRunePlaceholder {
		return
	}
	if o.seen == nil {
		o.seen = map[rune]bool{}
	}
	o.seen[r] = true
}

// runeSource writes a Rune that is no code point as a placeholder (see
// sourceOut): the first code point of plane 16 that is neither taken nor a
// placeholder already.
func (o *sourceOut) runeSource(r rune) string {
	if o.runes == nil {
		o.runes = map[rune]rune{}
		o.next = firstRunePlaceholder
	}
	for o.next <= lastRunePlaceholder && o.taken[o.next] {
		o.next++
	}
	if o.next > lastRunePlaceholder {
		// Every code point of the plane is a Rune of the model's. The Rune is
		// written as the last one all the same: the run finds it more than
		// once and refuses the call (see modelArgs).
		o.runes[lastRunePlaceholder] = r
		return token.QuoteRune(lastRunePlaceholder)
	}
	p := o.next
	o.next++
	o.runes[p] = r
	return token.QuoteRune(p)
}

// quoteSource writes s as a Whisker string literal, or, when s is not valid
// UTF-8, as a placeholder (see sourceOut). Whisker has escapes for a quote, a
// backslash, a newline, a tab and a carriage return only, so every other
// character is written as it is: \a or \x01, as Go would write them, do not
// parse.
func (o *sourceOut) quoteSource(s string) string {
	if !utf8.ValidString(s) {
		if o.raw == nil {
			o.raw = map[string]string{}
			o.nonce = rand.Text()
		}
		name := fmt.Sprintf("whisker-raw-bytes-%s-%d", o.nonce, len(o.raw))
		o.raw[name] = s
		return `"` + name + `"`
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// maxShownString caps the text a counterexample's string is read to, since
// str.power can ask for any number of copies.
const maxShownString = 1 << 12

// stringValue reads a string's value as the solver gives it: a literal, or, as
// z3 sometimes writes one, literals joined with str.++ and repeated with
// str.power.
func stringValue(v sexp) (string, bool) {
	if v.isAtom() {
		return readString(v.atom)
	}
	if len(v.list) == 0 || !v.list[0].isAtom() {
		return "", false
	}
	switch args := v.list[1:]; v.list[0].atom {
	case "str.++":
		var b strings.Builder
		for _, a := range args {
			s, ok := stringValue(a)
			if !ok || b.Len()+len(s) > maxShownString {
				return "", false
			}
			b.WriteString(s)
		}
		return b.String(), true
	case "str.power":
		if len(args) != 2 || !args[1].isAtom() {
			return "", false
		}
		s, ok := stringValue(args[0])
		n, err := strconv.Atoi(args[1].atom)
		if !ok || err != nil || n < 0 || (s != "" && n > maxShownString/len(s)) {
			return "", false
		}
		return strings.Repeat(s, n), true
	}
	return "", false
}

// bytesUnrolled is how many of the first bytes of a string the solver is told
// what they are (see toBytes).
const bytesUnrolled = 4

// toBytes translates toBytes(s), the bytes of a string as a list of Ints. The
// bytes of a string written out are written out as a list. The bytes of any
// other string are bytes_of(s), a function the solver knows nothing of but
// what is stated of it, which is all that is true of it and all a proof can
// use:
//
//	len(bytes_of(s)) = len(s)
//	every element of bytes_of(s) is 0 to 255, for each index (see is_bytes)
//
// It is not defined by recursion, as len and the others over a list are,
// because the solver would unfold the definition without end on a string it
// does not know, and a proof about the elements would not finish; so what is
// stated of it is what a proof needs. A character of the solver's is a byte
// (see above), so its code is 0 to 255.
func (t *translator) toBytes(e *ast.CallExpr, shown ast.Expr, env scope) (val, error) {
	if len(e.Args) != 1 {
		return val{}, unsup("the call %s is not fully applied", ast.ExprString(shown))
	}
	a, err := t.expr(e.Args[0], env, nil)
	if err != nil {
		return val{}, err
	}
	if !a.sort.isStr {
		return val{}, unsup("toBytes of something that is not a string (%s) is not supported", ast.ExprString(shown))
	}
	n := sort{bits: 64, signed: true}
	list := sort{elem: &n}
	t.need(list)
	t.usesStrings = true
	l := list.smt()
	if lit, ok := readString(a.term); ok {
		term := nilOf(list)
		for i := len(lit) - 1; i >= 0; i-- {
			term = fmt.Sprintf("(cons_%s %s %s)", l, bvLit(int64(lit[i]), n), term)
		}
		return val{term: term, sort: list}, nil
	}
	res := val{term: fmt.Sprintf("(bytes_of %s)", a.term), sort: list}
	size := t.lengthOf(res)
	if !t.declared["bytes_of"] {
		t.declared["bytes_of"] = true
		t.funs = append(t.funs, fmt.Sprintf("(declare-fun bytes_of (String) %s)", l), fmt.Sprintf("(declare-fun is_bytes (%s) Bool)", l))
		// Each element of a list that is_bytes is a byte, for each index, so
		// that what is proved of the elements can take one at a time (see the
		// filter in builtins.go). The list of the bytes of a string is_bytes,
		// said of each below. A fact about every list would stop the solver
		// from finding a string to give as a counterexample.
		nth, zero := t.nthFun(list), bvLit(0, n)
		t.assumptions = append(t.assumptions, fmt.Sprintf(
			"(forall ((l %s) (i (_ BitVec 64))) (! (=> (and (bvsge i %s) (bvslt i (len_%s l)) (is_bytes l)) (and (bvsge (%s l i) %s) (bvsle (%s l i) %s))) :pattern ((%s l i))))",
			l, zero, l, nth, zero, nth, bvLit(255, n), nth))
	}
	t.assumptions = append(t.assumptions, fmt.Sprintf("(= %s %s)", size.term, t.stringLength(a).term), fmt.Sprintf("(is_bytes %s)", res.term))
	// What the bytes are, for a string of up to bytesUnrolled of them: the
	// list is nil where the string ends, and has the code of the character
	// where it does not. They are facts about the first elements one by one,
	// since a fact about each would need the solver to count, which it does
	// not do for a list. A longer string has its first bytesUnrolled bytes
	// tied, and the rest are only known to be bytes (see bytesAgree).
	rest := res.term
	for j := 0; j < bytesUnrolled; j++ {
		t.assumptions = append(t.assumptions,
			fmt.Sprintf("(=> (= (str.len %s) %d) (= %s %s))", a.term, j, rest, nilOf(list)),
			fmt.Sprintf("(=> (> (str.len %s) %d) (and %s (= %s ((_ int2bv 64) (str.to_code (str.at %s %d))))))",
				a.term, j, isCons(list, rest), hd(list, rest), a.term, j))
		rest = tl(list, rest)
	}
	t.bytesTaken++
	if !contains(t.bytesArgs, a.term) {
		t.bytesArgs = append(t.bytesArgs, a.term)
	}
	return res, nil
}

// bytesAsked is what is asked of a model to check its bytes of strings: each
// string of bytesArgs that script takes the bytes of, followed by its bytes.
func bytesAsked(script string, bytesArgs []string) []string {
	var asked []string
	for _, arg := range bytesArgs {
		if strings.Contains(script, "(bytes_of "+arg+")") {
			asked = append(asked, arg, "(bytes_of "+arg+")")
		}
	}
	return asked
}

// bytesAgree checks a model the solver gave against what bytes_of is: the
// solver knows only some of what it is (see toBytes), so a model may give a
// string and bytes that are not the string's. values is what the model gave
// for the n terms of bytesAsked, and the answer is whether each pair is a
// string and its own bytes. What cannot be read is not a match.
func bytesAgree(values sexp, n int) bool {
	if len(values.list) != n {
		return false
	}
	pairs := values.list
	for i := 0; i < len(pairs); i += 2 {
		if len(pairs[i].list) != 2 || len(pairs[i+1].list) != 2 || !bytesMatch(pairs[i].list[1], pairs[i+1].list[1]) {
			return false
		}
	}
	return true
}

// bytesMatch reports whether list, a list of bit vectors as the solver wrote
// it, is the bytes of str, a string as it wrote it.
func bytesMatch(str, list sexp) bool {
	want, ok := stringValue(str)
	if !ok {
		return false
	}
	var got []byte
	for list = unwrapAs(list); !list.isAtom() && len(list.list) == 3 && strings.HasPrefix(list.list[0].atom, "cons_"); list = unwrapAs(list.list[2]) {
		lit := list.list[1].atom
		var n uint64
		var err error
		switch {
		case strings.HasPrefix(lit, "#x"):
			n, err = strconv.ParseUint(lit[2:], 16, 64)
		case strings.HasPrefix(lit, "#b"):
			n, err = strconv.ParseUint(lit[2:], 2, 64)
		default:
			return false
		}
		if err != nil || n > 0xFF {
			return false
		}
		got = append(got, byte(n))
	}
	if !list.isAtom() || !strings.HasPrefix(list.atom, "nil_") {
		return false
	}
	return string(got) == want
}
