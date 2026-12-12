package whisker_test

import (
	"strings"
	"testing"

	"github.com/135yshr/whisker/pkg/ast"
	"github.com/135yshr/whisker/pkg/whisker"
)

func TestRuneLiteralAndType(t *testing.T) {
	prog := parseWsk(t, "fn f(a Rune) Rune { 'あ' }\n")
	fn := prog.Stmts[0].(*ast.FuncStmt)
	if bt, ok := fn.Params[0].TypeAnn.(*ast.BasicType); !ok || bt.Name != "rune" {
		t.Errorf("param type = %#v, want BasicType rune", fn.Params[0].TypeAnn)
	}
	lit, ok := fn.Body[0].(*ast.ReturnStmt).Value.(*ast.RuneLit)
	if !ok || lit.Value != 'あ' {
		t.Errorf("body = %#v, want RuneLit あ", fn.Body[0])
	}
}

func TestRuneLiteralValues(t *testing.T) {
	cases := map[string]rune{
		`'a'`: 'a', `'\n'`: '\n', `'\t'`: '\t', `'\r'`: '\r', `'\\'`: '\\', `'\''`: '\'',
		`'\u{3042}'`: 'あ', `'\u{10FFFF}'`: 0x10FFFF, `'\u{0}'`: 0,
	}
	for src, want := range cases {
		prog := parseWsk(t, "x := "+src+"\n")
		lit, ok := prog.Stmts[0].(*ast.VarStmt).Value.(*ast.RuneLit)
		if !ok || lit.Value != want {
			t.Errorf("%s = %#v, want %U", src, prog.Stmts[0], want)
		}
	}
}

func TestRuneLiteralErrors(t *testing.T) {
	cases := map[string]string{
		`''`:           "empty",
		`'ab'`:         "one code point",
		`'\u{D800}'`:   "surrogate",
		`'\u{110000}'`: "0x10FFFF",
		`'\q'`:         "unknown escape",
		`'a`:           "",
	}
	for src, why := range cases {
		_, errs := whisker.Parse("x := "+src+"\n", "p.wsk")
		if len(errs) == 0 {
			t.Errorf("%s: no error", src)
			continue
		}
		if !strings.Contains(errs[0].Error(), why) {
			t.Errorf("%s: error %q lacks %q", src, errs[0], why)
		}
	}
}

func TestRunePatterns(t *testing.T) {
	prog := parseWsk(t, "fn f(c Rune) Int {\n\tmatch c {\n\t\t'a' => 1\n\t\t'b'..'z' => 2\n\t\t_ => 3\n\t}\n}\n")
	m := prog.Stmts[0].(*ast.FuncStmt).Body[0].(*ast.ReturnStmt).Value.(*ast.MatchExpr)
	if lp, ok := m.Arms[0].Pattern.(*ast.LiteralPattern); !ok || lp.Value.(*ast.RuneLit).Value != 'a' {
		t.Errorf("arm 0 = %#v", m.Arms[0].Pattern)
	}
	if rp, ok := m.Arms[1].Pattern.(*ast.RangePattern); !ok || rp.High.(*ast.RuneLit).Value != 'z' {
		t.Errorf("arm 1 = %#v", m.Arms[1].Pattern)
	}
}

func TestLowercaseRuneIsRefused(t *testing.T) {
	_, errs := whisker.Parse("fn f(a rune) Int { 1 }\n", "p.wsk")
	if len(errs) == 0 || !strings.Contains(errs[0].Error(), "Rune") {
		t.Fatalf("errs = %v, want one that says to write Rune", errs)
	}
}
