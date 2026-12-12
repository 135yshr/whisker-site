package verify

import (
	"fmt"

	"github.com/135yshr/whisker/pkg/ast"
)

// A Rune is, in the solver, a signed 32-bit vector: any int32, as Go's rune is.
// A rune literal and intToRune only make code points, but a rune from Go may be
// -1 or a surrogate or above 0x10FFFF, so nothing here assumes a Rune is a code
// point. A property that holds only for code points is proved with a requires
// that says so (runeToInt(c) >= 0 && runeToInt(c) <= 1114111, say), and is not
// proved without one.

// runeToInt translates runeToInt(c): the value of the Rune as an Int, the bits
// of the Rune sign-extended, so that -1 is -1 as it is at run time.
func (t *translator) runeToInt(e *ast.CallExpr, shown ast.Expr, env scope) (val, error) {
	if len(e.Args) != 1 {
		return val{}, unsup("the call %s is not fully applied", ast.ExprString(shown))
	}
	c, err := t.expr(e.Args[0], env, nil)
	if err != nil {
		return val{}, err
	}
	if !c.sort.isRune {
		return val{}, unsup("runeToInt of something that is not a Rune (%s) is not supported", ast.ExprString(shown))
	}
	return val{term: fmt.Sprintf("((_ sign_extend 32) %s)", c.term), sort: sort{bits: 64, signed: true}}, nil
}

// intToRune translates intToRune(n): Some of the Rune with that code point, or
// None when n is no code point: negative, above 0x10FFFF, or a surrogate.
func (t *translator) intToRune(e *ast.CallExpr, shown ast.Expr, env scope) (val, error) {
	if len(e.Args) != 1 {
		return val{}, unsup("the call %s is not fully applied", ast.ExprString(shown))
	}
	n, err := t.expr(e.Args[0], env, nil)
	if err != nil {
		return val{}, err
	}
	if !n.sort.isInt() || !n.sort.signed || n.sort.bits != 64 {
		return val{}, unsup("intToRune of something that is not an Int (%s) is not supported", ast.ExprString(shown))
	}
	res := optionSort(runeSort)
	t.need(res)
	some, none := dictParts(sort{dict: &res})
	i64 := sort{bits: 64, signed: true}
	valid := fmt.Sprintf("(and (bvsge %s %s) (bvsle %s %s) (not (and (bvsge %s %s) (bvsle %s %s))))",
		n.term, bvLit(0, i64), n.term, bvLit(0x10FFFF, i64), n.term, bvLit(0xD800, i64), n.term, bvLit(0xDFFF, i64))
	term := fmt.Sprintf("(ite %s %s %s)", valid, some.build([]string{fmt.Sprintf("((_ extract 31 0) %s)", n.term)}), none.build(nil))
	return val{term: term, sort: res}, nil
}
