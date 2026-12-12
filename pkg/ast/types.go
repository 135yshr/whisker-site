package ast

import "github.com/135yshr/whisker/pkg/token"

// TypeExpr represents a type annotation in the AST.
type TypeExpr interface {
	Node
	typeExprTag()
}

// BasicType represents a predeclared type name (Int, Float, String, Bool, List,
// Dict, ...), held under the AST's internal name for it (see basicTypes in
// pkg/whisker).
type BasicType struct {
	Token token.Token
	Name  string // "int", "uint", "rune", "float", "string", "bool", "unit", "List", "Dict"
	// Args are the type arguments written in brackets after the name: only
	// List and Dict take them, `List[Int]`. Empty for a bare name.
	Args []TypeExpr
}

func (n *BasicType) Pos() token.Position { return n.Token.Pos }
func (n *BasicType) nodeTag()            {}
func (n *BasicType) typeExprTag()        {}

// NamedType represents a user-defined type name (e.g. UserId, Nickname).
type NamedType struct {
	Token token.Token
	Name  string
	// Pkg is what stands before the dot of a type a Go package declares,
	// `url` in `url.URL`: the name the package is imported under, or several
	// names joined by dots when more than one is written (an error the checker
	// reports). Empty for a type of the program's own. Token is the first word
	// written.
	Pkg string
	// Args are the type arguments of a generic type, `Option[int]`, or empty
	// for a bare name (which is also how a type parameter is named).
	Args []TypeExpr
}

func (n *NamedType) Pos() token.Position { return n.Token.Pos }
func (n *NamedType) nodeTag()            {}
func (n *NamedType) typeExprTag()        {}

// FuncTypeExpr represents a function type, written the way a lambda's head is:
// fn(int, string) bool. The return type may be left out, as it may on a
// lambda, and is then unknown.
type FuncTypeExpr struct {
	// Token is the fn keyword token.
	Token token.Token
	// Params is the list of parameter types.
	Params []TypeExpr
	// Return is the return type, or nil when it is left out.
	Return TypeExpr
	// Effect is true for a function type written with the effect marker
	// (effect fn(int) Int).
	Effect bool
}

func (n *FuncTypeExpr) Pos() token.Position { return n.Token.Pos }
func (n *FuncTypeExpr) nodeTag()            {}
func (n *FuncTypeExpr) typeExprTag()        {}

// TupleTypeExpr represents a tuple type: two or more types in parentheses,
// (Int, String). There is no tuple type
// of one or of none; unit is the type of none.
type TupleTypeExpr struct {
	// Token is the opening parenthesis token.
	Token token.Token
	// Elems are the element types, at least two.
	Elems []TypeExpr
}

func (n *TupleTypeExpr) Pos() token.Position { return n.Token.Pos }
func (n *TupleTypeExpr) nodeTag()            {}
func (n *TupleTypeExpr) typeExprTag()        {}

// Param represents a function parameter with optional type annotation.
type Param struct {
	Name    string
	TypeAnn TypeExpr // nil = no type annotation
	// Pos is the position of the parameter name.
	Pos token.Position
}

// TypeParam is one type parameter of a generic declaration: the `T` in
// `fn id[T](x T) T`, or `T ordered` with a constraint.
type TypeParam struct {
	Name string
	// Constraint is "comparable", "ordered", or "" for none. Both words are
	// contextual: they mean something only in this position.
	Constraint string
	// Pos is the position of the parameter's name.
	Pos token.Position
}
