package goreader

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"math/big"
)

var binaryOps = map[token.Token]string{
	token.ADD: "+", token.SUB: "-", token.MUL: "*", token.QUO: "/", token.REM: "%",
	token.AND: "&", token.OR: "|", token.XOR: "^", token.AND_NOT: "&^",
	token.SHL: "<<", token.SHR: ">>",
	token.EQL: "==", token.NEQ: "!=", token.LSS: "<", token.LEQ: "<=", token.GTR: ">", token.GEQ: ">=",
	token.LAND: "&&", token.LOR: "||",
}

// expr reads an expression. What go/types folded to a constant is its value.
func (t *fn) expr(e ast.Expr) Expr {
	e = ast.Unparen(e)
	// go/types gives a rune literal the type of what it meets (an int in
	// n == 'a'), so the literal is looked for as it was written.
	if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.CHAR {
		t.reject(e.Pos(), "a rune is not read yet")
	}
	if tv, ok := t.p.info.Types[e]; ok && tv.Value != nil {
		return t.lit(e, tv)
	}
	switch e := e.(type) {
	case *ast.Ident:
		return t.ident(e)
	case *ast.UnaryExpr:
		switch e.Op {
		case token.SUB, token.XOR, token.NOT:
			x := t.expr(e.X)
			return &Unary{Op: e.Op.String(), X: x, T: t.typeOf(e), At: t.pos(e.OpPos)}
		case token.AND:
			t.reject(e.Pos(), "pointers are not read")
		case token.ARROW:
			t.reject(e.Pos(), "channels are not read")
		}
		t.reject(e.Pos(), "the operator %s is not read", e.Op)
	case *ast.BinaryExpr:
		op, ok := binaryOps[e.Op]
		if !ok {
			t.reject(e.OpPos, "the operator %s is not read", e.Op)
		}
		x, y := t.expr(e.X), t.operand(e.Op, e.Y)
		return &Binary{Op: op, X: x, Y: y, T: t.typeOf(e), At: t.pos(e.OpPos)}
	case *ast.CallExpr:
		return t.callExpr(e)
	case *ast.FuncLit:
		t.reject(e.Pos(), "a function value (a closure) is not read")
	case *ast.CompositeLit:
		t.reject(e.Pos(), "a composite literal is not read")
	case *ast.IndexExpr, *ast.IndexListExpr:
		t.reject(e.Pos(), "indexing is not read")
	case *ast.SliceExpr:
		t.reject(e.Pos(), "slices are not read")
	case *ast.StarExpr:
		t.reject(e.Pos(), "pointers are not read")
	case *ast.TypeAssertExpr:
		t.reject(e.Pos(), "a type assertion is not read")
	case *ast.SelectorExpr:
		t.selector(e)
	case *ast.BasicLit:
		// A literal that is not a constant is a string or a float, which its
		// type says.
		t.typeOf(e)
	}
	t.reject(e.Pos(), "this expression is not read")
	return nil
}

// operand reads the right operand of op. A shift count that is an untyped
// constant is a uint, as Go converts it: go/types leaves it untyped, and as an
// int a count such as 1 << 63 would not fit.
func (t *fn) operand(op token.Token, e ast.Expr) Expr {
	switch op {
	case token.SHL, token.SHR, token.SHL_ASSIGN, token.SHR_ASSIGN:
		e = ast.Unparen(e)
		if tv, ok := t.p.info.Types[e]; ok && tv.Value != nil {
			if b, isBasic := tv.Type.(*types.Basic); isBasic && b.Info()&types.IsUntyped != 0 {
				return t.lit(e, types.TypeAndValue{Type: types.Typ[types.Uint], Value: tv.Value})
			}
		}
	}
	return t.expr(e)
}

// lit reads a constant, whose value go/types has computed.
func (t *fn) lit(e ast.Expr, tv types.TypeAndValue) Expr {
	ty := t.convert(e.Pos(), tv.Type)
	at := t.pos(e.Pos())
	switch ty.Kind {
	case Bool:
		return &Lit{Bool: constant.BoolVal(tv.Value), T: ty, At: at}
	default:
		v := constant.ToInt(tv.Value)
		if v.Kind() != constant.Int {
			t.reject(e.Pos(), "this constant is not an integer, which is all that is read")
		}
		n := new(big.Int)
		if i, ok := constant.Int64Val(v); ok {
			n.SetInt64(i)
		} else if u, ok := constant.Uint64Val(v); ok {
			n.SetUint64(u)
		} else {
			t.reject(e.Pos(), "this constant does not fit in 64 bits")
		}
		return &Lit{Int: n, T: ty, At: at}
	}
}

func (t *fn) ident(e *ast.Ident) Expr {
	switch obj := t.p.info.Uses[e].(type) {
	case *types.Var:
		if !t.local(obj) {
			t.reject(e.Pos(), "a package variable is not read")
		}
		ty := t.convert(e.Pos(), obj.Type())
		return &Var{Name: t.name(obj), T: ty, At: t.pos(e.Pos())}
	case *types.Nil:
		t.reject(e.Pos(), "nil is not read")
	case *types.Func:
		t.reject(e.Pos(), "a function value is not read")
	}
	t.reject(e.Pos(), "this name is not read")
	return nil
}

// selector refuses a selection that is not a constant, which was folded: a
// package variable or function, or a field or method.
func (t *fn) selector(e *ast.SelectorExpr) {
	if id, ok := e.X.(*ast.Ident); ok {
		if _, isPkg := t.p.info.Uses[id].(*types.PkgName); isPkg {
			switch t.p.info.Uses[e.Sel].(type) {
			case *types.Var:
				t.reject(e.Pos(), "a package variable is not read")
			case *types.Func:
				t.reject(e.Pos(), "a function value is not read")
			}
			t.reject(e.Pos(), "this name is not read")
		}
	}
	t.reject(e.Pos(), "a field or a method is not read")
}

// callExpr reads a conversion or a call of a function of the module.
func (t *fn) callExpr(e *ast.CallExpr) Expr {
	at := t.pos(e.Pos())
	fun := ast.Unparen(e.Fun)
	if tv, ok := t.p.info.Types[fun]; ok && tv.IsType() {
		to := t.convert(e.Pos(), tv.Type)
		return &Convert{X: t.expr(e.Args[0]), T: to, At: at}
	}
	var obj types.Object
	switch f := fun.(type) {
	case *ast.Ident:
		obj = t.p.info.Uses[f]
	case *ast.SelectorExpr:
		if id, ok := f.X.(*ast.Ident); ok {
			if _, isPkg := t.p.info.Uses[id].(*types.PkgName); isPkg {
				obj = t.p.info.Uses[f.Sel]
				break
			}
		}
		if sel, ok := t.p.info.Selections[f]; ok && sel.Kind() == types.MethodVal {
			if _, isIface := sel.Recv().Underlying().(*types.Interface); isIface {
				t.reject(e.Pos(), "a call through an interface is not read")
			}
			t.reject(e.Pos(), "a method is not read")
		}
		t.reject(e.Pos(), "a function value is not read")
	default:
		t.reject(e.Pos(), "a function value is not read")
	}
	switch obj := obj.(type) {
	case *types.Builtin:
		if obj.Name() == "recover" {
			t.reject(e.Pos(), "recover is not read")
		}
		t.reject(e.Pos(), "the builtin %s is not read", obj.Name())
	case *types.Func:
		return t.call(e, obj)
	}
	t.reject(e.Pos(), "a function value is not read")
	return nil
}

// call reads a call of the function fo, which has to be in the module and read
// completely itself.
func (t *fn) call(e *ast.CallExpr, fo *types.Func) Expr {
	at := t.pos(e.Pos())
	sig := fo.Type().(*types.Signature)
	if sig.Recv() != nil {
		t.reject(e.Pos(), "a method is not read")
	}
	if fo.Pkg() == nil || !t.r.InModule(fo.Pkg().Path()) {
		where := fo.Name()
		if fo.Pkg() != nil {
			where = fo.Pkg().Name() + "." + fo.Name()
		}
		t.reject(e.Pos(), "a call of %s, which is outside the module, is not read", where)
	}
	if len(e.Args) == 1 && sig.Params().Len() > 1 {
		t.reject(e.Pos(), "passing the results of a call as arguments is not read")
	}
	args := make([]Expr, len(e.Args))
	for i, a := range e.Args {
		args[i] = t.expr(a)
	}
	key := fo.Pkg().Path() + "\x00" + fo.Name()
	if t.r.active[key] {
		t.reject(e.Pos(), "recursion is not read")
	}
	res := t.r.read(fo.Pkg().Path(), fo.Name())
	if res.rej != nil {
		rej := *res.rej
		rej.Via = append([]string{t.f.Qualified}, rej.Via...)
		panic(stop{&rej})
	}
	callee := res.f
	if !t.callees[callee] {
		t.callees[callee] = true
		t.f.Calls = append(t.f.Calls, callee)
	}
	results := make([]Type, len(callee.Results))
	for i, r := range callee.Results {
		results[i] = r.Type
	}
	return &Call{Func: callee, Args: args, Results: results, At: at}
}
