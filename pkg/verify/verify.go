// Package verify turns a pure function and its contract into SMT-LIB 2.
//
// The question put to a solver is the negation of what the function promises:
// is there an input that satisfies every `requires` and still breaks an
// `ensures`? If not, the contract holds for every input, which no number of
// test runs can say. Integers are 64-bit vectors that wrap around on overflow.
// A program's int does not wrap — an overflow is a defect — so each addition,
// subtraction, multiplication, negation and signed division is also an
// obligation: that it does not overflow, wherever it is reached. Once one has
// been met on a path, what comes after it assumes that it did not, since a run
// that overflowed stopped there; so a contract is never broken only by a value
// that wrapped.
//
// Only a small, exact part of the language is translated: integers (signed and
// unsigned), floats (IEEE binary64 with NaN and infinities, no obligations) and
// bools,
// tuples of them (one symbol per element) and lists (an algebraic datatype per
// element type), arithmetic and comparison, `if` (also as a value, in an
// operand, a binding, an argument or a `match` arm, which may be a block),
// `len` of a list (a recursive function over the datatype, assumed to lie
// between 0 and 2^62, since no list of more elements fits in memory), `map`,
// `filter` and `fold` over a list (see builtins.go), `match`
// over literals, ranges,
// lists and tuples, tuple bindings, and calls to other pure functions — which
// are not expanded but replaced by their contracts: the callee's `requires`
// becomes something to prove at the call, and its `ensures` something to
// assume of what it returns, which is an uninterpreted function of the callee
// applied to the arguments, so two calls with equal arguments are the same
// value. A function may call itself on the
// rest a list pattern took off one of its parameters: that call is replaced by
// its own contract too, which is a proof by induction on the length of the
// list. A dict is an array of the solver's (see dict.go). Anything else (other
// recursion, floats, the size of a dict) is reported as out of scope, with the
// reason, and no script is produced.
//
// A counterexample that rests on the contract of a callee may not be a real
// one, since the solver was given what the callee promises and not what it
// does. Run confirms it by asking again with the parameters fixed to the values
// found and the callees' bodies in place of their contracts (see confirm.go):
// satisfiable is a counterexample, anything else leaves it unknown.
//
// An obligation assumes the divisors of the function's own met before it on its
// path are not zero, since a run that divided by zero stopped there.
package verify

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"math/big"
	"slices"
	"strings"

	"github.com/135yshr/whisker/pkg/ast"
	"github.com/135yshr/whisker/pkg/checker"
	"github.com/135yshr/whisker/pkg/goreader"
	"github.com/135yshr/whisker/pkg/token"
	"github.com/135yshr/whisker/pkg/types"
)

// Verification is everything there is to ask a solver about one function.
type Verification struct {
	// Func is the function's name.
	Func string
	// Params are its parameters, which a counterexample assigns. A tuple
	// parameter is one Param per element, each with the parameter's name and
	// the element's Path.
	Params []Param
	// Calls names the functions whose contracts stand in for their bodies, in
	// the order they are first called. The proof rests on them: the function is
	// proved only if they are proved too, and a counterexample that uses what
	// they promise may not be a real one. The function's own contract, which
	// stands in for a call of itself on the rest of a list, is not one of them:
	// it is what is being proved.
	Calls []string
	// Group names the other functions of a group of mutually recursive ones
	// proved together (see TranslateGroup) that this function calls. Their
	// contracts stand in for the calls, as the function's own does for a
	// self-call, so the function is proved only if the whole group is; they
	// are not in Calls, which are the functions proved on their own.
	Group []string
	// Obligations are the questions, each a complete SMT-LIB script. The
	// function's contract holds when every one of them is unsatisfiable.
	Obligations []Obligation
	// ReadsGo names the Go functions the proof expanded (see gocall.go), each
	// with where it is, `calc.Add (calc/calc.go:3)`, in the order met. The
	// proof rests on what they do, not on a contract.
	ReadsGo []string
	// GoFuncs are the functions ReadsGo names, as they were read: verify
	// compares each with Go compiled (see DiffGo).
	GoFuncs []*goreader.Func

	// What it takes to translate the function again with its callees expanded:
	// a counterexample that rests on the contracts of Calls is confirmed by
	// asking again with the input found fixed.
	prog *ast.Program
	info *checker.TypeInfo
	fn   *ast.FuncStmt
	// dictKeys are the keys the function reads or writes a dict under, as terms.
	dictKeys []string
	// bytesArgs are the strings toBytes is taken of, as terms (see bytesAgree).
	bytesArgs []string
	// bytesLoose is set when toBytes is taken in a function given to map,
	// filter or fold, of what it is given: a model's bytes of those are not
	// checked, so no model of the script is a counterexample.
	bytesLoose bool
}

// Param is a parameter, or one element of a tuple parameter, and its SMT-LIB
// sort.
type Param struct {
	Name   string // as written in the program
	Sym    string // as written in the script
	Sort   string
	Bits   int  // the width of a bit vector; 0 for a bool or a list
	Signed bool // whether a bit vector is read as a signed number
	Float  bool // whether the value is a Float, an IEEE 754 binary64
	Rune   bool // whether the value is a Rune, a code point written 'a'
	// Path is where the element sits in a tuple parameter, outermost first,
	// and nil for a parameter that is not a tuple.
	Path []int
	// Elem says how to read an element of a list, and is nil for anything
	// that is not a list.
	Elem *Param
	// Fields says how to read each element of a tuple that is an element of
	// a list, and is nil for anything that is not such a tuple.
	Fields []Param
	// Data says how to read a struct or a sum type, and is nil for anything
	// else.
	Data *DataParam
	// Dict says how to read a Dict, and is nil for anything else.
	Dict *DictParam
}

// Obligation is one thing to prove.
type Obligation struct {
	// Kind is "ensures", "divisor", "index", "overflow" or "call"; or, in a
	// Go function that is expanded, "shift", "panic", or "argument" for a
	// Whisker number handed to a narrower Go parameter.
	Kind string
	// Description says what is to be proved, in the program's own terms.
	Description string
	// Script asks whether the obligation can be broken; `unsat` proves it.
	Script string

	// head is the script up to its goal, and goal what it asks for: Script is
	// the two put together. Confirming a counterexample adds assertions between.
	head, goal string
	// traces are the returns of expanded Go functions the obligation may run
	// through, which a counterexample names when it does.
	traces []goTrace
}

// Unsupported is the answer for a function this package does not translate.
type Unsupported struct {
	Func   string
	Reason string
}

func (u *Unsupported) Error() string {
	return fmt.Sprintf("error: cannot verify %s: %s", u.Func, u.Reason)
}

// sort is the SMT-LIB sort of a value: Bool, a bit vector of some width that is
// read as signed or unsigned, a list of some sort, or a tuple, which has no
// sort of its own and is its elements.
type sort struct {
	isBool  bool
	isFloat bool // a Float: (_ FloatingPoint 11 53), which has no bits of its own here
	isStr   bool // a String
	isRune  bool // a Rune: a signed 32-bit vector, any int32 as Go's rune is
	bits    int
	signed  bool
	elem    *sort     // the element of a list
	elems   []sort    // the elements of a tuple
	data    *dataSort // a struct or a sum type (see adt.go)
	// dict is, for a Dict, the sort a key maps to: the Option of the value
	// (see dict.go).
	dict *sort
}

var boolSort = sort{isBool: true}

// runeSort is a Rune: 32 bits, signed, with no more known of it than that. A
// rune from Go may be -1 or a surrogate, so a Rune is not assumed to be a code
// point; a proof that needs one says so in a requires.
var runeSort = sort{isRune: true, bits: 32, signed: true}
var stringSort = sort{isStr: true}

func (s sort) isList() bool  { return s.elem != nil }
func (s sort) isTuple() bool { return s.elems != nil }
func (s sort) isDict() bool  { return s.dict != nil }

// scalar reports whether the sort is a bool, a string or a bit vector.
func (s sort) scalar() bool { return !s.isList() && !s.isTuple() && s.data == nil && !s.isDict() }

// isInt reports whether the sort is an integer, signed or unsigned: a bit
// vector, the only sort a lower bound and a decreasing measure are said of.
func (s sort) isInt() bool { return s.scalar() && !s.isBool && !s.isStr && !s.isFloat && !s.isRune }

// hasDict reports whether the sort is a dict, or a tuple that holds one.
func (s sort) hasDict() bool {
	if s.isDict() {
		return true
	}
	for _, e := range s.elems {
		if e.hasDict() {
			return true
		}
	}
	return false
}

func (s sort) equal(o sort) bool {
	if s.isBool != o.isBool || s.isFloat != o.isFloat || s.isStr != o.isStr || s.isRune != o.isRune || s.bits != o.bits || s.signed != o.signed || s.isList() != o.isList() || len(s.elems) != len(o.elems) || s.isTuple() != o.isTuple() || !s.data.equal(o.data) || s.isDict() != o.isDict() {
		return false
	}
	if s.isDict() && !s.dict.equal(*o.dict) {
		return false
	}
	if s.isList() && !s.elem.equal(*o.elem) {
		return false
	}
	for i := range s.elems {
		if !s.elems[i].equal(o.elems[i]) {
			return false
		}
	}
	return true
}

// hasDict reports whether a dict is anywhere in the sort: a list holding one
// would compare dicts, which the program cannot.
func hasDict(s sort) bool {
	switch {
	case s.isDict():
		return true
	case s.isList():
		return hasDict(*s.elem)
	}
	return slices.ContainsFunc(s.elems, hasDict)
}

// hasFloat reports whether a Float is anywhere in the sort, which the solver's =
// would compare as bit patterns.
func hasFloat(s sort) bool {
	switch {
	case s.isFloat:
		return true
	case s.isList():
		return hasFloat(*s.elem)
	}
	return slices.ContainsFunc(s.elems, hasFloat)
}

// smt writes the sort of a value that is not a tuple.
func (s sort) smt() string {
	switch {
	case s.isBool:
		return "Bool"
	case s.isFloat:
		return "(_ FloatingPoint 11 53)"
	case s.isStr:
		return "String"
	case s.isList(), s.isTuple():
		return s.tag()
	case s.data != nil:
		return s.data.name
	case s.isDict():
		return "(Array String " + s.dict.smt() + ")"
	}
	return fmt.Sprintf("(_ BitVec %d)", s.bits)
}

// tag is the sort as part of a symbol: the name of the datatype of a list of
// it is List_ and its tag.
func (s sort) tag() string {
	switch {
	case s.isBool:
		return "Bool"
	case s.isFloat:
		return "fp64"
	case s.isStr:
		return "String"
	case s.isList():
		return "List_" + s.elem.tag()
	case s.isTuple():
		// The count first makes the tag unambiguous when tuples nest.
		tags := make([]string, len(s.elems))
		for i, e := range s.elems {
			tags[i] = e.tag()
		}
		return fmt.Sprintf("Tup%d_%s", len(s.elems), strings.Join(tags, "_"))
	case s.data != nil:
		return s.data.name
	case s.isDict():
		return "Dict_" + s.dict.tag()
	}
	return fmt.Sprintf("bv%d", s.bits)
}

// same is tag with the signedness of each bit vector, at any depth: two sorts
// with the same tag are one sort in the script, and two with the same same
// are also read alike.
func (s sort) same() string {
	switch {
	case s.isBool, s.isFloat, s.isStr:
		return s.tag()
	case s.isList():
		return "List_" + s.elem.same()
	case s.isTuple():
		tags := make([]string, len(s.elems))
		for i, e := range s.elems {
			tags[i] = e.same()
		}
		return fmt.Sprintf("Tup%d_%s", len(s.elems), strings.Join(tags, "_"))
	case s.data != nil:
		return s.data.same
	case s.isDict():
		return "Dict_" + s.dict.same()
	}
	if s.isRune {
		return "Rune"
	}
	if s.signed {
		return fmt.Sprintf("i%d", s.bits)
	}
	return fmt.Sprintf("u%d", s.bits)
}

func sortOf(t types.Type) (s sort, reason string) {
	return sortIn(t)
}

// sortIn is sortOf, naming a type in a reason the way Whisker writes it.
func sortIn(t types.Type) (s sort, reason string) {
	return sortPath(nil, t, nil)
}

// sortPath is sortIn, given the datatypes being read, so that a type that
// contains itself is refused and not read for ever. With the checker's types
// (info), a struct or a sum type is read as it is declared: a field names a
// type declared later by what the checker held of it then, which may be empty.
func sortPath(info *checker.TypeInfo, t types.Type, path []string) (s sort, reason string) {
	return newSortReader(info).of(t, path)
}

// sortReader reads the sorts of types. It builds a struct or a sum type once
// for its name and type arguments and gives the same sort for it after that,
// so a type that names another twice (Pair{left T, right T}) does not build T
// twice, and a chain of such types is read in time and memory linear in its
// length, not exponential.
type sortReader struct {
	info  *checker.TypeInfo
	built map[string]sort
}

func newSortReader(info *checker.TypeInfo) *sortReader {
	return &sortReader{info: info, built: map[string]sort{}}
}

// of is sortPath with the reader's checker types and the datatypes it built
// already.
func (r *sortReader) of(t types.Type, path []string) (s sort, reason string) {
	switch t := types.Unwrap(t).(type) {
	case types.IntType:
		return sort{bits: 64, signed: true}, ""
	case types.UIntType:
		return sort{bits: 64}, ""
	case types.RuneType:
		return runeSort, ""
	case types.BoolType:
		return boolSort, ""
	case types.FloatType:
		return sort{isFloat: true}, ""
	case types.StringType:
		return stringSort, ""
	case nil:
		return sort{}, "a type is unknown"
	case types.ListType:
		el, why := r.of(t.Elem, path)
		if why != "" {
			return sort{}, "a list whose elements are not supported: " + why
		}
		if hasDict(el) {
			return sort{}, fmt.Sprintf("the type %s is not supported: a list of dicts (%s) is not something a contract can say yet", spellType(t), spellType(t.Elem))
		}
		if hasFloat(el) {
			// The solver's = on a list compares its elements as bit patterns,
			// where a program's == on a NaN is false.
			return sort{}, fmt.Sprintf("the type %s is not supported: a list of Floats is not something a contract can say yet", spellType(t))
		}
		return sort{elem: &el}, ""
	case types.TupleType:
		elems := make([]sort, len(t.Elems))
		for i, et := range t.Elems {
			el, why := r.of(et, path)
			if why != "" {
				return sort{}, fmt.Sprintf("a tuple %s whose elements are not supported: %s", spellType(t), why)
			}
			elems[i] = el
		}
		return sort{elems: elems}, ""
	case types.StructType, types.SumType:
		return r.data(t, path)
	case types.MapType:
		return r.dict(t, path)
	default:
		return sort{}, fmt.Sprintf("the type %s is not supported (only integers, unsigned integers, runes, floats, bools, strings, lists, tuples, structs, sum types and dicts of them are)", spellType(t))
	}
}

// spellType writes t the way Whisker does: Dict[Int] for what the types
// package holds as Dict[int], a declared type under its own name.
func spellType(t types.Type) string {
	return types.Spell(t)
}

// val is a translated value: a term, or for a tuple its elements.
type val struct {
	term  string
	sort  sort
	elems []val
	// param names the parameter the value is, when it is one.
	param string
	// suffixOf names the parameter this list is a strict suffix of: the rest
	// a list pattern took at least one element off it. A call of the function
	// itself on such a list is on a shorter one.
	suffixOf string
	// fn is set when the value is a function, not a term: see fnVal.
	fn *fnVal
}

// fnVal is a function used as a value, which is known where it is applied: a
// lambda with the scope it was written in, a named pure function, or a
// parameter of the function being verified that is of a function type.
// A function value has no term of its own, so it reaches only a binding, an
// alias and a call (applyFn); every other use of one is refused.
type fnVal struct {
	// lam is the lambda and env the scope it was written in: what its body
	// reads of the locals and parameters around it is the value they had there.
	lam *ast.LambdaExpr
	env scope
	// named is a top-level pure function, applied by its contract as a call is.
	named *ast.FuncStmt
	// uf is the symbol of a function-typed parameter, declared as an
	// uninterpreted function of params to ret: it is pure, so the same
	// arguments give the same result, and nothing else is known of it.
	uf     string
	params []sort
	ret    sort
}

// resultKey is where a scope keeps the returned value, under a name no program
// can write, so a binding the program calls result is never taken for it.
const resultKey = "\x00result"

type scope map[string]val

func (s scope) with(name string, v val) scope {
	out := make(scope, len(s)+1)
	maps.Copy(out, s)
	out[name] = v
	return out
}

// binding is a name a pattern binds and the value it stands for.
type binding struct {
	name string
	v    val
}

func (s scope) withAll(bs []binding) scope {
	out := make(scope, len(s)+len(bs))
	maps.Copy(out, s)
	for _, b := range bs {
		out[b.name] = b.v
	}
	return out
}

// pending is an obligation whose script is written once the whole function has
// been translated.
type pending struct {
	kind, desc string
	// goal is what makes the obligation fail: the script asks for it to hold.
	goal string
	// assume is how many of the function's requires clauses the obligation may
	// assume; -1 is all of them.
	assume int
	// reached is how many of the translator's reached facts hold where the
	// obligation is met: the divisors of the function's own met before it, and
	// when callees are expanded, what they require and ensure.
	reached int
}

func assumed(reqs []string, n int) []string {
	if n < 0 || n > len(reqs) {
		return reqs
	}
	return reqs[:n]
}

type translator struct {
	prog map[string]*ast.FuncStmt
	// consts are the program's top-level bindings, by name; a name bound twice
	// is not a constant. constVals holds the ones read so far (a read that
	// failed is kept as the nil it was), and reading marks the ones being read.
	consts    map[string]*ast.VarStmt
	constVals map[string]*val
	reading   map[string]bool
	info      *checker.TypeInfo
	// sorts reads the sorts of the program's types, each datatype once.
	sorts *sortReader
	fn    *ast.FuncStmt
	decls []string
	defs  []string
	// defRecs are the defs in the order made, as a name, sort and term, so
	// that those made while a lambda body was read can be written into a
	// function of its parameters (see builtins.go).
	defRecs []defRec
	// datatypes are the declarations of the list datatypes the script uses,
	// each after the ones it is built from; declared holds their names.
	datatypes []string
	declared  map[string]bool
	// funs are the recursive functions the script defines over the datatypes,
	// the length of a list, each after the datatype it reads.
	funs []string
	// assumptions are what the contracts of the functions called say of what
	// they returned.
	assumptions []string
	pendings    []pending
	// used holds every symbol the script has declared or defined, so that a
	// parameter called x_1 and a local called x do not both become x_1.
	used map[string]bool
	// active holds the callees whose contracts are being read, to refuse a
	// contract that comes back to itself.
	active      map[string]bool
	assume      int               // how many requires clauses may be assumed: all but -1 means that many
	pc          string            // the path condition at the point being translated
	usesStrings bool              // the script uses the theory of strings, which QF_BV does not have
	concats     map[string][2]val // the two parts of each concatenation translated, by its term (see stringLength)
	bytesArgs   []string          // the strings toBytes is taken of, as terms
	bytesTaken  int               // how many times toBytes of a string not written out is translated
	bytesLoose  bool              // toBytes is taken in a function given to map, filter or fold (see Verification.bytesLoose)
	dictKeys    []string          // the keys the script reads or writes a dict under (see finiteTemplate)
	inContract  bool              // a callee's clause is being translated: it adds no obligations
	names       map[string]int
	applied     map[string]string // the uninterpreted function of each callee result, by base
	retSort     sort
	usesFloat   bool // a Float literal is in the script, which then needs a logic with floats
	calls       []string
	// expand makes a call of another function stand for its body, not its
	// contract; see confirm.go. depth is how many callee bodies are open, and
	// reached holds what has to be true for a run to get as far as the point
	// being translated: the divisors of the function's own that are not zero,
	// and, when callees are expanded, their requires and ensures and the
	// divisors in them, each under the path condition it was met on. A run that
	// divides by zero stops there, so what is met later assumes it did not.
	expand  bool
	depth   int
	reached []string
	// ufs is set when a function-typed parameter was declared, which takes a
	// logic with uninterpreted functions.
	ufs bool
	// lamDepth is how many lambda bodies are open, to refuse one that applies
	// itself.
	lamDepth int
	// unfold is how many times a callee that calls itself is opened inside
	// itself when callees are expanded (0 allows none); bodies counts the
	// bodies open of each callee, and opened every body opened so far, which
	// maxOpened caps so that a callee that calls itself twice cannot grow
	// without end.
	unfold, opened int
	bodies         map[string]int

	// params are the function's own parameters as translated, by position.
	params []val
	// measure is the integer parameter the function's self-calls decrease, once
	// the first one chose it (-1 before); listRec is set once a self-call on the
	// rest of a list was accepted. A function recurses on one kind of measure
	// only: two measures that each decrease on their own calls do not make the
	// pair terminate.
	measure int
	listRec bool

	// group holds the names of the functions proved together with fn, fn
	// included, when it is one of a group of mutually recursive functions; a
	// call of any of them, in the body, must decrease the measure, which is
	// then the parameter at position measure of every one of them. groupCalls
	// lists the other members called; inBody is set while the body is read.
	group      map[string]bool
	groupCalls []string
	inBody     bool

	// goReads names the Go functions expanded (see gocall.go), and goTraces
	// the returns of them met in the function's own body.
	goReads  []string
	goFuncs  []*goreader.Func
	goTraces []goTrace
	// goExpanded counts the Go calls expanded, which maxGoExpanded caps.
	goExpanded int
}

// dictWord names a dict in a reason: Whisker's Dict.
func (t *translator) dictWord() string {
	return "a Dict"
}

// guard says that term holds wherever the path condition does.
func (t *translator) guard(term string) string {
	if t.pc == "true" {
		return term
	}
	return fmt.Sprintf("(=> %s %s)", t.pc, term)
}

// Translate writes the verification conditions of fn, a function of prog that
// the checker has accepted. It returns an *Unsupported for a function outside
// what is translated.
func Translate(prog *ast.Program, info *checker.TypeInfo, fn *ast.FuncStmt) (*Verification, error) {
	return translateFunc(prog, info, fn, false, nil, -1)
}

// TranslateGroup translates the functions of a group of mutually recursive ones
// (a strongly connected component of the call graph), to be proved together by
// induction on a measure they share: the parameter at one position, an integer
// with a lower bound in each member's requires, or a list. A call of any member
// from the body of a member is replaced by the callee's contract, as a call of
// itself is, and has an obligation that the argument at that position falls
// (an integer decreases and stays at or above the caller's bound; a list is the
// rest a list pattern took an element off). The group is proved only when every
// obligation of every member is; the caller must see to that. It returns an
// *Unsupported when no position works for all the members.
func TranslateGroup(prog *ast.Program, info *checker.TypeInfo, fns []*ast.FuncStmt) ([]*Verification, error) {
	if len(fns) == 0 {
		return nil, nil
	}
	names := map[string]bool{}
	for _, fn := range fns {
		names[fn.Name] = true
	}
	var firstErr error
	for pos := 0; pos < len(fns[0].Params); pos++ {
		var out []*Verification
		var failed error
		for _, fn := range fns {
			v, err := translateFunc(prog, info, fn, false, names, pos)
			if err != nil {
				failed = err
				break
			}
			out = append(out, v)
		}
		if failed == nil {
			return out, nil
		}
		if firstErr == nil {
			firstErr = failed
		}
	}
	if firstErr == nil {
		firstErr = &Unsupported{Func: fns[0].Name, Reason: "the functions that call each other have no parameter to recurse on"}
	}
	return nil, firstErr
}

// translateFunc is Translate, optionally with every call of another function
// replaced by that function's body.
func translateFunc(prog *ast.Program, info *checker.TypeInfo, fn *ast.FuncStmt, expand bool, group map[string]bool, measure int) (*Verification, error) {
	return translateUnfolding(prog, info, fn, expand, 0, group, measure)
}

// translateUnfolding is translateFunc with a recursive callee opened inside
// itself unfold times when callees are expanded.
func translateUnfolding(prog *ast.Program, info *checker.TypeInfo, fn *ast.FuncStmt, expand bool, unfold int, group map[string]bool, measure int) (*Verification, error) {
	t := &translator{
		unfold:    unfold,
		bodies:    map[string]int{},
		measure:   measure,
		group:     group,
		expand:    expand,
		prog:      map[string]*ast.FuncStmt{},
		consts:    map[string]*ast.VarStmt{},
		constVals: map[string]*val{},
		reading:   map[string]bool{},
		info:      info,
		sorts:     newSortReader(info),
		fn:        fn,
		pc:        "true",
		assume:    -1,
		names:     map[string]int{},
		applied:   map[string]string{},
		used:      map[string]bool{"result": true},
		active:    map[string]bool{},
		declared:  map[string]bool{},
	}
	for _, s := range prog.Stmts {
		switch s := s.(type) {
		case *ast.FuncStmt:
			t.prog[s.Name] = s
		case *ast.VarStmt:
			if _, dup := t.consts[s.Name]; dup {
				t.consts[s.Name] = nil
			} else {
				t.consts[s.Name] = s
			}
		}
	}
	v, err := t.translate()
	if err != nil {
		if u, ok := err.(*unsupported); ok {
			return nil, &Unsupported{Func: fn.Name, Reason: u.reason}
		}
		return nil, err
	}
	v.prog, v.info, v.fn = prog, info, fn
	return v, nil
}

type unsupported struct{ reason string }

func (u *unsupported) Error() string { return u.reason }

func unsup(format string, args ...any) error {
	return &unsupported{reason: fmt.Sprintf(format, args...)}
}

var reserved = map[string]bool{
	"and": true, "or": true, "not": true, "ite": true, "true": true, "false": true,
	"distinct": true, "let": true, "assert": true, "check-sat": true, "xor": true,
	"bvadd": true, "bvsub": true, "bvmul": true, "bvneg": true, "forall": true, "exists": true,
}

func sym(name string) string {
	if reserved[name] || strings.HasPrefix(name, "bv") || strings.HasPrefix(name, "_") {
		return "v_" + name
	}
	return name
}

// fresh makes a symbol of the given base that nothing else in the script has.
func (t *translator) fresh(base string) string {
	for {
		t.names[base]++
		name := fmt.Sprintf("%s_%d", sym(base), t.names[base])
		if !t.used[name] {
			t.used[name] = true
			return name
		}
	}
}

// sortOf answers the sort of a type, and declares the datatype of every list
// in it.
func (t *translator) sortOf(ty types.Type) (s sort, reason string) {
	s, why := t.sorts.of(ty, nil)
	if why == "" {
		t.need(s)
	}
	return s, why
}

// need declares the datatypes a sort is built from, each once and after the
// ones it is built from.
func (t *translator) need(s sort) {
	switch {
	case s.isList():
		t.needHeld(*s.elem)
		n := s.smt()
		if t.declared[n] {
			return
		}
		t.declared[n] = true
		t.datatypes = append(t.datatypes, fmt.Sprintf(
			"(declare-datatypes ((%s 0)) (((nil_%s) (cons_%s (hd_%s %s) (tl_%s %s)))))",
			n, n, n, n, s.elem.smt(), n, n))
	case s.isTuple():
		for _, e := range s.elems {
			t.need(e)
		}
	case s.data != nil:
		t.needData(s)
	case s.isDict():
		t.usesStrings = true
		t.need(*s.dict)
	}
}

// needHeld is need for a sort that is held in a datatype: a tuple that is the
// element of a list is a datatype of its own, one field per element.
func (t *translator) needHeld(s sort) {
	if !s.isTuple() {
		t.need(s)
		return
	}
	for _, e := range s.elems {
		t.needHeld(e)
	}
	n := s.smt()
	if t.declared[n] {
		return
	}
	t.declared[n] = true
	fields := make([]string, len(s.elems))
	for i, e := range s.elems {
		fields[i] = fmt.Sprintf("(f%d_%s %s)", i, n, e.smt())
	}
	t.datatypes = append(t.datatypes, fmt.Sprintf(
		"(declare-datatypes ((%s 0)) (((mk_%s %s))))", n, n, strings.Join(fields, " ")))
}

// held reads a term of a datatype's element as a value: a tuple is the fields
// of the term, one value each.
func held(s sort, term string) val {
	if !s.isTuple() {
		return val{term: term, sort: s}
	}
	out := val{sort: s, elems: make([]val, len(s.elems))}
	for i, e := range s.elems {
		out.elems[i] = held(e, fmt.Sprintf("(f%d_%s %s)", i, s.smt(), term))
	}
	return out
}

// holding is held's opposite: the term a datatype is given for a value, a tuple
// put together from its elements.
func holding(v val) string {
	if !v.sort.isTuple() {
		return v.term
	}
	parts := make([]string, len(v.elems))
	for i, e := range v.elems {
		parts[i] = holding(e)
	}
	return fmt.Sprintf("(mk_%s %s)", v.sort.smt(), strings.Join(parts, " "))
}

// List terms: the empty list, the tests of which constructor built a list, and
// what a cons holds.
func nilOf(s sort) string            { return "nil_" + s.smt() }
func isNil(s sort, l string) string  { return fmt.Sprintf("((_ is nil_%s) %s)", s.smt(), l) }
func isCons(s sort, l string) string { return fmt.Sprintf("((_ is cons_%s) %s)", s.smt(), l) }
func hd(s sort, l string) string     { return fmt.Sprintf("(hd_%s %s)", s.smt(), l) }
func tl(s sort, l string) string     { return fmt.Sprintf("(tl_%s %s)", s.smt(), l) }

// declare declares a constant of the sort, a constant per element for a tuple,
// under fresh symbols made from base.
func (t *translator) declare(base string, s sort) val {
	if s.isTuple() {
		out := val{sort: s, elems: make([]val, len(s.elems))}
		for i, e := range s.elems {
			out.elems[i] = t.declare(fmt.Sprintf("%s.%d", base, i), e)
		}
		return out
	}
	name := t.fresh(base)
	t.decls = append(t.decls, fmt.Sprintf("(declare-const %s %s)", name, s.smt()))
	return val{term: name, sort: s}
}

// define names a value under fresh symbols made from base, a symbol per element
// for a tuple.
func (t *translator) define(base string, v val) val {
	if v.sort.isTuple() {
		out := val{sort: v.sort, elems: make([]val, len(v.elems))}
		for i, e := range v.elems {
			out.elems[i] = t.define(fmt.Sprintf("%s.%d", base, i), e)
		}
		return out
	}
	name := t.fresh(base)
	t.defs = append(t.defs, fmt.Sprintf("(define-fun %s () %s %s)", name, v.sort.smt(), v.term))
	t.defRecs = append(t.defRecs, defRec{name: name, sort: v.sort.smt(), term: v.term})
	return val{term: name, sort: v.sort}
}

// defineAs defines a value under the symbol given, or for a tuple under the
// symbol and the path to each element.
func (t *translator) defineAs(name string, v val) val {
	if v.sort.isTuple() {
		out := val{sort: v.sort, elems: make([]val, len(v.elems))}
		for i, e := range v.elems {
			out.elems[i] = t.defineAs(fmt.Sprintf("%s.%d", name, i), e)
		}
		return out
	}
	t.used[name] = true
	t.defs = append(t.defs, fmt.Sprintf("(define-fun %s () %s %s)", name, v.sort.smt(), v.term))
	t.defRecs = append(t.defRecs, defRec{name: name, sort: v.sort.smt(), term: v.term})
	return val{term: name, sort: v.sort}
}

// ite chooses between two values of one sort, element by element for a tuple.
func ite(cond string, a, b val) val {
	if a.sort.isTuple() {
		out := val{sort: a.sort, elems: make([]val, len(a.elems))}
		for i := range a.elems {
			out.elems[i] = ite(cond, a.elems[i], b.elems[i])
		}
		return out
	}
	return val{term: fmt.Sprintf("(ite %s %s %s)", cond, a.term, b.term), sort: a.sort}
}

// eq says that two values of one sort are equal: for a tuple, that every
// element is.
func eq(a, b val) string {
	if a.sort.isTuple() {
		parts := make([]string, len(a.elems))
		for i := range a.elems {
			parts[i] = eq(a.elems[i], b.elems[i])
		}
		return and(parts...)
	}
	if a.sort.isFloat {
		// IEEE equality, as a program's ==: NaN is not equal to itself, and
		// -0.0 is equal to 0.0.
		return fmt.Sprintf("(fp.eq %s %s)", a.term, b.term)
	}
	return fmt.Sprintf("(= %s %s)", a.term, b.term)
}

func (t *translator) translate() (*Verification, error) {
	fn := t.fn
	if fn.Effect {
		return nil, unsup("it has side effects, so it is not a pure function")
	}
	if len(fn.TypeParams) > 0 {
		return nil, unsup("it is generic, and a proof is about one type at a time")
	}
	ft, ok := t.info.FuncTypes[fn.Name]
	if !ok {
		return nil, unsup("its type is unknown")
	}
	ret, why := t.sortOf(ft.Return)
	if why != "" {
		return nil, unsup("its result: %s", why)
	}
	t.retSort = ret

	v := &Verification{Func: fn.Name}
	defer func() {
		v.Calls, v.Group, v.dictKeys, v.ReadsGo, v.GoFuncs = t.calls, t.groupCalls, t.dictKeys, t.goReads, t.goFuncs
		v.bytesArgs, v.bytesLoose = t.bytesArgs, t.bytesLoose
	}()
	env := scope{}
	for i, p := range fn.Params {
		if fty, ok := types.Unwrap(ft.Params[i]).(types.FuncType); ok {
			fv, err := t.declareFn(p.Name, fty)
			if err != nil {
				return nil, err
			}
			env[p.Name] = val{fn: fv}
			t.params = append(t.params, val{})
			continue
		}
		s, why := t.sortOf(ft.Params[i])
		if why != "" {
			return nil, unsup("parameter %s: %s", p.Name, why)
		}
		// A parameter is given a symbol nothing else has, the returned
		// value's `result` included; its own name stays in Param.Name.
		name := sym(p.Name)
		if t.used[name] {
			name = t.fresh(p.Name)
		}
		pv := t.param(p.Name, name, s, nil, &v.Params)
		pv.param = p.Name
		env[p.Name] = pv
		t.params = append(t.params, pv)
	}

	// The clauses are read first, in the scope of the parameters alone.
	// A division in a clause is as much a failure at run time as one in the
	// body, so it is an obligation too. A requires clause is evaluated before
	// the ones after it, so only the ones before it may be assumed for it.
	var requires []val
	for i, e := range fn.Requires {
		t.assume = i
		r, err := t.expr(e, env, &boolSort)
		if err != nil {
			return nil, err
		}
		requires = append(requires, r)
	}
	t.assume = -1

	t.inBody = true
	body, err := t.block(fn.Body, env, nil)
	t.inBody = false
	if err != nil {
		return nil, err
	}
	result := t.defineAs("result", body)

	envR := env.with(resultKey, result)
	type clause struct {
		desc string
		term string
	}
	var ensures []clause
	for _, e := range fn.Ensures {
		r, err := t.expr(e, envR, &boolSort)
		if err != nil {
			return nil, err
		}
		ensures = append(ensures, clause{"ensures " + ast.ExprString(e), r.term})
	}

	reqTerms := make([]string, len(requires))
	for i, r := range requires {
		reqTerms[i] = r.term
	}
	for _, c := range ensures {
		goal := fmt.Sprintf("(not %s)", c.term)
		head := t.head(fn.Name, c.desc, reqTerms, t.reached)
		v.Obligations = append(v.Obligations, Obligation{
			Kind: "ensures", Description: c.desc,
			Script: finish(head, goal), head: head, goal: goal,
			traces: t.goTraces,
		})
	}
	for i, p := range t.pendings {
		head := t.head(fn.Name, p.desc, assumed(reqTerms, p.assume), t.reached[:p.reached])
		var traces []goTrace
		for _, tr := range t.goTraces {
			if tr.after <= i {
				traces = append(traces, tr)
			}
		}
		v.Obligations = append(v.Obligations, Obligation{
			Kind: p.kind, Description: p.desc,
			Script: finish(head, p.goal), head: head, goal: p.goal,
			traces: traces,
		})
	}
	return v, nil
}

// param declares a parameter, or an element of a tuple parameter at path, as
// the symbol name, and records how a counterexample reads it.
func (t *translator) param(progName, name string, s sort, path []int, params *[]Param) val {
	if s.isTuple() {
		out := val{sort: s, elems: make([]val, len(s.elems))}
		for i, e := range s.elems {
			out.elems[i] = t.param(progName, fmt.Sprintf("%s.%d", name, i), e, append(slices.Clone(path), i), params)
		}
		return out
	}
	t.used[name] = true
	t.decls = append(t.decls, fmt.Sprintf("(declare-const %s %s)", name, s.smt()))
	p := readAs(s)
	p.Name, p.Sym, p.Path = progName, name, path
	*params = append(*params, p)
	return val{term: name, sort: s}
}

// readAs says how a counterexample reads a value of the sort.
func readAs(s sort) Param { return paramReader{}.as(s) }

// paramReader reads each datatype once: a type that names another more than
// once, and so on down a chain, shares one DataParam per type instead of
// building it again at every field.
type paramReader map[*dataSort]*DataParam

func (r paramReader) as(s sort) Param {
	p := Param{Sort: s.smt(), Bits: s.bits, Signed: s.signed, Float: s.isFloat, Rune: s.isRune}
	if s.isBool || s.isStr {
		p.Bits = 0
	}
	if s.isList() {
		el := r.as(*s.elem)
		p.Elem = &el
	}
	if s.isTuple() {
		for _, e := range s.elems {
			p.Fields = append(p.Fields, r.as(e))
		}
	}
	if s.data != nil {
		p.Bits, p.Data = 0, r.data(s)
	}
	if s.isDict() {
		p.Bits, p.Dict = 0, r.dict(s)
	}
	return p
}

// head writes an obligation up to its goal: the declarations and definitions,
// the function's requires clauses, what its callees promise as assumptions, and
// what has to be true for a run to reach the point: the divisors met before it
// are not zero, and, with callees expanded, what they require and ensure.
func (t *translator) head(fn, desc string, requires, reached []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "; %s: %s\n", fn, desc)
	if t.hasStrings() {
		// A string is a sequence of bytes: with the 8-bit alphabet each
		// character the solver has is one (see strings.go). It is set before
		// anything else.
		b.WriteString("(set-option :encoding ascii)\n")
	}
	switch {
	case len(t.datatypes) > 0 || t.hasStrings() || t.usesFloat || strings.Contains(strings.Join(t.decls, "\n"), "FloatingPoint"):
		// Bit vectors with datatypes, strings or floats are in no logic
		// narrower than ALL.
		b.WriteString("(set-logic ALL)\n")
	case len(t.applied) > 0 || t.ufs:
		// A callee, or a parameter that is a function, is an uninterpreted
		// function of its arguments.
		b.WriteString("(set-logic QF_UFBV)\n")
	default:
		b.WriteString("(set-logic QF_BV)\n")
	}
	for _, d := range t.datatypes {
		b.WriteString(d + "\n")
	}
	for _, d := range t.funs {
		b.WriteString(d + "\n")
	}
	for _, d := range t.decls {
		b.WriteString(d + "\n")
	}
	for _, d := range t.defs {
		b.WriteString(d + "\n")
	}
	for _, r := range requires {
		fmt.Fprintf(&b, "(assert %s)\n", r)
	}
	for _, a := range t.assumptions {
		fmt.Fprintf(&b, "(assert %s)\n", a)
	}
	for _, a := range reached {
		fmt.Fprintf(&b, "(assert %s)\n", a)
	}
	return b.String()
}

// finish puts the goal whose satisfiability would break the obligation at the
// end of its head.
func finish(head, goal string) string {
	return head + fmt.Sprintf("(assert %s)\n(check-sat)\n", goal)
}

func and(terms ...string) string {
	var kept []string
	for _, x := range terms {
		if x != "true" {
			kept = append(kept, x)
		}
	}
	switch len(kept) {
	case 0:
		return "true"
	case 1:
		return kept[0]
	}
	return "(and " + strings.Join(kept, " ") + ")"
}

// block translates a run of statements to the value it returns, as one term.
// An `if` becomes an `ite` over its two branches, so that every path is one
// expression.
//
// A statement list that runs out falls through to tail, the value of whatever
// comes after it; with no tail, running out is an error. A path ends in its
// return, so an `if` that returns is the last statement of its block and
// nothing follows it.
func (t *translator) block(stmts []ast.Stmt, env scope, tail *val) (val, error) {
	for _, stmt := range stmts {
		switch s := stmt.(type) {
		case *ast.ReturnStmt:
			if s.Value == nil {
				return val{}, unsup("a bare return, in a function that must return a value")
			}
			return t.expr(s.Value, env, &t.retSort)
		case *ast.VarStmt, *ast.DestructStmt:
			var err error
			if env, err = t.bind(stmt, env); err != nil {
				return val{}, err
			}
		case *ast.IfStmt:
			cond, err := t.expr(s.Condition, env, &boolSort)
			if err != nil {
				return val{}, err
			}
			saved := t.pc
			notCond := fmt.Sprintf("(not %s)", cond.term)
			if !ast.ContainsReturn(s.Body) && !ast.ContainsReturn(s.ElseBody) {
				// Nothing in it can change what is returned. What it divides by
				// still has to be nonzero, so its statements are read, and the
				// value thrown away.
				none := val{term: "true", sort: boolSort}
				for _, br := range []struct {
					pc   string
					body []ast.Stmt
				}{{and(saved, cond.term), s.Body}, {and(saved, notCond), s.ElseBody}} {
					t.pc = br.pc
					_, berr := t.block(br.body, env, &none)
					t.pc = saved
					if berr != nil {
						return val{}, berr
					}
				}
				continue
			}
			// An `if` with a return in it ends its path: a return is the last
			// statement of whatever block it is in, so nothing follows the `if`
			// and each branch that runs out falls through to the tail.
			branch := func(pc string, body []ast.Stmt) (val, error) {
				t.pc = pc
				defer func() { t.pc = saved }()
				return t.block(body, env, tail)
			}
			then, err := branch(and(saved, cond.term), s.Body)
			if err != nil {
				return val{}, err
			}
			other, err := branch(and(saved, notCond), s.ElseBody)
			if err != nil {
				return val{}, err
			}
			return ite(cond.term, then, other), nil
		case *ast.ExprStmt:
			// Nothing here can have an effect, but what it divides by still
			// has to be nonzero.
			if _, err := t.expr(s.Expr, env, nil); err != nil {
				return val{}, err
			}
		default:
			return val{}, unsup("it has a statement (%T) that is not supported", stmt)
		}
	}
	if tail != nil {
		return *tail, nil
	}
	return val{}, unsup("a path through it ends without returning a value")
}

// bind translates a binding statement, a name or a tuple pattern given a value,
// and answers the scope that has what it bound.
func (t *translator) bind(stmt ast.Stmt, env scope) (scope, error) {
	switch s := stmt.(type) {
	case *ast.VarStmt:
		if s.Name != "_" {
			// A function bound to a local is kept as it is, to be applied.
			fv, ok, err := t.fnValue(s.Value, env)
			if err != nil {
				return nil, err
			}
			if ok {
				return env.with(s.Name, val{fn: fv}), nil
			}
		}
		// The type written on the binding is what a value that does not say
		// all of its own type stands for (`o Option[Int] := None`).
		var hint *sort
		if ty, ok := t.info.BindingTypes[s]; ok {
			if hs, why := t.sortOf(ty); why == "" {
				hint = &hs
			}
		}
		v, err := t.expr(s.Value, env, hint)
		if err != nil {
			return nil, err
		}
		if s.Name == "_" {
			// A discarded value binds nothing and cannot change what a
			// pure function returns; it was read for what it divides by.
			return env, nil
		}
		d := t.define(s.Name, v)
		// A local that stands for a shorter list is still a shorter list.
		d.suffixOf = v.suffixOf
		return env.with(s.Name, d), nil
	case *ast.DestructStmt:
		v, err := t.expr(s.Value, env, nil)
		if err != nil {
			return nil, err
		}
		_, binds, err := t.pattern(s.Pattern, v, env)
		if err != nil {
			return nil, err
		}
		for i, b := range binds {
			d := t.define(b.name, b.v)
			d.suffixOf = b.v.suffixOf
			binds[i].v = d
		}
		return env.withAll(binds), nil
	}
	return env, nil
}

// valueBlock translates the statements of a block that gives a value: its last
// statement is an expression, which is the value. What comes before it is read
// as in a function's body, for the names it binds and for what it divides by.
func (t *translator) valueBlock(stmts []ast.Stmt, env scope, hint *sort) (val, error) {
	none := val{term: "true", sort: boolSort}
	for i, stmt := range stmts {
		switch s := stmt.(type) {
		case *ast.VarStmt, *ast.DestructStmt:
			var err error
			if env, err = t.bind(stmt, env); err != nil {
				return val{}, err
			}
		case *ast.ExprStmt:
			if i == len(stmts)-1 {
				return t.expr(s.Expr, env, hint)
			}
			if _, err := t.expr(s.Expr, env, nil); err != nil {
				return val{}, err
			}
		case *ast.IfStmt:
			if ast.ContainsReturn(s.Body) || ast.ContainsReturn(s.ElseBody) {
				return val{}, unsup("a block that gives a value has a return in it")
			}
			if _, err := t.block([]ast.Stmt{s}, env, &none); err != nil {
				return val{}, err
			}
		default:
			return val{}, unsup("it has a statement (%T) that is not supported", stmt)
		}
	}
	return val{}, unsup("a block that gives a value does not end in one")
}

// ifValue translates an `if` used as a value to an ite over its two branches.
// Each branch is reached under its own side of the condition, so a division in
// it is something to prove only where that branch runs.
func (t *translator) ifValue(e *ast.IfStmt, env scope, hint *sort) (val, error) {
	if len(e.ElseBody) == 0 {
		return val{}, unsup("an if without else has no value")
	}
	if ast.ContainsReturn(e.Body) || ast.ContainsReturn(e.ElseBody) {
		return val{}, unsup("an if that gives a value has a return in it")
	}
	cond, err := t.expr(e.Condition, env, &boolSort)
	if err != nil {
		return val{}, err
	}
	saved := t.pc
	defer func() { t.pc = saved }()
	t.pc = and(saved, cond.term)
	then, err := t.valueBlock(e.Body, env, hint)
	if err != nil {
		return val{}, err
	}
	t.pc = and(saved, fmt.Sprintf("(not %s)", cond.term))
	other, err := t.valueBlock(e.ElseBody, env, hint)
	if err != nil {
		return val{}, err
	}
	if !then.sort.equal(other.sort) {
		return val{}, unsup("the branches of an if give values of different types")
	}
	return ite(cond.term, then, other), nil
}

// isLiteral reports whether e is an integer literal, possibly negated, whose
// type is whatever its neighbour's is.
func isLiteral(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.IntLit, *ast.UIntLit:
		return true
	case *ast.UnaryExpr:
		_, ok := e.Right.(*ast.IntLit)
		return ok && e.Op == token.MINUS
	}
	return false
}

// takesItsSort reports whether e has no sort of its own and takes the one of
// what it stands beside: an integer literal, or an empty list.
func takesItsSort(e ast.Expr) bool {
	if l, ok := e.(*ast.ListLit); ok {
		return len(l.Items) == 0
	}
	return isLiteral(e)
}

// fpLit writes a Float as its exact bit pattern, which is what the program's
// constant is.
func fpLit(f float64) string {
	b := math.Float64bits(f)
	return fmt.Sprintf("(fp #b%d #b%011b #b%052b)", b>>63, b>>52&0x7ff, b&(1<<52-1))
}

// floatBinary translates the operators of Float: round to nearest even, as Go
// does, and no obligation to prove, since a float that overflows becomes an
// infinity and a division by zero an infinity or a NaN, never a failure.
func floatBinary(e *ast.BinaryExpr, l, r val) (val, error) {
	cmp := map[token.TokenType]string{
		token.LT: "fp.lt", token.GT: "fp.gt", token.LTE: "fp.leq", token.GTE: "fp.geq",
	}
	if op, ok := cmp[e.Op]; ok {
		return val{term: fmt.Sprintf("(%s %s %s)", op, l.term, r.term), sort: boolSort}, nil
	}
	arith := map[token.TokenType]string{
		token.PLUS: "fp.add", token.MINUS: "fp.sub", token.STAR: "fp.mul", token.SLASH: "fp.div",
	}
	if op, ok := arith[e.Op]; ok {
		return val{term: fmt.Sprintf("(%s RNE %s %s)", op, l.term, r.term), sort: l.sort}, nil
	}
	return val{}, unsup("the operator in %s is not supported on a Float", ast.ExprString(e))
}

func bvLit(v int64, s sort) string {
	u := uint64(v)
	if s.bits < 64 {
		u &= uint64(1)<<s.bits - 1
	}
	return fmt.Sprintf("(_ bv%d %d)", u, s.bits)
}

func (t *translator) litSort(e ast.Expr, hint *sort) sort {
	if hint != nil && !hint.isBool && !hint.isStr && !hint.isFloat && !hint.isRune && hint.scalar() {
		return *hint
	}
	if ty, ok := t.info.ExprTypes[e]; ok {
		if s, why := sortOf(ty); why == "" && !s.isBool && !s.isStr && !s.isFloat && s.scalar() {
			return s
		}
	}
	return sort{bits: 64, signed: true}
}

// expr translates an expression. hint is the sort a literal takes when it
// stands by itself, as an untyped constant does beside a typed value.
func (t *translator) expr(e ast.Expr, env scope, hint *sort) (val, error) {
	switch e := e.(type) {
	case *ast.IntLit:
		s := t.litSort(e, hint)
		return val{term: bvLit(e.Value, s), sort: s}, nil
	case *ast.UIntLit:
		s := t.litSort(e, hint)
		return val{term: bvLit(int64(e.Value), s), sort: s}, nil
	case *ast.RuneLit:
		return val{term: bvLit(int64(e.Value), runeSort), sort: runeSort}, nil
	case *ast.BoolLit:
		return val{term: fmt.Sprintf("%t", e.Value), sort: boolSort}, nil
	case *ast.ResultExpr:
		v, ok := env[resultKey]
		if !ok {
			return val{}, unsup("the returned value is used where there is none")
		}
		return v, nil
	case *ast.Ident:
		v, ok := env[e.Name]
		if ok && v.fn != nil {
			return val{}, unsup("the function %s is used other than where it is applied: %s", e.Name, onlyApplied)
		}
		if !ok {
			if t.info.FuncRefs[e] {
				return val{}, unsup("the function %s is used other than where it is applied: %s", e.Name, onlyApplied)
			}
			if cv, found, err := t.ident(e, hint); found || err != nil {
				return cv, err
			}
			return t.constant(e.Name)
		}
		return v, nil
	case *ast.UnaryExpr:
		if e.Op == token.MINUS {
			if lit, ok := e.Right.(*ast.IntLit); ok {
				s := t.litSort(lit, hint)
				return val{term: bvLit(-lit.Value, s), sort: s}, nil
			}
			r, err := t.expr(e.Right, env, hint)
			if err != nil {
				return val{}, err
			}
			if r.sort.isBool || !r.sort.scalar() {
				return val{}, unsup("only a number can be negated with -")
			}
			if r.sort.isFloat {
				return val{term: fmt.Sprintf("(fp.neg %s)", r.term), sort: r.sort}, nil
			}
			t.noOverflow(e, fmt.Sprintf("(bvnego %s)", r.term))
			return val{term: fmt.Sprintf("(bvneg %s)", r.term), sort: r.sort}, nil
		}
		r, err := t.expr(e.Right, env, &boolSort)
		if err != nil {
			return val{}, err
		}
		if !r.sort.scalar() {
			return val{}, unsup("only a bool can be negated with !")
		}
		return val{term: fmt.Sprintf("(not %s)", r.term), sort: boolSort}, nil
	case *ast.BinaryExpr:
		return t.binary(e, env, hint)
	case *ast.CallExpr:
		return t.call(e, e, env, hint)
	case *ast.PipeExpr:
		return t.pipe(e, env, hint)
	case *ast.MatchExpr:
		return t.match(e, env, hint)
	case *ast.TupleLit:
		var hs []sort
		if hint != nil && hint.isTuple() && len(hint.elems) == len(e.Elems) {
			hs = hint.elems
		}
		out := val{sort: sort{elems: make([]sort, len(e.Elems))}, elems: make([]val, len(e.Elems))}
		for i, el := range e.Elems {
			var h *sort
			if hs != nil {
				h = &hs[i]
			}
			v, err := t.expr(el, env, h)
			if err != nil {
				return val{}, err
			}
			out.elems[i] = v
			out.sort.elems[i] = v.sort
		}
		return out, nil
	case *ast.ListLit:
		return t.list(e, env, hint)
	case *ast.MemberExpr:
		return t.member(e, env)
	case *ast.UpdateExpr:
		return t.update(e, env, hint)
	case *ast.FloatLit:
		t.usesFloat = true
		return val{term: fpLit(e.Value), sort: sort{isFloat: true}}, nil
	case *ast.StringLit:
		t.usesStrings = true
		return val{term: stringLit(e.Value), sort: stringSort}, nil
	case *ast.MapLit:
		return t.dictLit(e, env, hint)
	case *ast.LambdaExpr:
		return val{}, unsup("it uses a lambda (%s) other than where it is applied: %s", "fn", onlyApplied)
	case *ast.IfStmt:
		return t.ifValue(e, env, hint)
	case *ast.BlockExpr:
		return t.valueBlock(e.Stmts, env, hint)
	case *ast.IndexExpr:
		return t.index(e, env)
	}
	return val{}, notSupported(e)
}

// constant translates a top-level binding the name stands for, as a definition
// with no parameters. Only a constant expression is: literals, and arithmetic,
// comparison and boolean operators over other such bindings. A binding whose
// value calls a function, or whose computation can overflow or divide by zero
// (it would end the program before it started), is not read, and the name is
// reported as not supported.
func (t *translator) constant(name string) (val, error) {
	if v, done := t.constVals[name]; done {
		if v == nil {
			return val{}, t.notConstant(name)
		}
		return *v, nil
	}
	decl := t.consts[name]
	if decl == nil || decl.Name == "_" || t.reading[name] {
		return val{}, t.notConstant(name)
	}
	t.reading[name] = true
	defer func() { t.reading[name] = false }()

	// The value is read apart from the function being translated: on no path,
	// in no clause, and it must add no obligation and no fact.
	pc, assume, inContract := t.pc, t.assume, t.inContract
	pendings, reached := len(t.pendings), len(t.reached)
	t.pc, t.assume, t.inContract = "true", -1, false
	v, err := t.expr(decl.Value, scope{}, nil)
	t.pc, t.assume, t.inContract = pc, assume, inContract
	// The obligations the arithmetic added, and the facts it assumed, are
	// dropped once the value is known to be computed without a failure.
	_, clean := t.constValue(decl.Value)
	clean = clean && err == nil
	t.pendings, t.reached = t.pendings[:pendings], t.reached[:reached]
	if !clean {
		t.constVals[name] = nil
		var u *unsupported
		if err != nil && !errors.As(err, &u) {
			return val{}, err
		}
		return val{}, t.notConstant(name)
	}
	d := t.define(name, v)
	t.constVals[name] = &d
	return d, nil
}

func (t *translator) notConstant(name string) error {
	return unsup("the name %s is not a parameter or a local (a top-level binding is read only when it is a constant: a literal, or arithmetic over other such bindings, with no call and no overflow)", name)
}

// constValue computes a constant expression the way a run does and reports
// whether it got a value: a number is checked against the range of its type at
// every operation, so a computation that would overflow or divide by zero is
// not a value (the program would end before it started). It is what lets the
// obligations the translation made for the arithmetic be dropped: they cannot
// fail. The value is a *big.Int, a bool or a string.
func (t *translator) constValue(e ast.Expr) (any, bool) {
	inRange := func(n *big.Int) bool {
		s := t.litSort(e, nil)
		if s.signed {
			lim := new(big.Int).Lsh(big.NewInt(1), uint(s.bits-1))
			return n.Cmp(new(big.Int).Neg(lim)) >= 0 && n.Cmp(lim) < 0
		}
		return n.Sign() >= 0 && n.Cmp(new(big.Int).Lsh(big.NewInt(1), uint(s.bits))) < 0
	}
	switch e := e.(type) {
	case *ast.IntLit:
		return big.NewInt(e.Value), true
	case *ast.UIntLit:
		return new(big.Int).SetUint64(e.Value), true
	case *ast.BoolLit:
		return e.Value, true
	case *ast.StringLit:
		return e.Value, true
	case *ast.Ident:
		decl := t.consts[e.Name]
		if decl == nil || t.reading[e.Name] {
			return nil, false
		}
		t.reading[e.Name] = true
		defer func() { t.reading[e.Name] = false }()
		return t.constValue(decl.Value)
	case *ast.UnaryExpr:
		x, ok := t.constValue(e.Right)
		if !ok {
			return nil, false
		}
		switch x := x.(type) {
		case bool:
			return !x, e.Op == token.NOT
		case *big.Int:
			n := new(big.Int).Neg(x)
			return n, e.Op == token.MINUS && inRange(n)
		}
	case *ast.BinaryExpr:
		l, ok := t.constValue(e.Left)
		if !ok {
			return nil, false
		}
		r, ok := t.constValue(e.Right)
		if !ok {
			return nil, false
		}
		if lb, ok := l.(bool); ok {
			rb, ok := r.(bool)
			switch {
			case !ok:
			case e.Op == token.AND:
				return lb && rb, true
			case e.Op == token.OR:
				return lb || rb, true
			case e.Op == token.EQ:
				return lb == rb, true
			case e.Op == token.NEQ:
				return lb != rb, true
			}
			return nil, false
		}
		if ls, ok := l.(string); ok {
			rs, ok := r.(string)
			switch {
			case !ok:
			case e.Op == token.PLUS:
				return ls + rs, true
			case e.Op == token.EQ:
				return ls == rs, true
			case e.Op == token.NEQ:
				return ls != rs, true
			}
			return nil, false
		}
		x, ok1 := l.(*big.Int)
		y, ok2 := r.(*big.Int)
		if !ok1 || !ok2 {
			return nil, false
		}
		c := x.Cmp(y)
		var n *big.Int
		switch e.Op {
		case token.EQ:
			return c == 0, true
		case token.NEQ:
			return c != 0, true
		case token.LT:
			return c < 0, true
		case token.LTE:
			return c <= 0, true
		case token.GT:
			return c > 0, true
		case token.GTE:
			return c >= 0, true
		case token.PLUS:
			n = new(big.Int).Add(x, y)
		case token.MINUS:
			n = new(big.Int).Sub(x, y)
		case token.STAR:
			n = new(big.Int).Mul(x, y)
		case token.SLASH, token.PERCENT:
			if y.Sign() == 0 {
				return nil, false
			}
			if e.Op == token.SLASH {
				n = new(big.Int).Quo(x, y)
			} else {
				n = new(big.Int).Rem(x, y)
			}
		default:
			return nil, false
		}
		return n, inRange(n)
	}
	return nil, false
}

// notSupported says that an expression is not translated, writing it out when
// it can be and naming the construct that cannot be written out when it cannot:
// ast.ExprString shows such a construct as `…`, which tells the reader nothing.
func notSupported(e ast.Expr) error {
	kind, unwritten := unwrittenKind(e)
	if !unwritten {
		return unsup("the expression %s is not supported", ast.ExprString(e))
	}
	return unsup("the expression (%s) is not supported", kind)
}

// unwrittenKind finds the first construct in e, outermost first, that
// ast.ExprString cannot write out, and names it in the spec's words for it (see
// docs/spec.md). The second result is false when every construct in e is
// written out, so a string literal that happens to contain `…` is not one.
func unwrittenKind(e ast.Expr) (string, bool) {
	for n := range ast.Preorder(e) {
		x, ok := n.(ast.Expr)
		if !ok || ast.ExprString(x) != "…" {
			continue
		}
		switch x.(type) {
		case *ast.UpdateExpr:
			return "a record update", true
		case *ast.TryExpr:
			return "a try (?)", true
		case *ast.MemberExpr:
			return "a member access", true
		case *ast.IndexExpr:
			return "an index", true
		case *ast.PipeExpr:
			return "a pipe expression", true
		case *ast.LambdaExpr:
			return "a function literal", true
		case *ast.MapLit:
			return "a dict", true
		case *ast.MatchExpr:
			return "a match", true
		case *ast.IfStmt:
			return "an if", true
		case *ast.BlockExpr:
			return "a block", true
		}
		return "an expression of a kind it does not translate", true
	}
	return "", false
}

// list builds a list literal from its constructors. Its sort is the checker's,
// or for an empty list, whose elements the checker leaves unknown, the one it
// stands beside.
func (t *translator) list(e *ast.ListLit, env scope, hint *sort) (val, error) {
	s, why := t.sortOf(t.info.ExprTypes[e])
	if why != "" || !s.isList() {
		if hint == nil || !hint.isList() {
			return val{}, unsup("the type of the list %s is not known", ast.ExprString(e))
		}
		s = *hint
		t.need(s)
	}
	items := make([]val, len(e.Items))
	for i, it := range e.Items {
		v, err := t.expr(it, env, s.elem)
		if err != nil {
			return val{}, err
		}
		if !v.sort.equal(*s.elem) {
			return val{}, unsup("the elements of the list %s are not of one type", ast.ExprString(e))
		}
		items[i] = v
	}
	term := nilOf(s)
	for i := len(items) - 1; i >= 0; i-- {
		term = fmt.Sprintf("(cons_%s %s %s)", s.smt(), holding(items[i]), term)
	}
	return val{term: term, sort: s}, nil
}

func (t *translator) binary(e *ast.BinaryExpr, env scope, hint *sort) (val, error) {
	switch e.Op {
	case token.AND, token.OR:
		l, err := t.expr(e.Left, env, &boolSort)
		if err != nil {
			return val{}, err
		}
		// The right side is reached only when the left does not decide it.
		saved := t.pc
		if e.Op == token.AND {
			t.pc = and(saved, l.term)
		} else {
			t.pc = and(saved, fmt.Sprintf("(not %s)", l.term))
		}
		r, err := t.expr(e.Right, env, &boolSort)
		t.pc = saved
		if err != nil {
			return val{}, err
		}
		op := "and"
		if e.Op == token.OR {
			op = "or"
		}
		return val{term: fmt.Sprintf("(%s %s %s)", op, l.term, r.term), sort: boolSort}, nil
	}

	// A literal takes the sort of the operand beside it, so that one is
	// translated first.
	var l, r val
	var err error
	if takesItsSort(e.Left) && !takesItsSort(e.Right) {
		if r, err = t.expr(e.Right, env, nil); err != nil {
			return val{}, err
		}
		if l, err = t.expr(e.Left, env, &r.sort); err != nil {
			return val{}, err
		}
	} else {
		var h *sort
		switch e.Op {
		case token.PLUS, token.MINUS, token.STAR, token.SLASH, token.PERCENT:
			h = hint
		}
		if l, err = t.expr(e.Left, env, h); err != nil {
			return val{}, err
		}
		if r, err = t.expr(e.Right, env, &l.sort); err != nil {
			return val{}, err
		}
	}
	if !l.sort.equal(r.sort) {
		return val{}, unsup("the operands of %s have different types", ast.ExprString(e))
	}
	s := l.sort
	if s.isStr {
		t.usesStrings = true
	}

	if s.hasDict() && (e.Op == token.EQ || e.Op == token.NEQ) {
		return val{}, unsup("comparing %s with %s is not supported: a program cannot compare dicts, it is a defect", t.dictWord(), ast.ExprString(e))
	}
	switch e.Op {
	case token.EQ:
		return val{term: eq(l, r), sort: boolSort}, nil
	case token.NEQ:
		return val{term: fmt.Sprintf("(not %s)", eq(l, r)), sort: boolSort}, nil
	}
	if s.isStr {
		return t.stringOp(e, l, r)
	}
	if s.isBool || !s.scalar() {
		return val{}, unsup("the operator in %s applies only to numbers", ast.ExprString(e))
	}
	if s.isFloat {
		return floatBinary(e, l, r)
	}
	pick := func(signed, unsigned string) string {
		if s.signed {
			return signed
		}
		return unsigned
	}
	cmp := map[token.TokenType][2]string{
		token.LT: {"bvslt", "bvult"}, token.GT: {"bvsgt", "bvugt"},
		token.LTE: {"bvsle", "bvule"}, token.GTE: {"bvsge", "bvuge"},
	}
	if ops, ok := cmp[e.Op]; ok {
		return val{term: fmt.Sprintf("(%s %s %s)", pick(ops[0], ops[1]), l.term, r.term), sort: boolSort}, nil
	}
	switch e.Op {
	case token.PLUS:
		t.noOverflow(e, fmt.Sprintf("(%s %s %s)", pick("bvsaddo", "bvuaddo"), l.term, r.term))
		return val{term: fmt.Sprintf("(bvadd %s %s)", l.term, r.term), sort: s}, nil
	case token.MINUS:
		t.noOverflow(e, fmt.Sprintf("(%s %s %s)", pick("bvssubo", "bvusubo"), l.term, r.term))
		return val{term: fmt.Sprintf("(bvsub %s %s)", l.term, r.term), sort: s}, nil
	case token.STAR:
		t.noOverflow(e, fmt.Sprintf("(%s %s %s)", pick("bvsmulo", "bvumulo"), l.term, r.term))
		return val{term: fmt.Sprintf("(bvmul %s %s)", l.term, r.term), sort: s}, nil
	case token.SLASH, token.PERCENT:
		// Dividing by zero is a failure at run time, so it is something to
		// prove cannot happen, wherever the division is reached.
		if !t.inContract {
			t.pendings = append(t.pendings, pending{
				kind: "divisor", desc: fmt.Sprintf("the divisor in %s is not zero", ast.ExprString(e)),
				goal:   and(t.pc, fmt.Sprintf("(= %s %s)", r.term, bvLit(0, s))),
				assume: t.assume, reached: len(t.reached),
			})
			// A run that divides by zero stops there, so whatever is met
			// after it assumes the divisor was not zero. The obligation above
			// was recorded first, so it does not assume itself.
			t.reached = append(t.reached, t.guard(fmt.Sprintf("(not (= %s %s))", r.term, bvLit(0, s))))
		} else if t.expand {
			// A callee that divides by zero stops the run before it gets any
			// further.
			t.reached = append(t.reached, t.guard(fmt.Sprintf("(not (= %s %s))", r.term, bvLit(0, s))))
		}
		if s.signed {
			// The smallest number divided by -1 does not fit.
			t.noOverflow(e, fmt.Sprintf("(bvsdivo %s %s)", l.term, r.term))
		}
		op := pick("bvsdiv", "bvudiv")
		if e.Op == token.PERCENT {
			op = pick("bvsrem", "bvurem")
		}
		return val{term: fmt.Sprintf("(%s %s %s)", op, l.term, r.term), sort: s}, nil
	}
	return val{}, unsup("the operator in %s is not supported", ast.ExprString(e))
}

// noOverflow records that the arithmetic e, which overflows when the condition
// over holds, must not: an Int or UInt does not wrap in a program, an overflow
// ends it with a defect. In the function itself that is an obligation to prove,
// and, as a run that overflows stops there, what the obligations met later on
// the path may assume. In a callee being expanded it is only the assumption,
// since the callee's body is run, not proved. In a callee's contract that is
// only read nothing is added.
func (t *translator) noOverflow(e ast.Expr, over string) {
	fact := t.guard(fmt.Sprintf("(not %s)", over))
	if !t.inContract {
		t.pendings = append(t.pendings, pending{
			kind: "overflow", desc: ast.ExprString(e) + " does not overflow",
			goal:   and(t.pc, over),
			assume: t.assume, reached: len(t.reached),
		})
		t.reached = append(t.reached, fact)
	} else if t.expand {
		t.reached = append(t.reached, fact)
	}
}

// call replaces a call of another pure function by that function's contract:
// what it requires is proved at the call, what it ensures is assumed of the
// value it returns, which is the callee's uninterpreted function applied to the
// arguments (see apply). Its body is never read, so a callee's own proof is all it
// takes to rely on it.
//
// A call of the function itself is replaced the same way when it is on a
// shorter list: the rest a list pattern took at least one element off the
// parameter in the same position. Assuming the contract of such a call is the
// step of an induction on the length of that list.
func (t *translator) call(e *ast.CallExpr, shown ast.Expr, env scope, hint *sort) (val, error) {
	if fv, ok, err := t.calledFn(e.Fn, env); err != nil {
		return val{}, err
	} else if ok {
		args := make([]val, len(e.Args))
		for i, a := range e.Args {
			av, err := t.fnArg(fv, i, a, env)
			if err != nil {
				return val{}, err
			}
			args[i] = av
		}
		return t.applyFn(fv, args, shown)
	}
	id, ok := e.Fn.(*ast.Ident)
	if !ok {
		if _, unwritten := unwrittenKind(e.Fn); unwritten {
			// A pipe into something that cannot be written out is named by
			// what it is, not shown as `…`.
			return val{}, notSupported(e.Fn)
		}
		if m, isMember := e.Fn.(*ast.MemberExpr); isMember {
			if pkg, isIdent := m.Object.(*ast.Ident); isIdent {
				if _, bound := env[pkg.Name]; !bound {
					// A Go type written as a call is a conversion, which is
					// not read: it keeps the reason any call has.
					if _, imported := t.info.ImportNames[pkg.Name]; imported && !t.info.GoConversions[e] {
						// A Go function read completely is expanded into
						// what it does (see gocall.go).
						if member, read := t.info.GoReadFuncs[m]; read {
							return t.goCall(e, m, member, shown, env)
						}
					}
				}
			}
		}
		return val{}, unsup("a call of %s is not supported", ast.ExprString(e.Fn))
	}
	if id.Name == "len" && !t.info.FuncRefs[id] && !t.info.TakenByBinding[id] {
		return t.length(e, shown, env)
	}
	if id.Name == "toBytes" && !t.info.FuncRefs[id] && !t.info.TakenByBinding[id] {
		return t.toBytes(e, shown, env)
	}
	if !t.info.FuncRefs[id] && !t.info.TakenByBinding[id] {
		switch id.Name {
		case "runeToInt":
			return t.runeToInt(e, shown, env)
		case "intToRune":
			return t.intToRune(e, shown, env)
		case "toRunes", "runesToString":
			return val{}, unsup("%s is not supported: it takes UTF-8 apart or puts it together, and a String is bytes here (reading UTF-8 is a later stage)", id.Name)
		}
	}
	if isListBuiltin(id.Name) && !t.info.FuncRefs[id] && !t.info.TakenByBinding[id] {
		return t.listBuiltin(id.Name, e, env)
	}
	if !t.info.FuncRefs[id] && !t.info.TakenByBinding[id] {
		switch id.Name {
		case "get":
			return t.dictGet(e, shown, env)
		case "keys":
			return val{}, unsup("%s of %s is not supported: the keys come back in order, a list as long as the dict, and a proof about it needs the size of a dict, which an array does not have", id.Name, t.dictWord())
		}
	}
	if v, built, err := t.construct(e, id, shown, env, hint); built || err != nil {
		return v, err
	}
	callee, ok := t.prog[id.Name]
	if !ok || !t.info.FuncRefs[id] {
		return val{}, unsup("it calls %s, which is not a function it can look through (of the builtins, only len, toBytes, runeToInt, intToRune, map, filter and fold are supported)", id.Name)
	}
	if callee.Effect {
		return val{}, unsup("it calls %s, which has side effects", id.Name)
	}
	ft, ret, err := t.signature(callee, len(e.Args), shown)
	if err != nil {
		return val{}, err
	}

	args := make([]val, len(callee.Params))
	for i, p := range callee.Params {
		ps, why := t.sortOf(ft.Params[i])
		if why != "" {
			return val{}, paramRefusal(callee.Name, p.Name, ft.Params[i], why)
		}
		a, err := t.expr(e.Args[i], env, &ps)
		if err != nil {
			return val{}, err
		}
		args[i] = a
	}
	return t.callNamed(callee, ret, args, shown)
}

// signature is the type of a callee called with n arguments and the sort it
// returns.
func (t *translator) signature(callee *ast.FuncStmt, n int, shown ast.Expr) (types.FuncType, sort, error) {
	ft, ok := t.info.FuncTypes[callee.Name]
	if !ok || n != len(callee.Params) || len(callee.TypeParams) > 0 {
		return ft, sort{}, unsup("the call %s is not fully applied", ast.ExprString(shown))
	}
	ret, why := t.sortOf(ft.Return)
	if why != "" {
		return ft, sort{}, unsup("the result of %s: %s", callee.Name, why)
	}
	return ft, ret, nil
}

func paramRefusal(callee, param string, ty types.Type, why string) error {
	if _, ok := types.Unwrap(ty).(types.FuncType); ok {
		return unsup("parameter %s of %s is a function, and passing a function to another function is not supported", param, callee)
	}
	return unsup("parameter %s of %s: %s", param, callee, why)
}

// callNamed is the call of callee with its arguments read: its requires is
// proved here, and its ensures taken of what it returns (or its body stood in
// for it, see confirm.go).
func (t *translator) callNamed(callee *ast.FuncStmt, ret sort, args []val, shown ast.Expr) (val, error) {
	inGroup := t.group[callee.Name]
	self := callee == t.fn || inGroup
	if self && t.depth > 0 {
		return val{}, unsup("it and %s call each other", callee.Name)
	}
	if inGroup {
		if err := t.groupDecreasing(shown, callee, args); err != nil {
			return val{}, err
		}
		if callee != t.fn && !contains(t.groupCalls, callee.Name) {
			t.groupCalls = append(t.groupCalls, callee.Name)
		}
	} else if self {
		if shorter(callee, args) {
			if t.measure >= 0 {
				return val{}, unsup("it calls itself (recursion) on a list and on an integer, and a proof by induction has one measure")
			}
			t.listRec = true
		} else if err := t.decreasing(shown, args); err != nil {
			return val{}, err
		}
	}

	cenv := scope{}
	for i, p := range callee.Params {
		cenv[p.Name] = t.define(callee.Name+"_"+p.Name, args[i])
	}

	saved := t.inContract
	t.inContract = true
	defer func() { t.inContract = saved }()

	if !self && !contains(t.calls, callee.Name) {
		t.calls = append(t.calls, callee.Name)
	}
	// The callee is marked once its arguments are read, so half(half(n)) is
	// two calls, and before any of its clauses, so that a requires or an
	// ensures that comes back to it is refused rather than read for ever.
	// A callee reached again from its own body, with callees expanded, is
	// unfolded up to t.unfold times; past that the path is cut, which is
	// taken to be one no run reaches, so nothing is confirmed through it.
	again := t.expand && !self && t.bodies[callee.Name] > 0
	if t.active[callee.Name] && !again {
		return val{}, unsup("the contract of %s depends on itself", callee.Name)
	}
	if !t.active[callee.Name] {
		t.active[callee.Name] = true
		defer delete(t.active, callee.Name)
	}
	if again && (t.bodies[callee.Name] > t.unfold || t.opened >= maxOpened) {
		t.reached = append(t.reached, t.guard("false"))
		return t.declare(callee.Name+"_result", ret), nil
	}

	var holds []string
	for _, r := range callee.Requires {
		rv, err := t.expr(r, cenv, &boolSort)
		if err != nil {
			return val{}, err
		}
		holds = append(holds, rv.term)
		if !saved {
			t.pendings = append(t.pendings, pending{
				kind: "call", desc: fmt.Sprintf("the call %s satisfies requires %s of %s", ast.ExprString(shown), ast.ExprString(r), callee.Name),
				goal:   and(t.pc, fmt.Sprintf("(not %s)", rv.term)),
				assume: t.assume, reached: len(t.reached),
			})
		}
		if t.expand && !self {
			t.reached = append(t.reached, t.guard(rv.term))
		}
	}
	if t.expand && !self {
		return t.expandCall(callee, cenv, ret)
	}
	retVal := t.apply(callee.Name+"_result", args, ret)
	cenv = cenv.with(resultKey, retVal)
	for _, en := range callee.Ensures {
		ev, err := t.expr(en, cenv, &boolSort)
		if err != nil {
			return val{}, err
		}
		t.assumptions = append(t.assumptions, fmt.Sprintf("(=> %s %s)", and(append([]string{t.pc}, holds...)...), ev.term))
	}
	return retVal, nil
}

// apply stands for what a callee returns on the arguments: an application of an
// uninterpreted function of the callee, one per callee (and per element of a
// tuple result), not a constant per call. Two calls with equal arguments are
// therefore the same value, and what the callee's contract says of one is said
// of the other.
func (t *translator) apply(base string, args []val, ret sort) val {
	if ret.isTuple() {
		out := val{sort: ret, elems: make([]val, len(ret.elems))}
		for i, e := range ret.elems {
			out.elems[i] = t.apply(fmt.Sprintf("%s.%d", base, i), args, e)
		}
		return out
	}
	var leaves []val
	var flatten func(v val)
	flatten = func(v val) {
		if v.sort.isTuple() {
			for _, e := range v.elems {
				flatten(e)
			}
			return
		}
		leaves = append(leaves, v)
	}
	for _, a := range args {
		flatten(a)
	}
	name, ok := t.applied[base]
	if !ok {
		sorts := make([]string, len(leaves))
		for i, l := range leaves {
			sorts[i] = l.sort.smt()
		}
		name = t.fresh(base)
		t.applied[base] = name
		t.decls = append(t.decls, fmt.Sprintf("(declare-fun %s (%s) %s)", name, strings.Join(sorts, " "), ret.smt()))
	}
	if len(leaves) == 0 {
		return val{term: name, sort: ret}
	}
	terms := make([]string, len(leaves))
	for i, l := range leaves {
		terms[i] = l.term
	}
	return val{term: fmt.Sprintf("(%s %s)", name, strings.Join(terms, " ")), sort: ret}
}

// bound is a lower bound a requires clause gives a parameter: the least value
// it can have, as a bit vector literal, and how the clause wrote it.
type bound struct{ term, text string }

// bounds finds, for each parameter of fn that is an integer, the lower bound
// its requires clauses give: a clause (or a conjunct of one) of the form
// `p >= c`, `p > c`, `c <= p` or `c < p` with a literal c, the first one for
// the parameter. An unsigned parameter with no such clause is bounded by 0. A
// parameter with no bound has the zero bound.
func bounds(fn *ast.FuncStmt, sorts []sort) []bound {
	out := make([]bound, len(fn.Params))
	for i, s := range sorts {
		if s.isInt() && !s.signed {
			out[i] = bound{bvLit(0, s), ">= 0"}
		}
	}
	explicit := make([]bool, len(out))
	var visit func(e ast.Expr)
	visit = func(e ast.Expr) {
		b, ok := e.(*ast.BinaryExpr)
		if !ok {
			return
		}
		if b.Op == token.AND {
			visit(b.Left)
			visit(b.Right)
			return
		}
		name, lit, strict := lowerBound(b)
		if name == "" {
			return
		}
		for i, p := range fn.Params {
			s := sorts[i]
			if p.Name != name || explicit[i] || !s.isInt() {
				continue
			}
			if v, ok := literalBound(lit, s, strict); ok {
				text := ">= "
				if strict {
					text = "> "
				}
				out[i], explicit[i] = bound{v, text + ast.ExprString(lit)}, true
			}
		}
	}
	for _, r := range fn.Requires {
		visit(r)
	}
	return out
}

// lowerBound reads `p >= c`, `p > c`, `c <= p` and `c < p`: the parameter's
// name, the literal and whether the bound is strict.
func lowerBound(b *ast.BinaryExpr) (name string, lit ast.Expr, strict bool) {
	switch b.Op {
	case token.GTE, token.GT:
		if id, ok := b.Left.(*ast.Ident); ok {
			return id.Name, b.Right, b.Op == token.GT
		}
	case token.LTE, token.LT:
		if id, ok := b.Right.(*ast.Ident); ok {
			return id.Name, b.Left, b.Op == token.LT
		}
	}
	return "", nil, false
}

// literalBound is the bit vector literal that is the least value a parameter of
// sort s can have given `p >= lit`, or `p > lit` when strict; false when lit is
// not an integer literal or the bound would not fit.
func literalBound(lit ast.Expr, s sort, strict bool) (string, bool) {
	var v int64
	switch l := lit.(type) {
	case *ast.IntLit:
		if !s.signed {
			return "", false
		}
		v = l.Value
	case *ast.UnaryExpr:
		n, ok := l.Right.(*ast.IntLit)
		if !ok || l.Op != token.MINUS || !s.signed || n.Value == math.MinInt64 {
			return "", false
		}
		v = -n.Value
	case *ast.UIntLit:
		if s.signed {
			return "", false
		}
		if strict {
			if l.Value == math.MaxUint64 {
				return "", false
			}
			return bvLit(int64(l.Value+1), s), true
		}
		return bvLit(int64(l.Value), s), true
	default:
		return "", false
	}
	if strict {
		if v == math.MaxInt64 {
			return "", false
		}
		v++
	}
	return bvLit(v, s), true
}

// decreasing accepts a call of the function on itself that is not on the rest
// of a list when an integer parameter with a lower bound is passed a smaller
// value: the argument a' satisfies bound <= a' < a on the path to the call, as
// bit vectors, so a - bound is a natural number that falls at every call. That
// is an obligation like any other, proved by the solver, not read off the
// source, and a subtraction that would wrap is ruled out by it (a' < a). The
// call is then replaced by the function's own contract, the step of an
// induction on that measure.
//
// The measure is one parameter for the whole function: the first one with a
// bound whose argument at the first such call is not itself. Another call that
// does not decrease it fails its obligation.
func (t *translator) decreasing(shown ast.Expr, args []val) error {
	refuse := unsup("it calls itself (recursion) on something other than the rest of a list it takes apart or an integer that decreases from a lower bound")
	if t.inContract || t.listRec || len(t.params) != len(args) {
		return refuse
	}
	if t.measure < 0 {
		for i, b := range bounds(t.fn, paramSorts(t.params)) {
			if b.term != "" && args[i].term != t.params[i].term {
				t.measure = i
				break
			}
		}
		if t.measure < 0 {
			return refuse
		}
	}
	i := t.measure
	s := t.params[i].sort
	lo := bounds(t.fn, paramSorts(t.params))[i]
	pick := func(signed, unsigned string) string {
		if s.signed {
			return signed
		}
		return unsigned
	}
	a, next := t.params[i].term, args[i].term
	ok := fmt.Sprintf("(and (%s %s %s) (%s %s %s))", pick("bvsle", "bvule"), lo.term, next, pick("bvslt", "bvult"), next, a)
	t.pendings = append(t.pendings, pending{
		kind: "decrease", desc: fmt.Sprintf("the call %s decreases %s and stays %s", ast.ExprString(shown), t.fn.Params[i].Name, lo.text),
		goal:   and(t.pc, fmt.Sprintf("(not %s)", ok)),
		assume: t.assume, reached: len(t.reached),
	})
	return nil
}

// groupDecreasing accepts a call, in the body of a member of a group, of a
// member of the group (itself included) when the argument at the group's
// measure position falls. For an integer it is an obligation, as in decreasing,
// with the caller's own bound; for a list it is the rest a list pattern took an
// element off the caller's parameter at that position.
func (t *translator) groupDecreasing(shown ast.Expr, callee *ast.FuncStmt, args []val) error {
	refuse := unsup("it and %s call each other (recursion), and a call must be on the rest of a list or on an integer that decreases from a lower bound, in the same parameter of every function that calls the others", callee.Name)
	i := t.measure
	if !t.inBody || t.inContract || i < 0 || i >= len(args) || len(t.params) != len(args) {
		return refuse
	}
	s := t.params[i].sort
	if !s.equal(args[i].sort) {
		return refuse
	}
	if s.isList() {
		if args[i].suffixOf != t.fn.Params[i].Name {
			return refuse
		}
		return nil
	}
	if !s.isInt() {
		return refuse
	}
	lo := bounds(t.fn, paramSorts(t.params))[i]
	if lo.term == "" {
		return refuse
	}
	pick := func(signed, unsigned string) string {
		if s.signed {
			return signed
		}
		return unsigned
	}
	a, next := t.params[i].term, args[i].term
	ok := fmt.Sprintf("(and (%s %s %s) (%s %s %s))", pick("bvsle", "bvule"), lo.term, next, pick("bvslt", "bvult"), next, a)
	t.pendings = append(t.pendings, pending{
		kind: "decrease", desc: fmt.Sprintf("the call %s decreases %s and stays %s", ast.ExprString(shown), t.fn.Params[i].Name, lo.text),
		goal:   and(t.pc, fmt.Sprintf("(not %s)", ok)),
		assume: t.assume, reached: len(t.reached),
	})
	return nil
}

func paramSorts(vs []val) []sort {
	out := make([]sort, len(vs))
	for i, v := range vs {
		out[i] = v.sort
	}
	return out
}

// pipe translates `a |> f` as the call f(a) and `a |> f(b, c)` as f(a, b, c),
// the value on the left taking the first place, as codegen and the interpreter
// have it. It goes through call, so a callee's contract, len, recursion and the
// refusal of builtins are the same for both spellings; the checker records the
// identifier on the right the same way for either.
func (t *translator) pipe(e *ast.PipeExpr, env scope, hint *sort) (val, error) {
	fn := e.Right
	var rest []ast.Expr
	if c, ok := e.Right.(*ast.CallExpr); ok {
		fn, rest = c.Fn, c.Args
	}
	args := append([]ast.Expr{e.Left}, rest...)
	return t.call(&ast.CallExpr{Token: e.Token, Fn: fn, Args: args}, e, env, hint)
}

// maxLen is the longest list the translation allows, 2^62 elements: a list of
// more does not fit in memory, so a length the solver could pick above it is
// not one a program can have.
const maxLen = 1 << 62

// length translates len(xs) of a list to a call of a recursive function over the
// list's datatype, defined once for each sort of list. The length is a signed
// 64-bit number, and every length term is assumed to lie between 0 and maxLen,
// which is what lets a count over a list be proved not to wrap.
func (t *translator) length(e *ast.CallExpr, shown ast.Expr, env scope) (val, error) {
	if len(e.Args) != 1 {
		return val{}, unsup("the call %s is not fully applied", ast.ExprString(shown))
	}
	a, err := t.expr(e.Args[0], env, nil)
	if err != nil {
		return val{}, err
	}
	if a.sort.isStr {
		// A character of the solver's is a byte (see strings.go), so its
		// length is the number of bytes.
		return t.stringLength(a), nil
	}
	if a.sort.isDict() {
		return val{}, unsup("the length of %s (%s) is not supported: an array has no count of its keys, and a proof about it would be a guess", t.dictWord(), ast.ExprString(shown))
	}
	if !a.sort.isList() {
		return val{}, unsup("the length of something that is not a list (%s) is not supported", ast.ExprString(shown))
	}
	return t.lengthOf(a), nil
}

// stringLength is the length of a string already translated, in bytes. Like a
// list's, it is assumed to lie between 0 and maxLen.
func (t *translator) stringLength(a val) val {
	n := sort{bits: 64, signed: true}
	term := fmt.Sprintf("((_ int2bv 64) (str.len %s))", a.term)
	// The conversion back to a number is stated as well: the solver does not
	// find that a length this small survives it, and a proof about the length
	// waits for it.
	bound := fmt.Sprintf("(and (<= (str.len %s) %d) (= (bv2nat %s) (str.len %s)))", a.term, maxLen, term, a.term)
	if !t.declared[bound] {
		t.declared[bound] = true
		t.assumptions = append(t.assumptions, bound)
		if parts, ok := t.concats[a.term]; ok {
			// The length of a concatenation is the sum of the lengths. The
			// solver knows it of the numbers it counts in, but is slow to
			// carry it over to bit vectors.
			l, r := t.stringLength(parts[0]), t.stringLength(parts[1])
			t.assumptions = append(t.assumptions, fmt.Sprintf("(= %s (bvadd %s %s))", term, l.term, r.term))
		}
	}
	return val{term: term, sort: n}
}

// lengthOf is the length of a list already translated.
func (t *translator) lengthOf(a val) val {
	s := a.sort
	name := "len_" + s.smt()
	if !t.declared[name] {
		t.declared[name] = true
		t.funs = append(t.funs, fmt.Sprintf(
			"(define-fun-rec %s ((l %s)) (_ BitVec 64) (ite %s (_ bv0 64) (bvadd (_ bv1 64) (%s %s))))",
			name, s.smt(), isNil(s, "l"), name, tl(s, "l")))
	}
	n := sort{bits: 64, signed: true}
	term := fmt.Sprintf("(%s %s)", name, a.term)
	if bound := fmt.Sprintf("(and (bvsge %s %s) (bvsle %s %s))", term, bvLit(0, n), term, bvLit(maxLen, n)); !t.declared[bound] {
		t.declared[bound] = true
		t.assumptions = append(t.assumptions, bound)
	}
	return val{term: term, sort: n}
}

// nthFun is the recursive function that reads the i-th element of a list of
// the sort, defined once for each sort of list.
func (t *translator) nthFun(s sort) string {
	name := "nth_" + s.smt()
	if !t.declared[name] {
		t.declared[name] = true
		t.funs = append(t.funs, fmt.Sprintf(
			"(define-fun-rec %s ((l %s) (i (_ BitVec 64))) %s (ite (= i (_ bv0 64)) %s (%s %s (bvsub i (_ bv1 64)))))",
			name, s.smt(), s.elem.smt(), hd(s, "l"), name, tl(s, "l")))
	}
	return name
}

// index translates xs[i] of a list to a call of a recursive function over the
// list's datatype, defined once for each sort of list. An index outside the
// list, a negative one included, is a defect at run time, so it is something to
// prove cannot happen, wherever it is reached, as a division by zero is. A run
// that indexes out of range stops there, so whatever is met after it assumes the
// index was in range. In a contract that is read, nothing is added.
func (t *translator) index(e *ast.IndexExpr, env scope) (val, error) {
	l, err := t.expr(e.Left, env, nil)
	if err != nil {
		return val{}, err
	}
	if l.sort.isDict() {
		return t.dictIndex(e, l, env)
	}
	if !l.sort.isList() {
		return val{}, notSupported(e)
	}
	n := sort{bits: 64, signed: true}
	i, err := t.expr(e.Index, env, &n)
	if err != nil {
		return val{}, err
	}
	if i.sort.isBool || !i.sort.scalar() || i.sort.bits != 64 {
		return val{}, unsup("the index in %s is not an integer", ast.ExprString(e))
	}
	s := l.sort
	name := t.nthFun(s)
	length := t.lengthOf(l).term
	out := fmt.Sprintf("(bvuge %s %s)", i.term, length)
	if i.sort.signed {
		out = fmt.Sprintf("(or (bvslt %s %s) (bvsge %s %s))", i.term, bvLit(0, n), i.term, length)
	}
	t.requireIndex(e, out, fmt.Sprintf("%s is in range", ast.ExprString(e)))
	// A tuple element is held in a datatype of its own: read it back as one
	// value per element.
	return held(*s.elem, fmt.Sprintf("(%s %s %s)", name, l.term, i.term)), nil
}

// maxOpened caps the callee bodies opened in one translation with callees
// expanded.
const maxOpened = 400

// expandCall stands the body of a callee in for the call, with its parameters
// bound to the arguments, and takes it that the callee's ensures hold of what
// the body returns: a run that broke one would have stopped there.
func (t *translator) expandCall(callee *ast.FuncStmt, cenv scope, ret sort) (val, error) {
	savedRet := t.retSort
	t.retSort = ret
	t.depth++
	t.opened++
	t.bodies[callee.Name]++
	defer func() { t.retSort = savedRet; t.depth--; t.bodies[callee.Name]-- }()
	body, err := t.block(callee.Body, cenv, nil)
	if err != nil {
		return val{}, err
	}
	result := t.define(callee.Name+"_result", body)
	cenv = cenv.with(resultKey, result)
	for _, en := range callee.Ensures {
		ev, err := t.expr(en, cenv, &boolSort)
		if err != nil {
			return val{}, err
		}
		t.reached = append(t.reached, t.guard(ev.term))
	}
	return result, nil
}

// shorter reports whether a call of fn with args is on a shorter list: some
// argument is a strict suffix of the parameter it is passed for.
func shorter(fn *ast.FuncStmt, args []val) bool {
	for i, p := range fn.Params {
		if args[i].suffixOf == p.Name {
			return true
		}
	}
	return false
}

// fits reports whether an integer literal bound, written in a pattern, is a
// value the sort of what is matched can hold. It is compared with exactly at
// run time, where a bit vector would wrap it into range, so a bound that does
// not fit is refused rather than narrowed.
func fits(e ast.Expr, s sort) bool {
	var v int64
	neg := false
	switch e := e.(type) {
	case *ast.IntLit:
		v = e.Value
	case *ast.UnaryExpr:
		lit, ok := e.Right.(*ast.IntLit)
		if !ok || e.Op != token.MINUS {
			// -(-128) is 128 at run time and -128 in eight bits.
			return s.isBool
		}
		v, neg = lit.Value, true
	default:
		return true
	}
	if s.isBool || !s.scalar() {
		return true
	}
	if neg {
		if !s.signed {
			return v == 0
		}
		return s.bits == 64 || v <= int64(1)<<(s.bits-1)
	}
	if s.bits == 64 {
		return !s.signed || v >= 0
	}
	if s.signed {
		return v < int64(1)<<(s.bits-1)
	}
	return v < int64(1)<<s.bits
}

// pattern translates what a pattern asks of a value — the condition under which
// it matches — and what it binds. A list pattern tests the constructors and
// names what it takes off with the selectors: those are total, so a condition
// that reads past the end of a list is false by its own tests before what it
// read matters.
func (t *translator) pattern(p ast.Pattern, v val, env scope) (string, []binding, error) {
	switch p := p.(type) {
	case *ast.WildcardPattern:
		return "true", nil, nil
	case *ast.BindPattern:
		b := v
		b.param = ""
		return "true", []binding{{p.Name, b}}, nil
	case *ast.LiteralPattern:
		if !fits(p.Value, v.sort) {
			return "", nil, unsup("a match pattern %s does not fit the type of what is matched", ast.ExprString(p.Value))
		}
		lit, err := t.expr(p.Value, env, &v.sort)
		if err != nil {
			return "", nil, err
		}
		if !lit.sort.equal(v.sort) {
			return "", nil, unsup("a match pattern %s is not of the type of what is matched", ast.ExprString(p.Value))
		}
		return eq(v, lit), nil, nil
	case *ast.RangePattern:
		if v.sort.isStr || v.sort.isBool || v.sort.isFloat || !v.sort.scalar() {
			return "", nil, unsup("a match range %s..%s over something that is not a number", ast.ExprString(p.Low), ast.ExprString(p.High))
		}
		if !fits(p.Low, v.sort) || !fits(p.High, v.sort) {
			return "", nil, unsup("a match range %s..%s has a bound that does not fit the type of what is matched", ast.ExprString(p.Low), ast.ExprString(p.High))
		}
		lo, err := t.expr(p.Low, env, &v.sort)
		if err != nil {
			return "", nil, err
		}
		hi, err := t.expr(p.High, env, &v.sort)
		if err != nil {
			return "", nil, err
		}
		ge, le := "bvuge", "bvule"
		if v.sort.signed {
			ge, le = "bvsge", "bvsle"
		}
		return fmt.Sprintf("(and (%s %s %s) (%s %s %s))", ge, v.term, lo.term, le, v.term, hi.term), nil, nil
	case *ast.TuplePattern:
		if !v.sort.isTuple() || len(v.elems) != len(p.Elems) {
			return "", nil, unsup("a tuple pattern of %d does not fit what is matched", len(p.Elems))
		}
		var conds []string
		var binds []binding
		for i, el := range p.Elems {
			c, bs, err := t.pattern(el, v.elems[i], env)
			if err != nil {
				return "", nil, err
			}
			conds = append(conds, c)
			binds = append(binds, bs...)
		}
		return and(conds...), binds, nil
	case *ast.ConstructorPattern:
		return t.ctorPattern(p, v, env)
	case *ast.ListPattern:
		if !v.sort.isList() {
			return "", nil, unsup("a list pattern does not fit what is matched")
		}
		s := v.sort
		var conds []string
		var binds []binding
		cur := v.term
		for _, el := range p.Elems {
			conds = append(conds, isCons(s, cur))
			c, bs, err := t.pattern(el, held(*s.elem, hd(s, cur)), env)
			if err != nil {
				return "", nil, err
			}
			conds = append(conds, c)
			binds = append(binds, bs...)
			cur = tl(s, cur)
		}
		if p.Rest == nil {
			conds = append(conds, isNil(s, cur))
			return and(conds...), binds, nil
		}
		rest := val{term: cur, sort: s}
		if len(p.Elems) > 0 {
			// What is left once an element is taken off is shorter than the
			// parameter, or than the list the parameter's rest already was.
			rest.suffixOf = v.param
			if rest.suffixOf == "" {
				rest.suffixOf = v.suffixOf
			}
		} else {
			rest.suffixOf = v.suffixOf
		}
		_, bs, err := t.pattern(p.Rest, rest, env)
		if err != nil {
			return "", nil, err
		}
		return and(conds...), append(binds, bs...), nil
	}
	return "", nil, unsup("a match pattern (%T) that is not a literal, a range, a list, a tuple or _ is not supported", p)
}

// match translates a match. An arm is reached only when no earlier one was.
//
// A match over a number or a bool has to end with an arm that matches
// everything. One that takes a list or a tuple apart covers every value
// without its guards, as the checker made sure, so its last arm is what is
// left when no earlier one matches: of the arms that cover, the first to match
// is taken, and if none before the last did, the last is it.
func (t *translator) match(e *ast.MatchExpr, env scope, hint *sort) (val, error) {
	subj, err := t.expr(e.Subject, env, nil)
	if err != nil {
		return val{}, err
	}
	structured := !subj.sort.scalar()
	type arm struct {
		cond string
		body val
	}
	var arms []arm
	saved := t.pc
	defer func() { t.pc = saved }()
	notBefore := "true"
	for _, a := range e.Arms {
		// The pattern is reached when no earlier arm was taken.
		t.pc = and(saved, notBefore)
		cond, binds, err := t.pattern(a.Pattern, subj, env)
		if err != nil {
			return val{}, err
		}
		armEnv := env.withAll(binds)
		if a.Guard != nil {
			// The guard is tested once its own pattern has matched.
			t.pc = and(saved, notBefore, cond)
			g, gerr := t.expr(a.Guard, armEnv, &boolSort)
			if gerr != nil {
				return val{}, gerr
			}
			cond = and(cond, g.term)
		}
		t.pc = and(saved, notBefore, cond)
		body, err := t.expr(a.Body, armEnv, hint)
		if err != nil {
			return val{}, err
		}
		arms = append(arms, arm{cond, body})
		notBefore = and(notBefore, fmt.Sprintf("(not %s)", cond))
	}
	if len(arms) == 0 || (!structured && arms[len(arms)-1].cond != "true") {
		return val{}, unsup("its match must end with an arm that matches everything (_)")
	}
	out := arms[len(arms)-1].body
	for i := len(arms) - 2; i >= 0; i-- {
		out = ite(arms[i].cond, arms[i].body, out)
	}
	return out, nil
}

func contains(xs []string, x string) bool {
	return slices.Contains(xs, x)
}
