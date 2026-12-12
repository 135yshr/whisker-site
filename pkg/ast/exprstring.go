package ast

import (
	"reflect"
	"strconv"
	"strings"

	"github.com/135yshr/whisker/pkg/dialect"
	"github.com/135yshr/whisker/pkg/token"
)

// ExprString writes an expression back as source, in one fixed spelling that
// belongs to no dialect: the returned value is `result`. It is what a contract
// violation quotes, and every backend builds that quotation from this one
// function, so that they cannot disagree about it.
//
// Parentheses are put back where precedence needs them. A construct it does not
// write out (a lambda, a match, a map) is shown as `…`.
func ExprString(e Expr) string {
	return exprString(e, 0, &exprCtx{res: "result"})
}

// exprCtx is how an expression is spelled: the word for the returned value, and
// the dialect whose words name a built-in sum type, nil for none.
type exprCtx struct {
	res string
	d   *dialect.Dialect
}

// ExprStringSpelled is ExprString in Whisker's words: the returned value is
// written as Whisker has it (`result`), and so is a built-in sum type or
// constructor. A contract violation quotes its clause in
// the program's own words.
func ExprStringSpelled(e Expr) string {
	return exprString(e, 0, &exprCtx{res: "result", d: dialect.Whisker})
}

// ClauseNames lists the names a contract clause mentions, once each in the order
// they are first met: identifiers, and `result` for the returned value. A
// violation reports the value of each that is a parameter or the result.
func ClauseNames(e Expr) []string {
	var out []string
	seen := map[string]bool{}
	add := func(n string) {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	var visit func(v reflect.Value)
	visit = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Pointer, reflect.Interface:
			if v.IsNil() {
				return
			}
			switch n := v.Interface().(type) {
			case *Ident:
				add(n.Name)
				return
			case *ResultExpr:
				add("result")
				return
			}
			visit(v.Elem())
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				if v.Type().Field(i).IsExported() {
					visit(v.Field(i))
				}
			}
		case reflect.Slice:
			for i := 0; i < v.Len(); i++ {
				visit(v.Index(i))
			}
		}
	}
	visit(reflect.ValueOf(e))
	return out
}

// binary operator precedence, loosest first.
func binPrec(t token.TokenType) int {
	switch t {
	case token.OR:
		return 1
	case token.AND:
		return 2
	case token.EQ, token.NEQ:
		return 3
	case token.LT, token.GT, token.LTE, token.GTE:
		return 4
	case token.PLUS, token.MINUS:
		return 5
	case token.STAR, token.SLASH, token.PERCENT:
		return 6
	}
	return 0
}

var binOps = map[token.TokenType]string{
	token.PLUS: "+", token.MINUS: "-", token.STAR: "*", token.SLASH: "/", token.PERCENT: "%",
	token.EQ: "==", token.NEQ: "!=", token.LT: "<", token.GT: ">", token.LTE: "<=", token.GTE: ">=",
	token.AND: "&&", token.OR: "||",
}

const precUnary, precPostfix = 7, 8

func exprString(e Expr, parent int, x *exprCtx) string {
	switch e := e.(type) {
	case *IntLit:
		return strconv.FormatInt(e.Value, 10)
	case *UIntLit:
		return strconv.FormatUint(e.Value, 10) + "u"
	case *RuneLit:
		return token.QuoteRune(e.Value)
	case *FloatLit:
		s := strconv.FormatFloat(e.Value, 'g', -1, 64)
		if !strings.ContainsAny(s, ".eEn") {
			s += ".0"
		}
		return s
	case *StringLit:
		return strconv.Quote(e.Value)
	case *BoolLit:
		return strconv.FormatBool(e.Value)
	case *UnitLit:
		return "nil"
	case *Ident:
		return x.d.SpellSum(e.Name)
	case *ResultExpr:
		return x.res
	case *UnaryExpr:
		op := "-"
		if e.Op == token.NOT {
			op = "!"
		}
		s := op + exprString(e.Right, precUnary, x)
		if parent > precUnary {
			return "(" + s + ")"
		}
		return s
	case *BinaryExpr:
		p := binPrec(e.Op)
		op, ok := binOps[e.Op]
		if !ok {
			op = e.Token.Literal
		}
		// Operators associate to the left, so an equal-precedence operand on
		// the right needs its parentheses.
		s := exprString(e.Left, p, x) + " " + op + " " + exprString(e.Right, p+1, x)
		if parent > p {
			return "(" + s + ")"
		}
		return s
	case *CallExpr:
		args := make([]string, len(e.Args))
		for i, a := range e.Args {
			args[i] = exprString(a, 0, x)
		}
		return exprString(e.Fn, precPostfix, x) + "(" + strings.Join(args, ", ") + ")"
	case *MemberExpr:
		return exprString(e.Object, precPostfix, x) + "." + e.Member
	case *TryExpr:
		if e.Map != nil {
			return exprString(e.X, precPostfix, x) + " ? " + exprString(e.Map, precPostfix, x)
		}
		return exprString(e.X, precPostfix, x) + "?"
	case *MatchExpr:
		if e.Try != nil {
			if e.Try.Map != nil {
				return exprString(e.Subject, precPostfix, x) + " ? " + exprString(e.Try.Map, precPostfix, x)
			}
			return exprString(e.Subject, precPostfix, x) + "?"
		}
	case *IndexExpr:
		return exprString(e.Left, precPostfix, x) + "[" + exprString(e.Index, 0, x) + "]"
	case *ListLit:
		items := make([]string, len(e.Items))
		for i, a := range e.Items {
			items[i] = exprString(a, 0, x)
		}
		return "[" + strings.Join(items, ", ") + "]"
	case *TupleLit:
		items := make([]string, len(e.Elems))
		for i, a := range e.Elems {
			items[i] = exprString(a, 0, x)
		}
		return "(" + strings.Join(items, ", ") + ")"
	case *PipeExpr:
		s := exprString(e.Left, 1, x) + " |> " + exprString(e.Right, 1, x)
		if parent > 0 {
			return "(" + s + ")"
		}
		return s
	}
	return "…"
}
