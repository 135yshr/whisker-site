// Package checker is the gradual type checker: it resolves what each name
// reaches and the types codegen and the interpreter build on.
package checker

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/135yshr/whisker/pkg/ast"
	"github.com/135yshr/whisker/pkg/builtins"
	"github.com/135yshr/whisker/pkg/dialect"
	"github.com/135yshr/whisker/pkg/prelude"
	"github.com/135yshr/whisker/pkg/token"
	"github.com/135yshr/whisker/pkg/types"
	"github.com/135yshr/whisker/pkg/whisker"
)

// TypeInfo stores resolved type information for AST nodes.
type TypeInfo struct {
	ExprTypes   map[ast.Expr]types.Type
	VarTypes    map[string]types.Type
	FuncTypes   map[string]types.FuncType
	StructTypes map[string]types.StructType
	AliasTypes  map[string]types.AliasType
	NewTypes    map[string]types.NewType
	ImportNames map[string]string // effective name → package path
	// FuncRefs holds the identifier occurrences that name a top-level function
	// rather than something written inside a body that took the name over.
	//
	// Which declaration a name reaches is settled here, in the scope it was
	// written in, and cannot be worked out again from its type: a local holding
	// a function has the same type as the function it shadows.
	FuncRefs map[*ast.Ident]bool
	// BuiltinRefs holds the identifier occurrences that name a builtin rather
	// than something a binding took the name over with. Told apart the same way
	// FuncRefs is, and for the same reason: a local holding a function of one
	// argument has the type `upper` has.
	BuiltinRefs map[*ast.Ident]bool
	// TakenByBinding holds the identifier occurrences, in call position, whose
	// name a binding has taken over from a builtin or from a struct or newtype
	// constructor.
	//
	// A backend cannot work this out from the name: `upper` is the builtin's
	// name whether or not something is bound under it, and both backends used
	// to answer a call from their own tables before looking at what the program
	// bound, which is what #154 was. Recorded here, the scope the call was
	// written in settles it once for both of them.
	TakenByBinding map[*ast.Ident]bool
	// GoFieldIndexes holds the indexes `v["host"]` that the checker refused
	// because v is a Go struct, with the name of the field spelled the way the
	// program's dialect writes a member (host, rawQuery): the formatter
	// rewrites the index as `v.<name>`.
	GoFieldIndexes map[*ast.IndexExpr]string
	// TailCalls holds the returns of a top-level function f whose value is a
	// call of f itself with every argument: a call the body ends in, which the
	// parser made the returned value. Such a call is the last thing f does,
	// so both backends run it by starting f over with the new arguments
	// instead of growing the stack: a recursion written this way runs in
	// constant space however deep it goes.
	TailCalls map[*ast.ReturnStmt]bool
	// SumTypes holds the sum types by name. Each variant of one is also in
	// StructTypes, under its own name, as the struct it constructs.
	SumTypes map[string]types.SumType
	// VariantSum names the sum type each variant belongs to.
	VariantSum map[string]string
	// VariantRefs holds the identifier occurrences, in value position, that
	// reach a variant's constructor: None as a value, or Some handed on as a
	// function. A backend builds the value there instead of reading a variable.
	VariantRefs map[*ast.Ident]bool
	// GoConsts holds the members read off a Go package that are constants
	// there, not variables. Both can have the same type (a big constant and a
	// *uint64 variable are UInts), and a backend reads them differently: an
	// untyped constant has to be converted to its Whisker type, a variable already
	// has it.
	GoConsts map[*ast.MemberExpr]bool
	// GoConversions holds the calls that write a Go named type as a function,
	// time.Duration(5): a conversion, not a call of a Go function. A backend
	// converts there (#325).
	GoConversions map[*ast.CallExpr]bool
	// BindingTypes holds the type written on a binding that has one,
	// `o Option[Int] := None`. The value may be typed less precisely than the
	// binding (None alone does not say what it holds), and a backend that needs
	// the type the program meant reads it here.
	BindingTypes map[*ast.VarStmt]types.Type
	// GoReadFuncs holds the members that name a Go function of the user's
	// module that was read completely (types.GoPurity said it is pure), with
	// what the member is. verify expands a call of one into what it does.
	GoReadFuncs map[*ast.MemberExpr]types.GoMember
	// GoPackages are the Go packages the program was checked with, or nil.
	// verify asks them for the functions of GoReadFuncs as they were read.
	GoPackages types.GoPackages
}

// NewTypeInfo creates an empty TypeInfo.
func NewTypeInfo() *TypeInfo {
	return &TypeInfo{
		ExprTypes:      make(map[ast.Expr]types.Type),
		VarTypes:       make(map[string]types.Type),
		FuncTypes:      make(map[string]types.FuncType),
		StructTypes:    make(map[string]types.StructType),
		SumTypes:       make(map[string]types.SumType),
		VariantSum:     make(map[string]string),
		VariantRefs:    make(map[*ast.Ident]bool),
		GoConsts:       make(map[*ast.MemberExpr]bool),
		GoConversions:  make(map[*ast.CallExpr]bool),
		AliasTypes:     make(map[string]types.AliasType),
		NewTypes:       make(map[string]types.NewType),
		ImportNames:    make(map[string]string),
		FuncRefs:       make(map[*ast.Ident]bool),
		BuiltinRefs:    make(map[*ast.Ident]bool),
		TakenByBinding: make(map[*ast.Ident]bool),
		TailCalls:      make(map[*ast.ReturnStmt]bool),
		BindingTypes:   make(map[*ast.VarStmt]types.Type),
		GoReadFuncs:    make(map[*ast.MemberExpr]types.GoMember),
	}
}

// TypeError represents a type checking error.
type TypeError struct {
	Pos     token.Position
	Message string
}

func (e *TypeError) Error() string {
	return fmt.Sprintf("%s: error: %s", e.Pos, e.Message)
}

// Checker performs type checking on a Whisker AST.
type Checker struct {
	// testFile is set for a test file (WithTestFile).
	testFile bool
	// strict is set by WithStrict: what cannot be shown to have no side
	// effects counts as having them (see effects.go).
	strict            bool
	info              *TypeInfo
	errors            []*TypeError
	scopes            []map[string]types.Type
	currentReturnType types.Type // return type of the function currently being checked
	// contractResult says what a bare `result` that nothing defines means in
	// the contract clause being read: "" outside a clause, "requires" in a
	// precondition, "void" in a postcondition of a function that returns no
	// value. It only chooses which message an undefined `result` gets.
	contractResult string
	// inContractClause is set while any contract clause is read.
	inContractClause bool
	// contractFn is the function the clause being read belongs to: a `?` in the
	// clause itself has nowhere to go, while one in a lambda or a function the
	// clause declares returns from that function.
	contractFn *fnContext
	// topLevelNames are the bindings written at the top level of the program.
	// They are nameable from a function written above them, because the binding
	// still runs before the call does.
	topLevelNames map[string]bool
	// goImports are the names of the packages written as `import go`, which are
	// not Whisker's own whatever their path says.
	goImports map[string]bool
	// lazy is above zero while a part is checked that may not run (the right of
	// and/or, an arm of a match); `?` is refused in it.
	lazy int
	// pipedInto holds the calls that a pipe hands its left-hand value to, and
	// that value. It is an argument the call does not write down, so counting
	// or checking a call's arguments has to know about it: `xs |=| map(f)`
	// reaches map with two, and `"x" |=| f(2)` hands f "x" before 2.
	pipedInto map[*ast.CallExpr]ast.Expr
	// goPackages answers for the Go packages the program imports with `import go`;
	// nil when the checker was given none, in which case whatever comes from Go
	// is dynamic.
	goPackages types.GoPackages
	// goMemberErrors is set by WithGoMemberErrors.
	goMemberErrors bool
	// goMembers remembers what goPackages answered, by path and name written.
	goMembers map[string]goMemberResult
	// typeCalls are the members a Whisker program wrote with a capital as the
	// function of a call, which is a Go type converted to when it is one.
	typeCalls []*ast.MemberExpr
	// fn is the function or lambda whose body is being checked, or nil at the
	// top level. It decides where `?` and a failing statement are allowed.
	fn *fnContext
	// lambdaEffects holds, for each lambda inferred to have effects, the
	// first thing in its body that gave it them, for the message about where
	// it flows.
	lambdaEffects map[*ast.LambdaExpr]string
	// exprTypes are the types of the expressions with their type variables,
	// as the checker reasons with them; info.ExprTypes has them erased.
	exprTypes map[ast.Expr]types.Type
	// wrapped are the ifs and matches the desugaring made values of a Result
	// (see ast.TryOrigin.Wraps): their branches are told apart by what they
	// hold, not by the Result around it.
	wrapped map[ast.Node]bool
	// nextVar numbers the type variables created, and declVars keeps the ones
	// of each generic declaration (by its node) so that they are made once.
	nextVar  int
	declVars map[any][]types.TypeVar
	// typeScopes are the type parameters nameable where a type is written.
	typeScopes []map[string]types.TypeVar
	// lambdaHint is what a generic callee expects of a lambda argument.
	lambdaHint map[*ast.LambdaExpr]types.FuncType
	// genInst holds the generic calls as they were worked out.
	genInst map[*ast.CallExpr]*genericCall
	// preludeNames are the names of the types and variants declared before the
	// program (the built-in sums and the failure types of the modules it
	// imports), each with the type it belongs to.
	preludeNames map[string]string
}

// enterBody forgets the handler and lazy parts around a function or lambda
// body, returning a function that restores them.
func (c *Checker) enterBody() func() {
	prevLazy := c.lazy
	c.lazy = 0
	return func() { c.lazy = prevLazy }
}

// lazily checks a part of an expression that may not run, so that a `?` in it can be refused: the failure it passes on is worked
// out ahead of the statement, which only a part that always runs once can be.
func (c *Checker) lazily(check func() types.Type) types.Type {
	c.lazy++
	defer func() { c.lazy-- }()
	return check()
}

// New creates a checker for a Whisker program. The names in pkg/builtins are
// the ones a program writes, so codegen and the interpreter see them as they
// were written.
func New(opts ...Option) *Checker {
	c := newChecker()
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Option configures a Checker.
type Option func(*Checker)

// WithGoPackages gives the checker a way to ask about the Go packages the
// program imports. Without it, nothing that comes from Go is known.
func WithGoPackages(p types.GoPackages) Option {
	return func(c *Checker) { c.goPackages, c.info.GoPackages = p, p }
}

// WithTestFile tells the checker the program is a test file: its functions
// whose names begin with a test prefix are test functions, and are held to the
// rules of one (see checkTestFunc).
func WithTestFile() Option {
	return func(c *Checker) { c.testFile = true }
}

// WithStrict closes the purity escape hatch of the gradual system: calling a
// value whose type is not known counts as an effect, and so does calling a
// method of a Go value, because neither can be shown to have none. A function
// that does either has to be declared as having effects. See effects.go.
func WithStrict() Option {
	return func(c *Checker) { c.strict = true }
}

// WithGoMemberErrors makes a member of a Go package that was read and does not
// have it an error. Left off, such a member is left undetermined, since the
// generator that builds the program says it: a caller that does not build
// (check, verify) asks for it here.
func WithGoMemberErrors() Option {
	return func(c *Checker) { c.goMemberErrors = true }
}

// GoPackages answers the Go packages the checker was given, or nil.
func (c *Checker) GoPackages() types.GoPackages { return c.goPackages }

// builtinSumRE finds the internal name of a built-in sum type or constructor
// (__Some) in a message, to be said in its shared word (Some).
var builtinSumRE = regexp.MustCompile(`__(Option|Result|Some|None|Ok|Err)\b`)

// typeName names a type the way Whisker writes it: fn(Int) Int for what the
// types package holds as fn(int) int. A declared type keeps its own name.
func (c *Checker) typeName(t types.Type) string {
	return types.Spell(t)
}

func newChecker() *Checker {
	c := &Checker{
		info:          NewTypeInfo(),
		topLevelNames: make(map[string]bool),
		pipedInto:     make(map[*ast.CallExpr]ast.Expr),
		lambdaEffects: make(map[*ast.LambdaExpr]string),
		exprTypes:     make(map[ast.Expr]types.Type),
		wrapped:       make(map[ast.Node]bool),
		declVars:      make(map[any][]types.TypeVar),
		lambdaHint:    make(map[*ast.LambdaExpr]types.FuncType),
		genInst:       make(map[*ast.CallExpr]*genericCall),
		preludeNames:  make(map[string]string),
	}
	c.pushScope()
	return c
}

func (c *Checker) pushScope() {
	c.scopes = append(c.scopes, make(map[string]types.Type))
}

func (c *Checker) popScope() {
	c.scopes = c.scopes[:len(c.scopes)-1]
}

func (c *Checker) define(name string, t types.Type) {
	c.scopes[len(c.scopes)-1][name] = t
}

// declaredInOuterScope reports whether name is bound in any scope enclosing the
// current one.
func (c *Checker) declaredInOuterScope(name string) bool {
	for i := len(c.scopes) - 2; i >= 0; i-- {
		if _, ok := c.scopes[i][name]; ok {
			return true
		}
	}
	return false
}

// reachesTopLevelFunc reports whether a name still reaches the top-level
// function of that name here.
//
// Top-level declarations live in the outermost scope, so a name bound anywhere
// deeper has been taken over by something written inside a body — a binding, a
// parameter, a nested fn — and no longer means the function.
func (c *Checker) reachesTopLevelFunc(name string, ft types.FuncType) bool {
	for i := len(c.scopes) - 1; i >= 1; i-- {
		if _, shadowed := c.scopes[i][name]; shadowed {
			return false
		}
	}
	t, declared := c.scopes[0][name]
	if !declared {
		return false
	}
	found, isFunc := t.(types.FuncType)
	return isFunc && found.Equals(ft)
}

// reachesBuiltin reports whether a name still reaches the builtin of that name
// here.
//
// A builtin is declared in no scope at all — `known` answers for it separately
// — so anything bound under that name, at any depth, has taken it over. A
// top-level binding counts even before the statement that scopes it has been
// reached: it is hoisted to package scope, so a function written above it can
// still read it once it runs — topLevelNames is the pre-pass that already
// knows this, for the same reason reachesTopLevelFunc does not need it.
//
// This answers for a name wherever it is written. A call used to reach the
// builtin whatever was bound — both backends read their own tables first — so
// `upper := fn(s) { ... }` left the lambda unreachable while the spec said
// the binding won. One rule now covers the read and the call (#154).
func (c *Checker) reachesBuiltin(name string) bool {
	return builtins.Known(name) && !c.bound(name) && !c.topLevelNames[name]
}

// reachesConstructor reports whether a name still reaches the struct or newtype
// constructor of that name here.
//
// A constructor is declared in no scope either — it is registered by its struct
// or newtype statement — so the same rule a builtin gets applies: anything bound
// under the name, at any depth or at the top level, has taken it over.
func (c *Checker) reachesConstructor(name string) bool {
	if _, ok := c.info.StructTypes[name]; !ok {
		if _, ok := c.info.NewTypes[name]; !ok {
			return false
		}
	}
	return !c.bound(name) && !c.topLevelNames[name]
}

// noteCallResolution records a call whose bare name a binding has taken over
// from a builtin or a constructor, so that neither backend answers it from its
// own table.
func (c *Checker) noteCallResolution(ident *ast.Ident) {
	shadowable := builtins.Known(ident.Name)
	if !shadowable {
		_, isStruct := c.info.StructTypes[ident.Name]
		_, isNewType := c.info.NewTypes[ident.Name]
		shadowable = isStruct || isNewType
	}
	if shadowable && !c.reachesBuiltin(ident.Name) && !c.reachesConstructor(ident.Name) {
		c.info.TakenByBinding[ident] = true
	}
}

// checkBuiltinArity reports a builtin called with the wrong number of
// arguments.
//
// The wording is the one `rt.BuiltinFunc` uses for a builtin held as a
// value, so a program is told the same thing wherever the count is noticed.
// Said here it also carries a position in the .wsk file, where the CLI used
// to let the Go compiler answer — `not enough arguments in call to rt.Lower`
// naming a line of generated code — and the playground answered with a value
// a program could read. That was the same program being a build failure on one
// backend and a recoverable value on the other (#155).
func (c *Checker) checkBuiltinArity(ident *ast.Ident, got int) {
	if !c.reachesBuiltin(ident.Name) {
		return
	}
	if want, wrong := builtins.Wrong(ident.Name, got); wrong {
		c.addError(ident.Token.Pos, "%s requires %d argument(s), got %d", ident.Name, want, got)
	}
}

// pipedArgs counts the arguments a call is handed that are not written in it:
// one, when a pipe hands it the value on the pipe's left.
func (c *Checker) pipedArgs(e *ast.CallExpr) int {
	if _, piped := c.pipedInto[e]; piped {
		return 1
	}
	return 0
}

// callArgs answers the arguments a call is handed, in order: the value a pipe
// hands it first, when there is one, then those written in it. Both backends
// call with exactly these, so a call is checked against them.
func (c *Checker) callArgs(e *ast.CallExpr) []ast.Expr {
	left, piped := c.pipedInto[e]
	if !piped {
		return e.Args
	}
	args := make([]ast.Expr, 0, len(e.Args)+1)
	args = append(args, left)
	return append(args, e.Args...)
}

func (c *Checker) lookup(name string) types.Type {
	for _, scope := range slices.Backward(c.scopes) {
		if t, ok := scope[name]; ok {
			return t
		}
	}
	return types.AnyType{}
}

// bound reports whether name is bound in any enclosing scope.
func (c *Checker) bound(name string) bool {
	for _, scope := range slices.Backward(c.scopes) {
		if _, ok := scope[name]; ok {
			return true
		}
	}
	return false
}

// spelledHint points a name that is gone at what to write instead: a removed
// builtin such as string(v), or a snake_case one such as to_string, which is
// toString now. Empty for any other name.
func (c *Checker) spelledHint(name string) string {
	if hint := c.removedHint(name); hint != "" {
		return hint
	}
	if instead, gone := dialect.Whisker.Retired[name]; gone && instead != "" {
		return fmt.Sprintf("; %s is not part of %s: %s", name, title(dialect.Whisker.Name), instead)
	}
	if now, ok := renamedBuiltins[name]; ok {
		// A snake_case name a builtin used to be written with: the name to
		// write now.
		return "; use " + now
	}
	return ""
}

// removedHint answers, for a name that stood for a builtin until #253 and is
// now nothing, what to write instead, in Whisker's own words: fail, try and
// is_error. Each is the name of
// nothing now, so a program that defines its own is unaffected; the hint is
// only for the one that did not. Empty for any other name, and for a word
// that never was a builtin (try, for one).
func (c *Checker) removedHint(name string) string {
	if hint := removedNumericHint(name); hint != "" {
		return hint
	}
	switch name {
	case "int":
		return "; int(v) is gone: write parseInt(s) to read text (a Result[Int, Error]), or truncate(x) to turn a Float into an Int"
	case "float":
		return "; float(v) is gone: write parseFloat(s) to read text (a Result[Float, Error]), or toFloat(n) to turn an Int into a Float"
	case "string":
		return "; string(v) is gone: write toString(v)"
	case "reduce":
		return "; reduce is now fold: write fold(list, init, fn)"
	case "err":
		return fmt.Sprintf("; err is gone: write Err(\"...\") with Result[T, %s], or declare your own error type", c.typeName(types.StringType{}))
	case "fail":
		return "; fail is gone: write `return Err(...)` with Result[T, E] to fail the function"
	case "recover":
		return "; recover is gone: use unwrapOr(x, fallback), or match on Ok/Err"
	case "try", "is_error":
		return fmt.Sprintf("; %s is gone: a call that may fail gives a Result, so take it apart with ? or %s on Ok and Err", name, "match")
	}
	return ""
}

// renamedBuiltins maps the snake_case name a builtin was once written with to
// the camelCase one. A program that defines a name of its own is unaffected:
// the hint is for the name that is nothing now.
var renamedBuiltins = map[string]string{
	"flat_map":    "flatMap",
	"unwrap_or":   "unwrapOr",
	"parse_int":   "parseInt",
	"parse_float": "parseFloat",
	"to_string":   "toString",
	"to_float":    "toFloat",
}

// removedTypeHint is removedNumericHint for a type name, in Whisker.
func (c *Checker) removedTypeHint(name string) string {
	return removedNumericHint(name)
}

// removedNumericHint answers, for a numeric type name Whisker no longer has,
// the one it has instead: every integer is an Int, except the 64-bit unsigned
// ones, which are a UInt, and every float is a Float.
// Empty for any other name.
func removedNumericHint(name string) string {
	switch name {
	case "uint", "uint64", "uintptr":
		return fmt.Sprintf("; %s is gone: a 64-bit unsigned integer is a UInt (an overflow is a defect), so write UInt", name)
	case "int8", "int16", "int32", "int64", "uint8", "uint16", "uint32", "byte":
		return fmt.Sprintf("; %s is gone: every integer is an Int (64 bits, and an overflow is a defect), so write Int", name)
	case "rune":
		return "; rune is gone: a code point is a Rune, so write Rune, and intToRune(n) to turn an Int into one"
	case "float32", "float64":
		return fmt.Sprintf("; %s is gone: every floating-point number is a Float (64 bits), so write Float", name)
	}
	return ""
}

// known reports whether name refers to something the program can name: a
// binding, a function, a type constructor, an imported package, or a builtin.
//
// Names that are none of these used to reach the Go compiler untouched, so a
// misspelled builtin surfaced as `undefined: keys` — generated Go leaking
// through the abstraction, with no Whisker source position. The playground
// interpreter has always answered "undefined variable", which is what this
// reports.
func (c *Checker) known(name string) bool {
	if c.bound(name) {
		return true
	}
	if _, ok := c.info.FuncTypes[name]; ok {
		return true
	}
	if _, ok := c.info.StructTypes[name]; ok {
		return true
	}
	if _, ok := c.info.NewTypes[name]; ok {
		return true
	}
	if _, ok := c.info.AliasTypes[name]; ok {
		return true
	}
	if _, ok := c.info.ImportNames[name]; ok {
		return true
	}
	if c.topLevelNames[name] {
		return true
	}
	return builtins.Known(name)
}

// BuiltinNames reports, in order, every function a program may call without an
// import.
//
// The names themselves live in `pkg/builtins` now, alongside the arity the
// checker reports a call against. This stays because it is the question a
// backend's test asks — what does the checker accept? — and because the
// checker only decides that a name is allowed: something else has to give it a
// meaning, `pkg/codegen` for a compiled program and `pkg/interpreter` for one
// the playground runs. A name accepted here and implemented by neither
// type-checks and then dies at run time, which is what happened to assert,
// assertEq, assertNot and seed.
func BuiltinNames() []string {
	return builtins.Names()
}

func (c *Checker) addError(pos token.Position, format string, args ...any) {
	// A type is named the way a program writes it.
	for i, a := range args {
		if t, ok := a.(types.Type); ok {
			args[i] = c.typeName(t)
		}
	}
	msg := builtinSumRE.ReplaceAllStringFunc(fmt.Sprintf(format, args...), func(m string) string {
		return strings.TrimPrefix(m, prelude.Prefix)
	})
	// A signature is resolved once to record it and again to check its body, so
	// the same mistake in it would be reported twice.
	for _, e := range c.errors {
		if e.Pos == pos && e.Message == msg {
			return
		}
	}
	c.errors = append(c.errors, &TypeError{
		Pos:     pos,
		Message: msg,
	})
}

// Check type-checks a program and returns type info and any errors.
func (c *Checker) check(prog *ast.Program) (*TypeInfo, []*TypeError) {
	c.checkWhiskerNames(prog)
	// Pre-pass: note every top-level binding's name. A function may be written
	// above a binding it reads and still be called after that binding runs —
	// the compiler hoists them to package scope, and the interpreter runs the
	// declarations before the later call — so the name has to be known here
	// before any function body is checked. Its type still comes from where it
	// is bound, so this records the name alone.
	for _, stmt := range prog.Stmts {
		if v, ok := stmt.(*ast.VarStmt); ok && v.Name != "_" {
			c.topLevelNames[v.Name] = true
		}
		if d, ok := stmt.(*ast.DestructStmt); ok {
			for _, b := range ast.PatternBindings(d.Pattern) {
				c.topLevelNames[b.Name] = true
			}
		}
	}

	// Pre-pass: register import names and check for import-import collisions
	for _, stmt := range prog.Stmts {
		if fs, ok := stmt.(*ast.FetchStmt); ok {
			effectiveName := fs.Name()
			if effectiveName == "" {
				// A Go import path can end in something that is not a name a
				// program can write. Rather than invent one, ask for the tag
				// that names it.
				c.addError(fs.Token.Pos,
					"Cannot tell what to call package %q, so give it a name (e.g., import name %q)", fs.Path, fs.Path)
				continue
			}
			if prevPath, exists := c.info.ImportNames[effectiveName]; exists {
				c.addError(fs.Token.Pos,
					"import name '%s' already used for package %q", effectiveName, prevPath)
			} else {
				c.info.ImportNames[effectiveName] = fs.Path
				if fs.Go {
					if c.goImports == nil {
						c.goImports = make(map[string]bool)
					}
					c.goImports[effectiveName] = true
				}
			}
		}
	}

	c.checkTypeCalls()

	// First pass: register type/function names as placeholders
	declaredTypes := map[string]bool{}
	for _, stmt := range prog.Stmts {
		var typeName string
		var typePos token.Position
		if ks, ok := stmt.(*ast.StructStmt); ok && ks.Prelude {
			c.preludeNames[ks.Name] = ks.Name
			for _, v := range ks.Variants {
				c.preludeNames[v.Name] = ks.Name
			}
		}
		switch s := stmt.(type) {
		case *ast.AliasStmt:
			typeName, typePos = s.Name, s.Token.Pos
		case *ast.NewTypeStmt:
			typeName, typePos = s.Name, s.Token.Pos
		case *ast.StructStmt:
			typeName, typePos = s.Name, s.Token.Pos
		}
		if typeName != "" {
			if ks, ok := stmt.(*ast.StructStmt); !ok || !ks.Prelude {
				c.checkReservedName(typePos, typeName)
			}
			if declaredTypes[typeName] {
				c.addError(typePos, "Type %s is already declared", typeName)
			}
			declaredTypes[typeName] = true
		}
		// A variant's name is a constructor's name, and so shares the
		// namespace types and their constructors live in.
		if ks, ok := stmt.(*ast.StructStmt); ok {
			for _, v := range ks.Variants {
				if !ks.Prelude {
					c.checkReservedName(v.Token.Pos, v.Name)
				}
				if declaredTypes[v.Name] {
					c.addError(v.Token.Pos, "Type %s is already declared", v.Name)
				}
				declaredTypes[v.Name] = true
			}
		}
		if bs, ok := stmt.(*ast.AliasStmt); ok {
			c.info.AliasTypes[bs.Name] = types.AliasType{Name: bs.Name, Underlying: types.AnyType{}, Params: c.typeVarsOf(bs, bs.TypeParams)}
		}
		if cs, ok := stmt.(*ast.NewTypeStmt); ok {
			c.info.NewTypes[cs.Name] = types.NewType{Name: cs.Name, Underlying: types.AnyType{}}
		}
		if ks, ok := stmt.(*ast.StructStmt); ok {
			tvars := c.typeVarsOf(ks, ks.TypeParams)
			if ks.IsSum() {
				c.info.SumTypes[ks.Name] = types.SumType{Name: ks.Name, Params: tvars}
				for _, v := range ks.Variants {
					c.info.StructTypes[v.Name] = types.StructType{Name: v.Name, Params: tvars}
					c.info.VariantSum[v.Name] = ks.Name
				}
			} else {
				c.info.StructTypes[ks.Name] = types.StructType{Name: ks.Name, Params: tvars}
			}
		}
	}

	// Check for collisions between import names and top-level definitions
	for _, stmt := range prog.Stmts {
		var pos token.Position
		var defNames []string
		switch s := stmt.(type) {
		case *ast.VarStmt:
			defNames = []string{s.Name}
			pos = s.Token.Pos
		case *ast.DestructStmt:
			// A destructuring binding introduces every name in its pattern.
			for _, b := range ast.PatternBindings(s.Pattern) {
				defNames = append(defNames, b.Name)
			}
			pos = s.Token.Pos
		case *ast.FuncStmt:
			defNames = []string{s.Name}
			pos = s.Token.Pos
		case *ast.StructStmt:
			defNames = []string{s.Name}
			pos = s.Token.Pos
		case *ast.AliasStmt:
			defNames = []string{s.Name}
			pos = s.Token.Pos
		case *ast.NewTypeStmt:
			defNames = []string{s.Name}
			pos = s.Token.Pos
		}
		for _, defName := range defNames {
			if defName == "" {
				continue
			}
			if pkgPath, exists := c.info.ImportNames[defName]; exists {
				c.addError(pos,
					"'%s' shadows imported package %q; use an alias to rename the import (e.g., import %s %q)",
					defName, pkgPath, defName[:1], pkgPath)
			}
		}
	}

	// Second pass: resolve underlying types (forward references now work)
	for _, stmt := range prog.Stmts {
		if bs, ok := stmt.(*ast.AliasStmt); ok {
			at := c.info.AliasTypes[bs.Name]
			leave := c.withTypeVars(at.Params)
			at.Underlying = c.resolveTypeExpr(bs.Original)
			leave()
			c.info.AliasTypes[bs.Name] = at
		}
		if cs, ok := stmt.(*ast.NewTypeStmt); ok {
			ct := c.info.NewTypes[cs.Name]
			ct.Underlying = c.resolveTypeExpr(cs.Wrapped)
			c.info.NewTypes[cs.Name] = ct
		}
		if ks, ok := stmt.(*ast.StructStmt); ok && ks.IsSum() {
			st := c.info.SumTypes[ks.Name]
			leave := c.withTypeVars(st.Params)
			st.Variants = make([]types.VariantType, len(ks.Variants))
			for i, v := range ks.Variants {
				fields := make([]types.StructFieldType, len(v.Fields))
				for j, f := range v.Fields {
					fields[j] = types.StructFieldType{Name: f.Name, Type: c.resolveTypeExpr(f.TypeAnn)}
				}
				st.Variants[i] = types.VariantType{Name: v.Name, Fields: fields}
				c.info.StructTypes[v.Name] = types.StructType{Name: v.Name, Fields: fields, Params: st.Params}
			}
			leave()
			c.info.SumTypes[ks.Name] = st
		} else if ks, ok := stmt.(*ast.StructStmt); ok {
			kt := c.info.StructTypes[ks.Name]
			leave := c.withTypeVars(kt.Params)
			fields := make([]types.StructFieldType, len(ks.Fields))
			for i, f := range ks.Fields {
				fields[i] = types.StructFieldType{Name: f.Name, Type: c.resolveTypeExpr(f.TypeAnn)}
			}
			leave()
			kt.Fields = fields
			c.info.StructTypes[ks.Name] = kt
		}
	}

	// Fixup: refresh stale alias/newtype references from forward declarations.
	// When alias A = B was resolved before alias B = int, A's underlying holds
	// a stale copy of B. Replace it with the latest from the map.
	// Both AliasType and NewType snapshots can become stale, so we check
	// both wrapper kinds in each entry.
	maxIter := len(c.info.AliasTypes) + len(c.info.NewTypes)
	for range maxIter {
		changed := false
		for name, at := range c.info.AliasTypes {
			if refreshed, ok := c.refreshUnderlying(at.Underlying); ok {
				at.Underlying = refreshed
				c.info.AliasTypes[name] = at
				changed = true
			}
		}
		for name, ct := range c.info.NewTypes {
			if refreshed, ok := c.refreshUnderlying(ct.Underlying); ok {
				ct.Underlying = refreshed
				c.info.NewTypes[name] = ct
				changed = true
			}
		}
		if !changed {
			break
		}
	}

	// Function signatures are recorded only now: a parameter or return type
	// that names an alias would otherwise capture the placeholder it had in the
	// first pass, before its underlying type was resolved, and the alias would
	// stop being interchangeable with the type it stands for.
	declaredFuncs := map[string]bool{}
	for _, stmt := range prog.Stmts {
		fn, ok := stmt.(*ast.FuncStmt)
		if !ok {
			continue
		}
		if declaredFuncs[fn.Name] {
			c.addError(fn.Token.Pos, "Function %s is already declared", fn.Name)
		}
		declaredFuncs[fn.Name] = true
		ft := c.funcSignatureType(fn)
		c.info.FuncTypes[fn.Name] = ft
		c.define(fn.Name, ft)
	}

	// Third pass: check all statements
	for _, stmt := range prog.Stmts {
		c.checkStmt(stmt)
		c.checkTopLevelTest(stmt)
		if fn, ok := stmt.(*ast.FuncStmt); ok {
			c.markTailCalls(fn, fn.Body)
		}
	}

	if len(c.errors) > 0 {
		return c.info, c.errors
	}
	return c.info, nil
}

// refreshUnderlying checks if t is a stale AliasType or NewType snapshot
// and returns the latest version from the map. Returns (latest, true) if
// refreshed, or (nil, false) if no update is needed.
func (c *Checker) refreshUnderlying(t types.Type) (types.Type, bool) {
	switch inner := t.(type) {
	case types.AliasType:
		if latest, found := c.info.AliasTypes[inner.Name]; found {
			if !inner.Underlying.Equals(latest.Underlying) {
				return latest, true
			}
		}
	case types.NewType:
		if latest, found := c.info.NewTypes[inner.Name]; found {
			if !inner.Underlying.Equals(latest.Underlying) {
				return latest, true
			}
		}
	}
	return nil, false
}

func (c *Checker) funcSignatureType(fn *ast.FuncStmt) types.FuncType {
	vars := c.typeVarsOf(fn, fn.TypeParams)
	leave := c.withTypeVars(vars)
	ft := c.signatureOf(fn.Params, fn.ReturnType)
	leave()
	ft.TypeParams = vars
	ft.Effect = c.declEffect(fn)
	return ft
}

// signatureOf is the function type a parameter list and a declared result type
// make.
func (c *Checker) signatureOf(params []ast.Param, result ast.TypeExpr) types.FuncType {
	ps := make([]types.Type, len(params))
	for i, p := range params {
		ps[i] = c.resolveTypeExpr(p.TypeAnn)
	}
	return types.FuncType{Params: ps, Return: c.resolveDeclared(result)}
}

// resolveDeclared resolves a declared result type: one with no declared result
// gives unit, as print does.
func (c *Checker) resolveDeclared(te ast.TypeExpr) types.Type {
	if te == nil {
		return types.UnitType{}
	}
	return c.resolveTypeExpr(te)
}

// dynamicWord is the name of the type of a value whose type is not known until
// it runs: Dynamic. It is read only where a type is expected, so a name of that
// spelling still binds a value, and a type the program declares under it wins.
const dynamicWord = "Dynamic"

// decoderWord is the name of the type of a decoder, `Decoder[T]`. It is read as
// a type name in the same way Dynamic is.
const decoderWord = "Decoder"

// decoderArg resolves the one type argument of Decoder[T]: the type of what the
// decoder reads. Bare, it reads anything.
func (c *Checker) decoderArg(t *ast.NamedType) types.Type {
	switch len(t.Args) {
	case 0:
		return types.AnyType{}
	case 1:
		return c.resolveTypeExpr(t.Args[0])
	}
	c.addError(t.Token.Pos, "%s takes 1 type argument(s) but %d are given", t.Name, len(t.Args))
	return types.AnyType{}
}

func (c *Checker) noTypeArgs(t *ast.BasicType) {
	if len(t.Args) > 0 {
		c.addError(t.Token.Pos, "%s is not a generic type, so it takes no type arguments", t.Name)
	}
}

// elementArg resolves the one type argument of List[T] or Dict[T]: the
// type of what it holds. Bare, it holds anything.
func (c *Checker) elementArg(t *ast.BasicType) types.Type {
	switch len(t.Args) {
	case 0:
		return types.AnyType{}
	case 1:
		return c.resolveTypeExpr(t.Args[0])
	}
	c.addError(t.Token.Pos, "%s takes one type argument, the type of what it holds, but %d are given", t.Name, len(t.Args))
	return types.AnyType{}
}

func (c *Checker) resolveTypeExpr(te ast.TypeExpr) types.Type {
	if te == nil {
		return types.AnyType{}
	}
	switch t := te.(type) {
	case *ast.BasicType:
		switch t.Name {
		case "int":
			c.noTypeArgs(t)
			return types.IntType{}
		case "float":
			c.noTypeArgs(t)
			return types.FloatType{}
		case "uint":
			c.noTypeArgs(t)
			return types.UIntType{}
		case "rune":
			c.noTypeArgs(t)
			return types.RuneType{}
		case "string":
			c.noTypeArgs(t)
			return types.StringType{}
		case "bool":
			c.noTypeArgs(t)
			return types.BoolType{}
		case "unit":
			c.noTypeArgs(t)
			return types.UnitType{}
		case "List":
			return types.ListType{Elem: c.elementArg(t)}
		case "Dict":
			return types.MapType{Val: c.elementArg(t)}
		default:
			return types.AnyType{}
		}
	case *ast.NamedType:
		if t.Pkg != "" {
			return c.resolveGoType(t)
		}
		if tv, ok := c.lookupTypeVar(t.Name); ok {
			if len(t.Args) > 0 {
				c.addError(t.Token.Pos, "type parameter %s takes no type arguments", t.Name)
			}
			return tv
		}
		if at, ok := c.info.AliasTypes[t.Name]; ok {
			return c.applyAlias(t, at)
		}
		if ct, ok := c.info.NewTypes[t.Name]; ok {
			c.argsFor(t.Name, t.Token.Pos, 0, c.resolveTypeArgs(t.Args))
			return ct
		}
		if st, ok := c.info.SumTypes[t.Name]; ok {
			st.Args = c.argsFor(t.Name, t.Token.Pos, len(st.Params), c.resolveTypeArgs(t.Args))
			return st
		}
		if _, ok := c.info.VariantSum[t.Name]; ok {
			c.addError(t.Token.Pos, "%s is a variant of %s, not a type; write %s", t.Name, c.info.VariantSum[t.Name], c.info.VariantSum[t.Name])
			return types.AnyType{}
		}
		if kt, ok := c.info.StructTypes[t.Name]; ok {
			kt.Args = c.argsFor(t.Name, t.Token.Pos, len(kt.Params), c.resolveTypeArgs(t.Args))
			return kt
		}
		if t.Name == dynamicWord {
			// A type the program did not declare itself: the name of the type
			// of what is not known until it runs (see types.AnyType).
			if len(t.Args) > 0 {
				c.addError(t.Token.Pos, "%s is not a generic type, so it takes no type arguments", t.Name)
			}
			return types.AnyType{}
		}
		if t.Name == decoderWord {
			return types.DecoderType{Elem: c.decoderArg(t)}
		}
		if t.Name == "Test" && c.testValues() {
			// The type of what test and describe make, in a test file.
			if len(t.Args) > 0 {
				c.addError(t.Token.Pos, "Test is not a generic type, so it takes no type arguments")
			}
			return types.TestType{}
		}
		c.addError(t.Token.Pos, "Unknown type %s%s", t.Name, c.removedTypeHint(t.Name))
		return types.AnyType{}
	case *ast.FuncTypeExpr:
		params := make([]types.Type, len(t.Params))
		for i, p := range t.Params {
			params[i] = c.resolveTypeExpr(p)
		}
		return types.FuncType{Params: params, Return: c.resolveTypeExpr(t.Return), Effect: t.Effect}
	case *ast.TupleTypeExpr:
		elems := make([]types.Type, len(t.Elems))
		for i, e := range t.Elems {
			elems[i] = c.resolveTypeExpr(e)
		}
		if len(elems) < 2 {
			return types.AnyType{}
		}
		return types.TupleType{Elems: elems}
	default:
		return types.AnyType{}
	}
}

// resolveGoType reads a type written as pkg.Type: a type a Go package
// declares. The package must be one imported with `import go`. With no Go
// packages to ask, or one that could not be read, the type is not known and
// stays the any type; the build then reports what is wrong. A package that
// could not be read is an error at once when member errors are asked for.
func (c *Checker) resolveGoType(t *ast.NamedType) types.Type {
	written := t.Pkg + "." + t.Name
	if strings.Contains(t.Pkg, ".") {
		c.addError(t.Token.Pos, "%s is not a type: write package.Type, with the package's name before the dot", written)
		return types.AnyType{}
	}
	path, imported := c.info.ImportNames[t.Pkg]
	if !imported || !c.goImports[t.Pkg] {
		c.addError(t.Token.Pos, "%s is not a Go package imported with import go, so %s is not a type", t.Pkg, written)
		return types.AnyType{}
	}
	if len(t.Args) > 0 {
		c.addError(t.Token.Pos, "%s takes no type arguments", written)
	}
	if c.goPackages == nil {
		return types.AnyType{}
	}
	m, err := c.goPackages.Member(path, t.Name)
	if err != nil {
		var me *types.GoMemberError
		// A caller that asks for member errors is a gate, and does not pass a
		// type it could not look at (see goMemberMissing).
		if c.goMemberErrors && errors.Is(err, types.ErrGoUnavailable) {
			why := strings.TrimPrefix(strings.TrimPrefix(err.Error(), types.ErrGoUnavailable.Error()), ": ")
			msg := "Go package %q could not be read, so the type %s cannot be checked"
			if why != "" {
				msg += ": " + strings.ReplaceAll(why, "%", "%%")
			}
			c.addError(t.Token.Pos, msg, path, written)
			return types.AnyType{}
		}
		if errors.As(err, &me) {
			if len(me.Candidates) > 0 {
				c.addError(t.Token.Pos, "%s", me)
			} else {
				c.addError(t.Token.Pos, "package %s has no type %s", t.Pkg, t.Name)
			}
		}
		return types.AnyType{}
	}
	if m.Kind != types.GoTypeMember {
		c.addError(t.Token.Pos, "%s is not a type", written)
		return types.AnyType{}
	}
	if m.Type == nil {
		return types.AnyType{}
	}
	return m.Type
}

// completeType answers a struct or newtype type with its full definition.
//
// A type written in a signature is resolved in the first pass, when a struct is
// only a name: `fn make() Cat` records a Cat with no fields, because Cat's
// fields are filled in by the second pass, into the table rather than into the
// copies already handed out. Reading a member off such a value then said `Cat
// has no field or method name` about a Cat that plainly had one. It was there
// for `m := make()` followed by `m.name`, and #153 made it the first thing
// anyone would write: `make().name`. The table has the whole definition by the
// time any expression is inferred, so it is asked again here.
func (c *Checker) completeType(t types.Type) types.Type {
	switch tt := t.(type) {
	case types.StructType:
		if full, ok := c.info.StructTypes[tt.Name]; ok {
			full.Args = tt.Args
			return instantiateStruct(full)
		}
	case types.NewType:
		if full, ok := c.info.NewTypes[tt.Name]; ok {
			return full
		}
	case types.SumType:
		if full, ok := c.info.SumTypes[tt.Name]; ok {
			full.Args = tt.Args
			return instantiateSum(full)
		}
	}
	return t
}

func (c *Checker) checkStmt(stmt ast.Stmt) {
	switch s := stmt.(type) {
	case *ast.VarStmt:
		c.checkVarStmt(s)
	case *ast.DestructStmt:
		c.checkDestructStmt(s)
	case *ast.FuncStmt:
		c.checkFuncStmt(s)
	case *ast.ReturnStmt:
		c.checkReturnStmt(s)
	case *ast.IfStmt:
		c.checkIfStmt(s)
	case *ast.ExprStmt:
		c.rejectUnused(s.Expr, c.inferExpr(s.Expr))
	case *ast.FetchStmt:
		c.checkFetchStmt(s)
	case *ast.StructStmt:
		// already registered in first pass
	case *ast.AliasStmt:
		// already registered in first pass
	case *ast.NewTypeStmt:
		// already registered in first pass
	}
}

// checkFetchStmt refuses an import of a package by a bare name (file, http,
// ...): Whisker reaches Go's packages with import go, and says what to write
// instead.
func (c *Checker) checkFetchStmt(s *ast.FetchStmt) {
	if s.Go {
		return
	}
	if instead, ok := dialect.Whisker.GoInstead[s.Path]; ok {
		c.addError(s.Token.Pos, "%q is not a %s package; use %s", s.Path, title(dialect.Whisker.Name), instead)
		return
	}
	c.addError(s.Token.Pos, "%q is not a %s package; a Go package is imported by its path, as import go \"net/url\"", s.Path, title(dialect.Whisker.Name))
}

// title is name with its first letter capitalised: whisker is Whisker.
func title(name string) string {
	if name == "" {
		return name
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

func (c *Checker) checkVarStmt(s *ast.VarStmt) {
	valType := c.inferExpr(s.Value)
	declType := c.resolveTypeExpr(s.TypeAnn)
	if s.TypeAnn != nil && !types.IsAny(declType) {
		c.info.BindingTypes[s] = declType
	}

	// Reject same-scope redeclaration (shadowing in inner scopes is allowed)
	if s.Name != "_" {
		currentScope := c.scopes[len(c.scopes)-1]
		if _, exists := currentScope[s.Name]; exists {
			if s.Implicit {
				// `x = ...` after `x := ...` in the same block: there is no
				// assignment, and a second `x :=` here is refused as well, so
				// the way out is a new name.
				c.addError(s.Token.Pos,
					"Variable %s is already bound and cannot be reassigned — bindings are immutable, so bind the new value to a new name with := ...",
					s.Name)
			} else {
				c.addError(s.Token.Pos, "Variable %s already declared in this scope", s.Name)
			}
		} else if s.Implicit && c.declaredInOuterScope(s.Name) {
			// `x = ...` looks like an assignment, but bindings are
			// immutable: it cannot change the outer one, so it is refused
			// rather than silently doing nothing useful.
			c.addError(s.Token.Pos,
				"Variable %s is already bound and cannot be reassigned — bindings are immutable, so use %s := ... to declare a new one",
				s.Name, s.Name)
		}
	}

	if !types.IsAny(declType) && !types.IsAny(valType) {
		if !c.assignable(declType, valType) {
			c.addError(s.Token.Pos, "Variable %s declared as %s but assigned %s%s", s.Name, declType, valType, c.fitNote(declType, valType))
		}
	}

	c.checkUnknownFuncSlot("the binding "+s.Name, "binding", s.Value, declType)

	if s.Name == "_" {
		// `_` discards the value: it binds nothing, so it can be written again
		// in one scope and is never a name to read.
		return
	}
	if !types.IsAny(declType) {
		c.define(s.Name, declType)
		c.info.VarTypes[s.Name] = declType
	} else {
		c.define(s.Name, valType)
		c.info.VarTypes[s.Name] = valType
	}
}

func (c *Checker) checkFuncStmt(fn *ast.FuncStmt) {
	// The seed calls of a property or a fuzz target are read where the test is
	// declared, not inside another function.
	seeds := notSeeded
	if c.fn == nil {
		seeds = c.seedKindOf(fn.Name)
	}
	// The body runs when the function is called, wherever that is, so what
	// encloses the declaration does not reach into it.
	defer c.enterBody()()
	// A function written inside another one has to be nameable by the body that
	// contains it, and by itself so it can recurse. Top-level functions are
	// registered before checking begins; this covers the nested ones.
	if _, topLevel := c.info.FuncTypes[fn.Name]; !topLevel {
		c.define(fn.Name, c.funcSignatureType(fn))
	}

	// The type parameters are nameable throughout the signature and the body.
	defer c.withTypeVars(c.typeVarsOf(fn, fn.TypeParams))()

	c.checkTestFunc(fn)

	// Enforce type annotations on all parameters
	for _, p := range fn.Params {
		if p.TypeAnn == nil {
			c.addError(fn.Token.Pos, "Parameter %q of function %s must have a type annotation", p.Name, fn.Name)
		}
	}

	prevReturnType := c.currentReturnType
	retType := c.resolveDeclared(fn.ReturnType)
	c.currentReturnType = retType
	restore := c.enterFunc(fn.Name, fn.ReturnType != nil, retType)
	c.fn.decl = fn
	c.fn.kind, c.fn.pure = "function", !c.declEffect(fn)
	defer restore()

	// Typed functions must return on all paths
	if !types.IsAny(c.currentReturnType) && !isUnit(c.currentReturnType) && !blockAlwaysReturns(fn.Body) {
		c.reportMissingReturn(fn.Token.Pos, "Function", fn.Name, c.currentReturnType, fn.Body)
	}

	c.pushScope()
	for _, p := range fn.Params {
		pt := c.resolveTypeExpr(p.TypeAnn)
		c.define(p.Name, pt)
	}
	// The contract is read where only the parameters and what encloses the
	// function are in scope: a local of the body is not, so a clause that names
	// one is an undefined name.
	c.checkContracts(fn)
	// Functions written side by side in this body can call each other in either
	// order, so all their names are registered before any of their bodies is
	// checked. Registering each one as it is reached would report a call to a
	// sibling written further down as an undefined name.
	for _, stmt := range fn.Body {
		if nested, ok := stmt.(*ast.FuncStmt); ok {
			c.define(nested.Name, c.funcSignatureType(nested))
		}
	}
	var seedScope *seedScope
	if seeds != notSeeded {
		if seeds == fuzzSeeds {
			c.checkFuzzParams(fn)
		}
		seedScope = c.newSeedScope(fn, seeds)
	}
	for _, stmt := range fn.Body {
		if call := seedCallOf(stmt); call != nil && seedScope != nil {
			if !c.beforeSeed(seedScope, call) {
				continue
			}
			c.checkStmt(stmt)
			c.afterSeed(seedScope, call)
			continue
		}
		c.checkStmt(stmt)
	}
	c.popScope()

	c.currentReturnType = prevReturnType
}

// resultScopeName is where the returned value is kept while the ensures clauses
// are checked: a name no program can write, so that a parameter or a binding of
// the program's own, whatever it is called, is never taken for it.
const resultScopeName = "\x00result"

// checkContracts checks the clauses between a signature and its body. Each is
// a condition, so it must be a bool, and each is a pure place, since it is
// evaluated for its value alone: it may call any function that has no effects,
// and nothing that has them. In an ensures clause, `result` is the value the
// function returns. A function with effects may carry a contract too; it is
// checked as it runs.
func (c *Checker) checkContracts(fn *ast.FuncStmt) {
	if len(fn.Requires) == 0 && len(fn.Ensures) == 0 {
		return
	}
	for _, e := range fn.Requires {
		c.contractResult = "requires"
		c.checkContractExpr(fn, e, "requires")
	}
	if len(fn.Ensures) == 0 {
		c.contractResult = ""
		return
	}
	for _, p := range fn.Params {
		if p.Name == "result" {
			c.addError(p.Pos, "parameter result clashes with %s in the %s clause of %s; rename the parameter", "result", "ensures", fn.Name)
		}
	}
	c.pushScope()
	defer c.popScope()
	c.contractResult = "void"
	if fn.ReturnType != nil {
		c.contractResult = ""
		c.define(resultScopeName, c.currentReturnType)
	}
	for _, e := range fn.Ensures {
		c.checkContractExpr(fn, e, "ensures")
	}
	c.contractResult = ""
}

func (c *Checker) checkContractExpr(fn *ast.FuncStmt, e ast.Expr, kind string) {
	prevIn, prevFn := c.inContractClause, c.contractFn
	c.inContractClause, c.contractFn = true, c.fn
	defer func() { c.inContractClause, c.contractFn = prevIn, prevFn }()
	t := types.Unwrap(c.inferExpr(e))
	if !types.IsAny(t) {
		if _, ok := t.(types.BoolType); !ok {
			c.addError(e.Pos(), "A contract must be a bool, got %s in the %s clause of %s", t, kind, fn.Name)
		}
	}
}

// blockAlwaysReturns checks if all control-flow paths end with a return statement.
func blockAlwaysReturns(stmts []ast.Stmt) bool {
	if len(stmts) == 0 {
		return false
	}
	switch s := stmts[len(stmts)-1].(type) {
	case *ast.ReturnStmt:
		return true
	case *ast.IfStmt:
		return blockAlwaysReturns(s.Body) && blockAlwaysReturns(s.ElseBody)
	default:
		return false
	}
}

func (c *Checker) checkReturnStmt(s *ast.ReturnStmt) {
	if c.currentReturnType == nil {
		return
	}
	if s.Value == nil {
		if !types.IsAny(c.currentReturnType) && !isUnit(c.currentReturnType) {
			c.addError(s.Token.Pos, "Function requires a return value of type %s", c.currentReturnType)
		}
		return
	}
	if m, ok := s.Value.(*ast.MatchExpr); ok && m.Tail {
		// Each arm returns on its own, and is checked as a return is.
		c.inferMatch(m)
		return
	}
	valType := c.inferExpr(s.Value)
	if c.fn != nil && !c.fn.lambda {
		c.checkUnknownFuncSlot("the result of "+c.fn.name, "result", s.Value, c.currentReturnType)
	}
	if !types.IsAny(c.currentReturnType) && !types.IsAny(valType) {
		if !c.assignable(c.currentReturnType, valType) {
			c.addError(s.Token.Pos, "Return type mismatch: expected %s but got %s%s", c.currentReturnType, valType, c.fitNote(c.currentReturnType, valType))
		}
	}
}

func (c *Checker) checkIfStmt(s *ast.IfStmt) {
	c.checkCondition(s)
	c.pushScope()
	for _, stmt := range s.Body {
		c.checkStmt(stmt)
	}
	c.popScope()
	if len(s.ElseBody) > 0 {
		c.pushScope()
		for _, stmt := range s.ElseBody {
			c.checkStmt(stmt)
		}
		c.popScope()
	}
}

func (c *Checker) inferExpr(expr ast.Expr) types.Type {
	t := c.inferExprInner(expr)
	c.setType(expr, t)
	return t
}

func (c *Checker) inferExprInner(expr ast.Expr) types.Type {
	switch e := expr.(type) {
	case *ast.IntLit:
		return types.IntType{}
	case *ast.UIntLit:
		return types.UIntType{}
	case *ast.RuneLit:
		return types.RuneType{}
	case *ast.FloatLit:
		return types.FloatType{}
	case *ast.StringLit:
		return types.StringType{}
	case *ast.BoolLit:
		return types.BoolType{}
	case *ast.UnitLit:
		return types.UnitType{}
	case *ast.Ident:
		if !c.known(e.Name) {
			switch {
			case e.Name == "_":
				c.addError(e.Token.Pos, "%s", outParamOutsideGo)
			case e.Name == "result" && c.contractResult == "requires":
				c.addError(e.Token.Pos, "%s can only be used in an %s clause, where it is the value the function returns", "result", "ensures")
			case e.Name == "result" && c.contractResult == "void":
				c.addError(e.Token.Pos, "%s cannot be used in the %s clause of a function that returns no value", "result", "ensures")
			default:
				c.addError(e.Token.Pos, "undefined variable %s%s", e.Name, c.spelledHint(e.Name))
			}
		}
		if ft, isFunc := c.info.FuncTypes[e.Name]; isFunc && c.reachesTopLevelFunc(e.Name, ft) {
			c.info.FuncRefs[e] = true
		}
		if c.reachesBuiltin(e.Name) {
			c.info.BuiltinRefs[e] = true
			c.checkTestBuiltinRef(e)
			if read, ok := decoderConstants[e.Name]; ok {
				return types.DecoderType{Elem: read}
			}
		}
		if sum, ok := c.info.VariantSum[e.Name]; ok && c.reachesConstructor(e.Name) {
			// A variant named rather than called: None is the value itself,
			// and Some is the function that builds one.
			c.info.VariantRefs[e] = true
			st := c.info.SumTypes[sum]
			// A generic sum named by itself, None or Some, has arguments that
			// nothing here fixes: they are unknown, and fit what is wanted.
			st.Args = anyArgs(len(st.Params))
			fields := c.info.StructTypes[e.Name].Fields
			if len(fields) == 0 {
				return st
			}
			ps := make([]types.Type, len(fields))
			for i, f := range fields {
				ps[i] = types.Erase(f.Type)
			}
			return types.FuncType{Params: ps, Return: st}
		}
		return c.lookup(e.Name)
	case *ast.UnaryExpr:
		return c.inferUnary(e)
	case *ast.BinaryExpr:
		return c.inferBinary(e)
	case *ast.CallExpr:
		return c.inferCall(e)
	case *ast.LambdaExpr:
		return c.inferLambda(e)
	case *ast.ListLit:
		return c.inferList(e)
	case *ast.TupleLit:
		return c.inferTuple(e)
	case *ast.TryExpr:
		// The desugar pass rewrites a `?` it can place; one that is left is in
		// a place it cannot bind over.
		return c.unplacedTry(e)
	case *ast.IndexExpr:
		leftType := c.inferValue(e.Left)
		c.inferValue(e.Index)
		if owner, ok := goOwnerOf(leftType); ok && owner.Repr == nil {
			c.inferGoIndex(e, owner)
			return types.AnyType{}
		}
		if lt, ok := leftType.(types.ListType); ok {
			return lt.Elem
		}
		return types.AnyType{}
	case *ast.PipeExpr:
		leftType := c.inferExpr(e.Left)
		// The value on the left is handed to whatever stands on the right, so
		// a call written there reaches its function with one argument more
		// than it writes down, and a bare name there is a call of it with
		// exactly that one.
		switch right := e.Right.(type) {
		case *ast.CallExpr:
			c.pipedInto[right] = e.Left
		case *ast.Ident:
			// A bare name piped into is called, so it resolves the way a call
			// does — the binding wins if it has taken the name.
			c.noteCallResolution(right)
			c.checkBuiltinArity(right, 1)
		}
		rightType := c.inferExpr(e.Right)
		var goCall types.Type
		if m, isMember := e.Right.(*ast.MemberExpr); isMember {
			// A pipe into a Go function is a call of it, so it has the type the
			// call has: what Go answers, a Rune where Go gives a rune.
			goCall = c.checkPipedGoCall(e, m)
		}
		c.noteBareCall(e.Right, rightType)
		if goCall != nil {
			return goCall
		}
		if ft, ok := rightType.(types.FuncType); ok {
			if id, isIdent := e.Right.(*ast.Ident); isIdent && !c.reachesBuiltin(id.Name) && len(ft.Params) > 0 {
				// A bare name piped into is called with the value on the left,
				// which has to be what the function takes first.
				c.checkPipedArg(e, ft, leftType)
			}
			if m, isMember := e.Right.(*ast.MemberExpr); isMember && len(ft.Params) > 0 {
				// A method of a Go value named on the right is called with the
				// value on the left, which has to be what it takes first.
				if _, ok := goOwnerOf(c.typeOf(m.Object)); ok {
					c.checkPipedArg(e, ft, leftType)
				}
			}
			return ft.Return
		}
		return rightType
	case *ast.UpdateExpr:
		return c.inferUpdate(e)
	case *ast.MapLit:
		for _, k := range e.Keys {
			// A dict is keyed by string literals. Anything else was accepted
			// here and then dropped while generating code, so `{1: "a"}` built
			// an empty dict rather than saying it could not be built.
			if _, ok := k.(*ast.StringLit); !ok {
				c.addError(e.Token.Pos, "Dict keys must be string literals")
			}
			c.inferExpr(k)
		}
		for _, v := range e.Vals {
			c.inferValue(v)
		}
		// The value type is left open: a dict routinely holds a mixture, as
		// an HTTP response does with its status, body and headers.
		return types.MapType{Val: types.AnyType{}}
	case *ast.MatchExpr:
		return c.inferMatch(e)
	case *ast.IfStmt:
		return c.inferIfExpr(e)
	case *ast.BlockExpr:
		return c.inferBranch(e.Stmts)
	case *ast.MemberExpr:
		if m, ok := c.goMember(e); ok && m.Type != nil && (m.Kind == types.GoVarMember || m.Kind == types.GoConstMember) {
			c.inferValue(e.Object)
			if m.Kind == types.GoConstMember {
				c.info.GoConsts[e] = true
			}
			return m.Type
		}
		objType := c.completeType(types.Unwrap(c.inferValue(e.Object)))
		if owner, ok := goOwnerOf(objType); ok {
			return c.inferGoField(e, owner)
		}
		if ct, ok := objType.(types.NewType); ok {
			if e.Member == "value" {
				return ct.Underlying
			}
			c.addError(e.Token.Pos, "%s has no field %s", ct.Name, e.Member)
			return types.AnyType{}
		}
		if st, ok := objType.(types.SumType); ok {
			return c.inferSumMember(e, st)
		}
		if kt, ok := objType.(types.StructType); ok {
			for _, f := range kt.Fields {
				if f.Name == e.Member {
					return f.Type
				}
			}
			c.addError(e.Token.Pos, "%s has no field %s", kt.Name, e.Member)
		}
		return types.AnyType{}
	case *ast.ResultExpr:
		// The returned value is bound under a name no program can write, so a
		// binding of the program's own called result is never taken for it.
		if c.bound(resultScopeName) {
			return c.lookup(resultScopeName)
		}
		c.addError(e.Token.Pos, "%s cannot be used in the %s clause of a function that returns no value", "result", "ensures")
		return types.AnyType{}
	default:
		return types.AnyType{}
	}
}

func (c *Checker) inferUnary(e *ast.UnaryExpr) types.Type {
	operand := c.inferValue(e.Right)
	switch e.Op {
	case token.MINUS:
		if types.IsAny(operand) {
			return types.AnyType{}
		}
		if _, ok := types.Peel(operand).(types.UIntType); ok {
			// An unsigned value has no negative, and 0u - x is an overflow
			// defect for any x above zero, so no spelling is offered.
			c.addError(e.Token.Pos, "Cannot negate %s; an unsigned integer has no negative, so use a signed integer", operand)
			return types.AnyType{}
		}
		if types.IsNumeric(types.Peel(operand)) {
			return operand
		}
		c.addError(e.Token.Pos, "Cannot negate %s%s%s", operand, derefNote(operand), runeNote(types.Peel(operand), types.Peel(operand)))
		return types.AnyType{}
	case token.NOT:
		// There is no truthiness: only a bool can be negated. An operand of
		// no known type is checked when the program runs.
		if !types.IsAny(operand) {
			if _, ok := types.Unwrap(operand).(types.BoolType); !ok {
				c.addError(e.Token.Pos, "Cannot negate %s with !; it needs a bool", operand)
			}
		}
		return types.BoolType{}
	}
	return types.AnyType{}
}

// nilFromGo reports whether a comparison is a Go value with () : a nil slice,
// map or pointer comes back from Go as (), whatever type it has, so a list, a
// dict or a Go value may be compared with it.
func nilFromGo(a, b types.Type) bool {
	nilable := func(t types.Type) bool {
		switch t.(type) {
		case types.ListType, types.MapType, types.GoType:
			return true
		}
		return false
	}
	_, aUnit := a.(types.UnitType)
	_, bUnit := b.(types.UnitType)
	return (aUnit && nilable(b)) || (bUnit && nilable(a))
}

func (c *Checker) inferBinary(e *ast.BinaryExpr) types.Type {
	if e.Op == token.COMPOSE_R || e.Op == token.COMPOSE_L {
		return c.inferCompose(e)
	}
	left := c.inferValue(e.Left)
	var right types.Type
	if e.Op == token.AND || e.Op == token.OR {
		right = c.lazily(func() types.Type { return c.inferValue(e.Right) })
	} else {
		right = c.inferValue(e.Right)
	}

	if t, ok := c.typeVarOperand(e, left, right); ok {
		return t
	}

	// Unwrap aliases for transparent type checking, and read a Go type the
	// runtime holds as a number or a string (time.Duration) as that.
	uleft := types.Peel(left)
	uright := types.Peel(right)

	// If either side is AnyType, skip checking
	if types.IsAny(uleft) || types.IsAny(uright) {
		switch e.Op {
		case token.AND, token.OR:
			// What is known of one side is checked even when the other is not.
			for _, side := range []types.Type{uleft, uright} {
				if _, isBool := side.(types.BoolType); !types.IsAny(side) && !isBool {
					c.addError(e.Token.Pos, "Logical operator requires bool operands, got %s and %s", left, right)
					break
				}
			}
			return types.BoolType{}
		case token.EQ, token.NEQ, token.LT, token.GT, token.LTE, token.GTE:
			return types.BoolType{}
		default:
			return types.AnyType{}
		}
	}

	switch e.Op {
	case token.PLUS:
		if uleft.Equals(uright) {
			switch uleft.(type) {
			case types.IntType, types.UIntType, types.FloatType, types.StringType:
				if t, ok := arithResult(left, right); ok {
					return t
				}
			}
		}
		c.addError(e.Token.Pos, "Cannot add %s and %s%s%s", left, right, derefNote(left, right), runeNote(uleft, uright))
		return types.AnyType{}

	case token.MINUS, token.STAR, token.SLASH:
		if uleft.Equals(uright) && types.IsNumeric(uleft) {
			if t, ok := arithResult(left, right); ok {
				return t
			}
		}
		op := map[token.TokenType]string{token.MINUS: "subtract", token.STAR: "multiply", token.SLASH: "divide"}
		c.addError(e.Token.Pos, "Cannot %s %s and %s%s%s", op[e.Op], left, right, derefNote(left, right), runeNote(uleft, uright))
		return types.AnyType{}

	case token.PERCENT:
		if uleft.Equals(uright) {
			switch uleft.(type) {
			case types.IntType, types.UIntType:
				if t, ok := arithResult(left, right); ok {
					return t
				}
			}
		}
		c.addError(e.Token.Pos, "Cannot modulo %s and %s%s%s", left, right, derefNote(left, right), runeNote(uleft, uright))
		return types.AnyType{}

	case token.EQ, token.NEQ:
		// Allow comparison between different newtype types (runtime handles it)
		_, leftIsNewType := uleft.(types.NewType)
		_, rightIsNewType := uright.(types.NewType)
		if isPointer(uleft) && isPointer(uright) {
			// The address of a pointer is not a value here: what it points at is.
			c.addError(e.Token.Pos, "Cannot compare %s and %s; compare what they point at with .deref()", left, right)
			return types.BoolType{}
		}
		canCompare := (leftIsNewType && rightIsNewType) || uleft.Equals(uright) || nilFromGo(uleft, uright)
		if !canCompare {
			c.addError(e.Token.Pos, "Cannot compare %s and %s%s%s", left, right, derefNote(left, right), runeNote(uleft, uright))
		}
		return types.BoolType{}

	case token.LT, token.GT, token.LTE, token.GTE:
		if uleft.Equals(uright) && (types.IsNumeric(uleft) || isRune(uleft)) {
			return types.BoolType{}
		}
		c.addError(e.Token.Pos, "Cannot compare %s and %s%s%s", left, right, derefNote(left, right), runeNote(uleft, uright))
		return types.BoolType{}

	case token.AND, token.OR:
		_, lok := uleft.(types.BoolType)
		_, rok := uright.(types.BoolType)
		if !lok || !rok {
			c.addError(e.Token.Pos, "Logical operator requires bool operands, got %s and %s", left, right)
		}
		return types.BoolType{}
	}

	return types.AnyType{}
}

func isRune(t types.Type) bool {
	_, ok := t.(types.RuneType)
	return ok
}

// runeNote is what to write when a Rune meets an operator that is not its
// own: a Rune is a code point, not a number and not text, and the builtins
// that cross are named. Empty when neither operand is a Rune.
func runeNote(left, right types.Type) string {
	if !isRune(left) && !isRune(right) {
		return ""
	}
	other := left
	if isRune(left) {
		other = right
	}
	switch other.(type) {
	case types.StringType:
		return "; a Rune is not text: write runesToString([c]) to make a String of it"
	case types.IntType, types.UIntType:
		return "; a Rune is not an Int: write runeToInt(c) to get its code point, or intToRune(n) to turn an Int into an Option[Rune]"
	}
	return "; a Rune is a code point, not a number: write runeToInt(c) to calculate with it, and intToRune(n) to turn the result back into an Option[Rune]"
}

// arithResult is the type of an arithmetic operator on operands that are the
// same number (or text) once a Go named type is read as what it is (#324).
//
// A Go named type that is read as a number (time.Duration) stays that type
// through the arithmetic, as it does in Go, so that its methods are still
// there: time.second * 90 is a time.Duration. Whisker has no untyped constants, so
// a plain number takes the place one has in Go, and 90 * time.second is a
// time.Duration too. Two different named types do not meet (Duration and
// Month), which is false here.
func arithResult(left, right types.Type) (types.Type, bool) {
	l, lok := goRepr(left)
	r, rok := goRepr(right)
	switch {
	case lok && rok:
		if l.Pkg != r.Pkg || l.Name != r.Name {
			return nil, false
		}
		return left, true
	case rok:
		return right, true
	}
	return left, true
}

// goRepr is the Go named type t is, when the runtime reads it as something
// else (a number, text).
func goRepr(t types.Type) (types.GoType, bool) {
	g, ok := types.Unwrap(t).(types.GoType)
	return g, ok && g.Repr != nil
}

// outParamOutsideGo is said of a _ anywhere but in an argument of a Go call.
const outParamOutsideGo = "_ marks a Go out-parameter, so it only goes in a call to a Go function"

// isOutParam reports whether an argument is written _, which marks where a Go
// function writes its result.
func isOutParam(arg ast.Expr) bool {
	id, ok := arg.(*ast.Ident)
	return ok && id.Name == "_"
}

// fieldOwner names the record or sum type that a member call takes its member
// from, when the receiver's type is one the program declares and the member is
// one of its fields. Nothing else says the member is a function of Whisker's.
func (c *Checker) fieldOwner(m *ast.MemberExpr, recv types.Type) (string, bool) {
	if m == nil || recv == nil {
		return "", false
	}
	switch t := c.completeType(types.Unwrap(recv)).(type) {
	case types.StructType:
		for _, f := range t.Fields {
			if f.Name == m.Member {
				return t.Name, true
			}
		}
	case types.SumType:
		for _, v := range t.Variants {
			for _, f := range v.Fields {
				if f.Name == m.Member {
					return t.Name, true
				}
			}
		}
	}
	return "", false
}

// takesOutParam reports whether a call is one to Go: a function of a package
// imported with `import go`, or a member of a value, which is a Go value's method
// or a field holding a function. A function of the runtime's own packages is not, and
// neither is a call of a name.
func (c *Checker) takesOutParam(e *ast.CallExpr) bool {
	m, ok := e.Fn.(*ast.MemberExpr)
	if !ok {
		return false
	}
	if id, ok := m.Object.(*ast.Ident); ok && !c.bound(id.Name) {
		if _, imported := c.info.ImportNames[id.Name]; imported && !c.goImports[id.Name] {
			return false
		}
	}
	return true
}

func (c *Checker) inferCall(e *ast.CallExpr) types.Type {
	builtin := c.builtinCallee(e)
	gc := c.beginGenericCall(e)
	// The receiver of a member call is inferred once, here: the out-parameter
	// rule reads its type, and the call below reads the same type rather than
	// inferring the receiver again, which would report its errors twice.
	callee, isMember := e.Fn.(*ast.MemberExpr)
	var recv types.Type
	if isMember {
		recv = c.inferValue(callee.Object)
	}
	fieldRefused := false
	for i, arg := range e.Args {
		if isOutParam(arg) {
			// _ is where a Go function writes its result, so it is an argument
			// of nothing else. It has no value of its own to infer.
			if !c.takesOutParam(e) {
				c.addError(arg.Pos(), "%s", outParamOutsideGo)
			} else if owner, ok := c.fieldOwner(callee, recv); ok && !fieldRefused {
				// A field of a record the program declares holds a function.
				// The call is refused once, however many _ it has.
				c.addError(arg.Pos(), "%s: %s is a field of %s, not a Go function", outParamOutsideGo, callee.Member, owner)
				fieldRefused = true
			}
			c.setType(arg, types.AnyType{})
			continue
		}
		if gc != nil {
			c.hintLambda(gc, e, i, arg)
		}
		c.inferExpr(arg)
		if gc != nil {
			c.bindArg(gc, e, i, arg)
		}
	}
	if gc != nil {
		c.finishGenericCall(e, gc)
	}
	args := c.callArgs(e)
	if builtin == "filter" || builtin == "find" {
		c.checkPredicate(e)
	}

	if ident, ok := e.Fn.(*ast.Ident); ok {
		// A builtin that is a value is named, not called: asInt is the
		// decoder itself.
		if read, isDecoder := decoderConstants[ident.Name]; isDecoder && c.reachesBuiltin(ident.Name) {
			c.addError(e.Token.Pos, "%s is a decoder, not a function, and cannot be called; write %s without parentheses", ident.Name, ident.Name)
			return types.DecoderType{Elem: read}
		}
		c.noteCallResolution(ident)
		c.checkBuiltinArity(ident, len(e.Args)+c.pipedArgs(e))

		// Check built-in functions, when the name still reaches one here.
		if c.reachesBuiltin(ident.Name) {
			if effectBuiltin(ident.Name) {
				c.noteEffect(e.Token.Pos, fmt.Sprintf("call %s, which has side effects", ident.Name))
			}
			c.noteCallbackEffects(e, ident.Name)
			c.checkParMapArg(e, ident.Name)
			if ident.Name == "unwrapOr" && len(args) == 2 {
				if t, ok := c.unwrapOrResult(e, args); ok {
					return t
				}
			}
			if gc != nil {
				return gc.inst.Return
			}
			switch ident.Name {
			case "toFloat":
				return c.convertedFrom(e, args, types.FloatType{})
			case "parseInt":
				return c.parsedFrom(e, args, types.IntType{})
			case "parseFloat":
				return c.parsedFrom(e, args, types.FloatType{})
			case "truncate":
				return c.truncatedFrom(e, args)
			case "toUInt":
				return c.reboundFrom(e, args, types.IntType{}, types.UIntType{}, "an Int")
			case "toInt":
				return c.reboundFrom(e, args, types.UIntType{}, types.IntType{}, "a UInt")
			case "toString":
				return types.StringType{}
			case "len":
				return types.IntType{}
			case "contains":
				return types.BoolType{}
			case "indexOf":
				return types.IntType{}
			case "split":
				return types.ListType{Elem: types.StringType{}}
			case "toBytes":
				return types.ListType{Elem: types.IntType{}}
			case "toRunes":
				c.takesArg(e, args, types.StringType{}, "a String")
				return types.ListType{Elem: types.RuneType{}}
			case "runeToInt":
				c.takesArg(e, args, types.RuneType{}, "a Rune")
				return types.IntType{}
			case "intToRune":
				return c.reboundFrom(e, args, types.IntType{}, types.RuneType{}, "an Int")
			case "runesToString":
				c.takesArg(e, args, types.ListType{Elem: types.RuneType{}}, "a List[Rune]")
				return types.StringType{}
			case "join", "slice":
				return types.StringType{}
			case "upper", "lower", "trim", "replace", "pad":
				return types.StringType{}
			case "sort", "reverse":
				return types.ListType{Elem: types.AnyType{}}
			case "keys":
				return types.ListType{Elem: types.StringType{}}
			case "print":
				return types.UnitType{}
			// exit does not come back, so it has no result worth a type. It still
			// ends the program with a defect when the status it was given is not one
			// a process can report.
			case "exit":
				return types.AnyType{}
			case "head":
				return types.AnyType{}
			// These build a list out of a list, so say what they actually
			// return. The element type is left open because none of them
			// promises to preserve it — map maps to whatever its lambda returns.
			case "tail", "append", "map", "filter", "flatMap":
				return types.ListType{Elem: types.AnyType{}}
			// range counts: a half-open run of integers.
			case "range":
				return types.ListType{Elem: types.IntType{}}
			// each runs a function for what it does, and has nothing to give back.
			case "each", "seed":
				return types.UnitType{}
			// fold folds a list down to a single value of the caller's choosing.
			case "fold":
				return types.AnyType{}
			case "assert", "assertNot":
				// A condition like any other: there is no truthiness.
				if len(args) > 0 {
					if t := types.Unwrap(c.typeOf(args[0])); t != nil && !types.IsAny(t) {
						if _, ok := t.(types.BoolType); !ok {
							c.addError(args[0].Pos(), "%s expects a bool condition, got %s", ident.Name, t)
						}
					}
				}
				// An assertion is run for what it does, and has no value.
				return types.UnitType{}
			case "assertEq":
				return types.UnitType{}
			case "assertViolates":
				return types.AnyType{}
			case "test", "describe":
				return c.inferTestCall(e, ident.Name, args)
			}
		}

		// Check newtype constructors, when the name still reaches one.
		if ct, ok := c.info.NewTypes[ident.Name]; ok && c.reachesConstructor(ident.Name) {
			if len(args) != 1 {
				c.addError(e.Token.Pos, "%s expects 1 argument but got %d",
					ident.Name, len(args))
			} else {
				c.checkUnknownFuncSlot("the value of "+ident.Name, "wrapped value", args[0], ct.Underlying)
				argType := c.typeOf(args[0])
				if argType != nil && !types.IsAny(argType) && !types.IsAny(ct.Underlying) {
					if !c.assignable(ct.Underlying, argType) {
						c.addError(e.Token.Pos, "%s expects %s but got %s",
							ident.Name, ct.Underlying, argType)
					}
				}
			}
			return ct
		}

		// Check struct constructors, when the name still reaches one.
		if kt, ok := c.info.StructTypes[ident.Name]; ok && c.reachesConstructor(ident.Name) {
			if len(args) != len(kt.Fields) {
				c.addError(e.Token.Pos, "%s expects %d fields but got %d",
					ident.Name, len(kt.Fields), len(args))
			} else {
				for i, a := range args {
					ft := kt.Fields[i].Type
					if gc != nil {
						ft = gc.inst.Params[i]
					}
					c.checkUnknownFuncSlot(fmt.Sprintf("field %s of %s", kt.Fields[i].Name, ident.Name), "field", a, ft)
					argType := c.typeOf(a)
					if argType != nil && !types.IsAny(argType) && !types.IsAny(types.Unwrap(ft)) && !c.assignable(ft, argType) {
						c.addError(e.Token.Pos, "Field %s of %s expects %s but got %s%s",
							kt.Fields[i].Name, ident.Name, ft, argType, c.fitNote(ft, argType))
					}
				}
			}
			if gc != nil {
				return gc.inst.Return
			}
			if sum, ok := c.info.VariantSum[ident.Name]; ok {
				return c.info.SumTypes[sum]
			}
			return kt
		}

		// Check user-defined functions, when the name still reaches one here.
		// Which declaration a call goes to is settled in the scope it was
		// written in, the same as a name read rather than called, and is
		// recorded so that codegen does not have to work it out again.
		if ft, ok := c.info.FuncTypes[ident.Name]; ok && c.reachesTopLevelFunc(ident.Name, ft) {
			c.info.FuncRefs[ident] = true
			if gc != nil {
				ft = gc.inst
			}
			return c.checkFuncCall(e, ft, ident.Name)
		}

		// Check function-typed variables (partials/lambdas in scope), which is
		// also where a name a local took over from a top-level function lands.
		if ft, ok := types.Unwrap(c.lookup(ident.Name)).(types.FuncType); ok {
			if gc != nil {
				ft = gc.inst
			}
			return c.checkFuncCall(e, ft, ident.Name)
		}
		// A binding whose type is known and is not a function cannot be
		// called. This used to be left to the running program, which said
		// "not callable" there — and a parameter written `f Int` or
		// `f List` to stand for a function went unremarked until then.
		if c.bound(ident.Name) {
			if t := c.lookup(ident.Name); !types.IsAny(types.Unwrap(t)) {
				c.addError(e.Token.Pos, "%s is %s, not a function, and cannot be called", ident.Name, t)
				return types.AnyType{}
			}
		}
	}

	// Handle member call (e.g. c.name(), a field holding a function, or a Go value's method)
	if member, ok := e.Fn.(*ast.MemberExpr); ok {
		// A Go type written as a call is a conversion, which has no effects.
		if t, ok := c.checkGoConversion(e, member); ok {
			return t
		}
		if what, ok := c.effectfulMember(member); ok {
			c.noteEffect(e.Token.Pos, what)
		}
		objType := types.Unwrap(recv)
		if owner, ok := goOwnerOf(objType); ok {
			c.noteGoMethodCall(e.Token.Pos, ast.ExprStringSpelled(e.Fn))
			return c.checkGoMethodCall(e, member, owner)
		}
		if gf, gname := c.goFuncOf(e); gf != nil {
			return c.checkGoCall(e, gf, gname, nil)
		}
		typeName := ""
		switch tt := objType.(type) {
		case types.StructType:
			typeName = tt.Name
		case types.SumType:
			typeName = tt.Name
		case types.NewType:
			typeName = tt.Name
		}
		if typeName != "" {
			// A field holding a function is called with a dot, on a sum too,
			// when every variant carries it. Anything else a user type is
			// called with is a method, and there are none.
			if st, isSum := c.completeType(objType).(types.SumType); isSum {
				carried := false
				// Every variant's field has to hold a function. Where they
				// disagree, inferSumMember answers the field as unknown,
				// which must not let a variant holding an int through.
				for _, v := range st.Variants {
					for _, f := range v.Fields {
						if f.Name != member.Member {
							continue
						}
						carried = true
						switch types.Unwrap(f.Type).(type) {
						case types.FuncType, types.AnyType:
						default:
							c.addError(e.Token.Pos, "%s.%s is %s in %s, not a function, and cannot be called",
								typeName, member.Member, f.Type, v.Name)
							return types.AnyType{}
						}
					}
				}
				if carried {
					ft := c.inferSumMember(member, st)
					switch callee := types.Unwrap(ft).(type) {
					case types.FuncType:
						return c.checkFuncCall(e, callee, typeName+"."+member.Member)
					case types.AnyType:
						// Either nothing is known about the field, or
						// inferSumMember has already said why it cannot be read.
						c.noteUnknownCall(e.Token.Pos, typeName+"."+member.Member)
						return types.AnyType{}
					}
					c.addError(e.Token.Pos, "%s.%s is %s, not a function, and cannot be called", typeName, member.Member, ft)
					return types.AnyType{}
				}
			}
			if kt, isStruct := c.completeType(objType).(types.StructType); isStruct {
				for _, f := range kt.Fields {
					if f.Name != member.Member {
						continue
					}
					switch ft := types.Unwrap(f.Type).(type) {
					case types.FuncType:
						return c.checkFuncCall(e, ft, typeName+"."+member.Member)
					case types.AnyType:
						c.noteUnknownCall(e.Token.Pos, typeName+"."+member.Member)
						return types.AnyType{}
					}
					c.addError(e.Token.Pos, "%s.%s is %s, not a function, and cannot be called", typeName, member.Member, f.Type)
					return types.AnyType{}
				}
			}
			c.addError(e.Token.Pos, "%s", c.methodsGone())
			return types.AnyType{}
		}
		// A member of a value whose type is not known.
		c.noteUnknownCall(e.Token.Pos, ast.ExprStringSpelled(e.Fn))
		return types.AnyType{}
	}

	// Handle chained calls (e.g. add(1)(2)) — check if callee returns a FuncType.
	fnType := c.inferExpr(e.Fn)
	if ft, ok := types.Unwrap(fnType).(types.FuncType); ok {
		return c.checkFuncCall(e, ft, "")
	}
	if _, isIdent := e.Fn.(*ast.Ident); !isIdent && !types.IsAny(types.Unwrap(fnType)) {
		c.addError(e.Token.Pos, "cannot call a value of type %s: it is not a function", fnType)
	}
	if types.IsAny(types.Unwrap(fnType)) {
		if id, isIdent := e.Fn.(*ast.Ident); !isIdent || c.bound(id.Name) {
			c.noteUnknownCall(e.Token.Pos, ast.ExprStringSpelled(e.Fn))
		}
	}
	return types.AnyType{}
}

// checkFuncCall validates arguments against a FuncType and returns the result type.
// For partial application (fewer args), it returns a FuncType with the remaining params.
func (c *Checker) checkFuncCall(e *ast.CallExpr, ft types.FuncType, calleeName string) types.Type {
	args := c.callArgs(e)
	if len(args) > len(ft.Params) {
		if calleeName != "" {
			c.addError(e.Token.Pos, "Function %s expects at most %d arguments but got %d",
				calleeName, len(ft.Params), len(args))
		} else {
			c.addError(e.Token.Pos, "Function expects at most %d arguments but got %d",
				len(ft.Params), len(args))
		}
		return ft.Return
	}
	for i, arg := range args {
		c.checkUnknownFuncArg(i, arg, ft.Params[i])
		argType := c.typeOf(arg)
		if argType != nil && !types.IsAny(argType) && !types.IsAny(ft.Params[i]) && !c.assignable(ft.Params[i], argType) {
			c.addError(e.Token.Pos, "Argument %d: expected %s but got %s%s", i+1, ft.Params[i], argType, c.fitNote(ft.Params[i], argType))
		}
	}
	if len(args) < len(ft.Params) {
		remainingParams := make([]types.Type, len(ft.Params)-len(args))
		copy(remainingParams, ft.Params[len(args):])
		return types.FuncType{Params: remainingParams, Return: ft.Return, Effect: ft.Effect}
	}
	return c.callResult(e, ft, calleeName)
}

// callResult is the type of a call that has every argument it needs: what the
// function returns.
func (c *Checker) callResult(e *ast.CallExpr, ft types.FuncType, calleeName string) types.Type {
	if len(c.callArgs(e)) < len(ft.Params) {
		return ft.Return
	}
	c.noteCallEffects(e, ft, calleeName)
	return ft.Return
}

func (c *Checker) inferLambda(e *ast.LambdaExpr) types.Type {
	// As for a named function: what encloses a lambda does not reach into it.
	defer c.enterBody()()
	// A lambda is a function of its own, and `?` in it returns from it.
	lam := &fnContext{lambda: true, markedEffect: e.Effect}
	defer func(prev *fnContext) { c.fn = prev }(c.fn)
	c.fn = lam
	c.pushScope()
	paramTypes := make([]types.Type, len(e.Params))
	hint, hinted := c.lambdaHint[e]
	for i, p := range e.Params {
		pt := c.resolveTypeExpr(p.TypeAnn)
		if hinted && p.TypeAnn == nil && i < len(hint.Params) && hint.Params[i] != nil {
			// What the callee expects of this lambda's parameter.
			pt = hint.Params[i]
		}
		paramTypes[i] = pt
		c.define(p.Name, pt)
	}
	retType := c.inferLambdaBody(e)
	c.popScope()
	ft := types.FuncType{Params: paramTypes, Return: retType, Effect: e.Effect}
	if lam.effect {
		// Not marked, but it does something that has effects, so it has them.
		ft.Effect = true
		c.lambdaEffects[e] = lam.effectReason
	}
	return ft
}

// inferLambdaBody infers the result type of a lambda. A block body is checked
// statement by statement; its type comes from a trailing expression statement,
// and is otherwise left open.
func (c *Checker) inferLambdaBody(e *ast.LambdaExpr) types.Type {
	if e.Block == nil {
		t := c.inferExpr(e.Body)
		return t
	}

	// A return in a block body is the lambda's, not an enclosing function's. A
	// lambda declares no return type, so anything goes.
	prevReturnType := c.currentReturnType
	c.currentReturnType = types.AnyType{}
	defer func() { c.currentReturnType = prevReturnType }()

	var retType types.Type = types.AnyType{}
	for i, stmt := range e.Block {
		if exprStmt, ok := stmt.(*ast.ExprStmt); ok && i == len(e.Block)-1 {
			retType = c.inferExpr(exprStmt.Expr)
			continue
		}
		c.checkStmt(stmt)
	}
	return retType
}

func (c *Checker) inferList(e *ast.ListLit) types.Type {
	if len(e.Items) == 0 {
		return types.ListType{Elem: types.AnyType{}}
	}
	items := make([]types.Type, len(e.Items))
	for i, item := range e.Items {
		items[i] = c.inferExpr(item)
	}
	return c.listOf(e, items)
}

// assignable reports whether a value of type src may be used where dst is
// wanted. It is Equals, except that a function with effects does not fit a
// function type that has none.
func (c *Checker) assignable(dst, src types.Type) bool {
	if dst.Equals(src) {
		df, dok := types.Unwrap(dst).(types.FuncType)
		sf, sok := types.Unwrap(src).(types.FuncType)
		return !dok || !sok || types.EffectFits(df, sf)
	}
	return false
}

// fitNote explains, for an error message, why a function does not fit a
// function type: the effects it has.
func (c *Checker) fitNote(dst, src types.Type) string {
	if note := derefNote(src, dst); note != "" {
		return note
	}
	if df, ok := types.Unwrap(dst).(types.FuncType); ok {
		if sf, ok := types.Unwrap(src).(types.FuncType); ok && !types.EffectFits(df, sf) {
			return c.effectNote(df, sf)
		}
	}
	return ""
}

// isPointer reports whether t is a Go pointer to a number or text.
func isPointer(t types.Type) bool {
	g, ok := types.Unwrap(t).(types.GoType)
	return ok && g.Pointee != nil
}

// derefNote says how to get a number or text out of a pointer to one, when a
// message is about a pointer where something else was wanted: it is read with
// .deref(), and is not itself the number. It is empty unless one of the types
// is such a pointer.
func derefNote(ts ...types.Type) string {
	for _, t := range ts {
		if g, ok := types.Unwrap(t).(types.GoType); ok && g.Pointee != nil {
			return "; read what it points at with .deref()"
		}
	}
	return ""
}

// methodsGone is the error for a call of a method on a value of a type the
// program declares: there are none, and a function that takes the value as
// its first argument does the same.
func (c *Checker) methodsGone() string {
	return whisker.RetiredMethodMessage("fn area(s Shape) Float", dialect.Whisker.Pipe)
}

// markTailCalls records the calls of fn to itself in tail position: a body
// that ends in `fn(a, b)`, with every argument supplied and the name still
// reaching fn where it is written. When fn declares a result type other than
// unit, the parser made that last expression the returned value
// (ast.ImplicitReturn), so it is the value of a ReturnStmt.
//
// Only the body's own statements are looked at, through the branches of an
// if and the arms of a match that end it. A lambda or a nested fn is a
// function of its own, whose last expression is its own value rather than
// fn's, so neither is entered.
func (c *Checker) markTailCalls(fn *ast.FuncStmt, stmts []ast.Stmt) {
	for _, stmt := range stmts {
		switch s := stmt.(type) {
		case *ast.ReturnStmt:
			if c.isSelfTailCall(fn, s) {
				c.info.TailCalls[s] = true
			}
		case *ast.IfStmt:
			c.markTailCalls(fn, s.Body)
			c.markTailCalls(fn, s.ElseBody)
		}
		if m := tailMatchOf(stmt); m != nil {
			for _, arm := range m.Arms {
				c.markTailCalls(fn, arm.Tail)
			}
		}
	}
}

// tailMatchOf answers the match a statement returns whose arms return on
// their own, or nil.
func tailMatchOf(stmt ast.Stmt) *ast.MatchExpr {
	if ret, ok := stmt.(*ast.ReturnStmt); ok {
		if m, ok := ret.Value.(*ast.MatchExpr); ok && m.Tail {
			return m
		}
	}
	return nil
}

func (c *Checker) isSelfTailCall(fn *ast.FuncStmt, s *ast.ReturnStmt) bool {
	// A call that jumps back to the top would skip the contract's checks on the
	// way in and out, so a function with a contract is called like any other.
	if len(fn.Requires) > 0 || len(fn.Ensures) > 0 {
		return false
	}
	call, ok := s.Value.(*ast.CallExpr)
	if !ok {
		return false
	}
	ident, ok := call.Fn.(*ast.Ident)
	if !ok || ident.Name != fn.Name || !c.info.FuncRefs[ident] {
		return false
	}
	return len(call.Args) == len(fn.Params)
}

// fnContext is what the body being checked is: a function, or a lambda. It
// decides where `?` and a failing statement are allowed.
type fnContext struct {
	// name is the function's name, for messages.
	name string
	// declared is set when the function writes a return type. One that does
	// not is not checked for failing: it is the older, looser kind.
	declared bool
	// ret is the type it returns, when it declares one.
	ret types.Type
	// test is set for a test or example function, where an Err that `?` meets
	// fails the test.
	test bool
	// lambda is set for a lambda: `?` in it returns from it.
	lambda bool
	// decl is the declaration of a named function.
	decl *ast.FuncStmt
	// kind is "function" or "lambda", for messages about effects.
	kind string
	// pure is set, under strict effects, for a function or method that may not
	// call anything with effects: one not marked as having them, and not a
	// test.
	pure bool
	// markedEffect is set for a lambda written with the effect marker.
	markedEffect bool
	// effect is set once the body of a lambda that is not marked is found to
	// call something with effects: the lambda then has them too.
	effect bool
	// effectReason is the first such thing, for messages.
	effectReason string
}

// enterFunc starts checking a function body, returning a function that
// restores what was there.
func (c *Checker) enterFunc(name string, declared bool, ret types.Type) func() {
	prev := c.fn
	c.fn = &fnContext{name: name, declared: declared, ret: ret, test: c.isTestName(name)}
	return func() { c.fn = prev }
}

// isTestName reports whether a function's name marks it as a test or an
// example, in the program's dialect.
func (c *Checker) isTestName(name string) bool {
	p := dialect.Whisker.Prefixes
	return dialect.HasPrefix(name, p.Test) || dialect.HasPrefix(name, p.Output)
}
