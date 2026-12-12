package interpreter

import (
	"errors"
	"fmt"
	"io"
	"reflect"

	"github.com/135yshr/whisker/pkg/ast"
	"github.com/135yshr/whisker/pkg/builtins"
	"github.com/135yshr/whisker/pkg/checker"
	"github.com/135yshr/whisker/pkg/token"
	"github.com/135yshr/whisker/pkg/types"
	"github.com/135yshr/whisker/runtime/rt"
)

// tailCallSignal carries the arguments of a call a function makes to itself
// in tail position (see checker.TypeInfo.TailCalls). callUserFunc answers it by
// running the body again with them, so the recursion takes no stack.
type tailCallSignal struct {
	Args []rt.Value
}

// returnSignal is used to implement a return via panic/recover.
type returnSignal struct {
	Value rt.Value
}

// stepLimitExceeded signals that the step limit was reached.
type stepLimitExceeded struct{}

// Interpreter executes a Whisker AST directly.
type Interpreter struct {
	globals    *Environment
	typeInfo   *checker.TypeInfo
	output     io.Writer
	structDefs map[string]*ast.StructStmt
	// variantSum names the sum type each variant constructor belongs to;
	// the variants are in structDefs as the structs they build.
	variantSum  map[string]string
	newTypeDefs map[string]*ast.NewTypeStmt
	funcDefs    map[string]*ast.FuncStmt
	// topLevelBindings names what a binding binds at the top level of the
	// program, known before any of it runs; see notYetBound.
	topLevelBindings map[string]bool
	stepCount        int64
	stepLimit        int64
	exitCode         int
	// depth is how deep the evaluation is: each user function being run,
	// one inside another, adds depthCallWeight, and each expression being
	// evaluated, one inside another, adds 1. depthLimit is how many calls may
	// be before the next one fails, so the budget is depthLimit calls' worth,
	// depthLimit * depthCallWeight. Go's own stack limit is fatal and cannot be
	// recovered from, so the interpreter has to stop first. Each Whisker call
	// takes about 2.7 KB of it (measured: a test binary survives about 260000
	// deep, because Go grows a stack by doubling and 1 GB is not reachable), and
	// the default budget is the playground's (10000 calls), well under it.
	depth      int
	depthLimit int
	// topLevelFuncs holds the declarations written at the top level.
	topLevelFuncs map[*ast.FuncStmt]bool
	// goPackages is what `import go` can reach; see SetGoPackages.
	goPackages GoPackages
	// goImports holds the Go packages the program has imported, by the name it
	// calls them: the alias if it gave one, the package's own name if not.
	goImports map[string]map[string]reflect.Value
	// goPaths is the import path of each name in goImports.
	goPaths map[string]string
	// goRuneShapes says where a Go rune sits in what a Go member answers, by
	// import path and Go name; see SetGoRuneShapes.
	goRuneShapes map[string]string
	// goRuneMethods is the same for methods; see SetGoRuneMethods.
	goRuneMethods map[string]string
	// goRuneParams says what the parameters of a Go function or method are, a
	// rune or an integer; see SetGoRuneParams.
	goRuneParams map[string]string
}

// GoPackages is the Go packages a program may reach, by import path: each
// package's exported names, by Go name, with their values.
type GoPackages = map[string]map[string]reflect.Value

// SetGoPackages says which Go packages `import go` can reach. With none, which is
// how an interpreter starts, every Go import is refused.
func (interp *Interpreter) SetGoPackages(p GoPackages) {
	interp.goPackages = p
}

// SetGoRuneShapes says where a Go rune sits in what a member of a Go package
// answers, by import path and Go name ("unicode.ToUpper": "r"), in the words of
// rt.Runes. Reflection cannot tell a rune from an int32, and the playground's
// checker knows nothing of Go's types, so this is what makes a rune a Rune
// there, as the checker's types do in a compiled program. A type the checker
// does know wins over it.
func (interp *Interpreter) SetGoRuneShapes(shapes map[string]string) {
	interp.goRuneShapes = shapes
}

// SetGoRuneMethods is SetGoRuneShapes for the methods of Go's named types, by
// the key rt.MethodKey makes of the value the method is called on.
func (interp *Interpreter) SetGoRuneMethods(shapes map[string]string) {
	interp.goRuneMethods = shapes
}

// SetGoRuneParams says, by the keys of SetGoRuneShapes and SetGoRuneMethods,
// which parameters of a Go function or method are a rune (r) and which an
// integer (i), the rest _. With it a call that gives an Int where Go wants a
// rune, or a Rune where it wants an integer, is refused when it is made, in the
// words the checker uses of a compiled program, which has the signatures to
// refuse it before it runs.
func (interp *Interpreter) SetGoRuneParams(kinds map[string]string) {
	interp.goRuneParams = kinds
}

// checkRuneArgs refuses an Int where Go wants a rune, and a Rune where it wants
// an integer.
func (interp *Interpreter) checkRuneArgs(key string, args []rt.Value) {
	kinds := interp.goRuneParams[key]
	for i, a := range args {
		if i >= len(kinds) {
			return
		}
		switch _, isRune := a.(*rt.Rune); {
		case kinds[i] == 'r' && !isRune && isInt(a):
			panic(rt.Defect("error: Argument %d: expected Rune but got %s%s", i+1, a.Type(), types.RuneWantedNote))
		case kinds[i] == 'i' && isRune:
			panic(rt.Defect("error: Argument %d: expected Int but got Rune%s", i+1, types.IntWantedNote))
		}
	}
}

func isInt(v rt.Value) bool {
	switch v.(type) {
	case *rt.Int, *rt.UInt:
		return true
	}
	return false
}

// goMethodRunes makes a Rune of what a method of a Go value answered where it
// answers a rune, by the table: the playground has no types of Go's to read.
func (interp *Interpreter) goMethodRunes(v, recv rt.Value, name string) rt.Value {
	if len(interp.goRuneMethods) == 0 {
		return v
	}
	if shape := interp.goRuneMethods[rt.MethodKey(recv, name)]; shape != "" {
		return rt.Runes(v, shape)
	}
	return v
}

// New creates a new Interpreter that writes output to w.
func New(w io.Writer) *Interpreter {
	return &Interpreter{
		globals:          NewEnvironment(),
		output:           w,
		structDefs:       make(map[string]*ast.StructStmt),
		variantSum:       make(map[string]string),
		newTypeDefs:      make(map[string]*ast.NewTypeStmt),
		funcDefs:         make(map[string]*ast.FuncStmt),
		topLevelFuncs:    make(map[*ast.FuncStmt]bool),
		topLevelBindings: make(map[string]bool),
		stepLimit:        10_000_000,
		depthLimit:       10_000,
	}
}

// depthCallWeight is what one call is worth in the depth, where an expression
// being evaluated inside another is worth 1. A call that sits inside deeply
// nested expressions stacks Go frames for each of them as well as its own, so
// the count has to see both: counting calls alone, a few thousand calls with a
// thousand levels around each overflow the stack under the limit (#321).
//
// How it was chosen. Frame sizes are from `go build -gcflags=-S`, the frames
// of a running recursion from runtime.Callers, and the stack a run really grew
// from runtime/metrics (/memory/classes/heap/stacks:bytes).
//   - An expression one level deeper stacks evalExpr, evalNode and the
//     evaluator of its kind: about 500 bytes, 600 at most (a pipe).
//   - An ordinary call, `1 + down(n - 1)` in an if else, stacks about 2.7 KB
//     and two levels of expression (the sum, the call), so it adds
//     depthCallWeight + 2 to the depth. A weight of 6 is what the bytes ask
//     for, but then 9000 calls do not fit a limit of 10000: they need
//     9000 * (weight + levels) <= 10000 * weight, so weight >= 9 * levels.
//   - 32 lets 9000 calls through with up to 3 levels of expression to each
//     (9000 * 35 = 315000 <= 320000, the playground's budget), which is every
//     recursion measured but a busy one, and not with 4. The program of #321
//     (900 levels around each call) stops at the limit with 128 MiB of stack
//     in use, where it used to overflow Go's 512 MiB.
//
// The cost of a larger weight is the stack a hostile program may spend before
// the limit: budget * 600 bytes at most, 192 MB at the default limit (10000
// calls, the playground's too). A larger limit has to lower the weight or
// accept that: at 100000 calls the budget is 3.2 million units, more than Go's
// 512 MiB of usable stack can hold if the widest expressions spend it all.
const depthCallWeight = 32

// SetDepthLimit sets how deeply user functions may call one another (0 or less
// means no limit beyond Go's own).
func (interp *Interpreter) SetDepthLimit(limit int) {
	interp.depthLimit = limit
}

// SetTypeInfo sets the checker type information (optional).
func (interp *Interpreter) SetTypeInfo(ti *checker.TypeInfo) {
	interp.typeInfo = ti
}

// SetStepLimit sets the maximum number of evaluation steps.
func (interp *Interpreter) SetStepLimit(limit int64) {
	interp.stepLimit = limit
}

// RunSafe executes the program and returns any error (including panics).
func (interp *Interpreter) RunSafe(prog *ast.Program) (err error) {
	defer func() {
		if r := recover(); r != nil {
			switch rec := r.(type) {
			case *rt.Violation:
				// A broken contract is a defect: the run stops with its report
				// and the status a compiled program would end with. There is no
				// process to end here, so the status is read with ExitCode and
				// the error says it was a defect, not an error.
				interp.exitCode = rt.ExitContract
				err = &ViolationError{Violation: rec}
			case stepLimitExceeded:
				err = fmt.Errorf("%s", rt.Located(
					fmt.Sprintf("error: step limit exceeded (%d steps)", interp.stepLimit)))
			default:
				// Prefixed with where the program was, the way a compiled one
				// reports a failure, so the same program reads the same either
				// side of the playground.
				switch v := r.(type) {
				case string:
					err = fmt.Errorf("%s", rt.Located(v))
				case rt.AssertionFailure:
					err = fmt.Errorf("%s", rt.Located(v.Message))
				default:
					err = fmt.Errorf("internal error: %v", r)
				}
			}
		}
	}()
	interp.Run(prog)
	return nil
}

// ViolationError is what RunSafe answers with when the program stopped at a
// broken contract. Its text is the report a compiled program prints, so that
// the same program says the same either side of the playground; the type is
// how a caller tells a defect from an error.
type ViolationError struct {
	Violation *rt.Violation
}

func (e *ViolationError) Error() string { return e.Violation.Report() }

// Failure is how a run that ended in an error or a defect is shown to the
// playground.
type Failure struct {
	// Message is what to print.
	Message string
	// Defect is set when the run stopped at a broken contract.
	Defect bool
	// Heading names a defect, to stand above its report wherever it is shown;
	// it is empty for an error.
	Heading string
}

// Describe says how a run's error is shown: its message as it is, and for a
// defect the heading its report stands under.
func Describe(err error) Failure {
	if _, defect := errors.AsType[*ViolationError](err); defect {
		return Failure{Message: err.Error(), Defect: true, Heading: defectHeading()}
	}
	return Failure{Message: err.Error()}
}

// defectHeading is the line a defect's report stands under.
func defectHeading() string {
	return "--- contract violated: the program stopped (status 3) ---"
}

// ExitCode reports the status the last run asked to end with. A run that
// reached the end on its own reports 0, as a process that ran out of statements
// does.
func (interp *Interpreter) ExitCode() int {
	return interp.exitCode
}

// Run executes the program. Panics propagate to the caller, except the one
// exit raises: a program asking to end is not a failure, so the run stops
// where it asked to and keeps whatever it printed on the way.
func (interp *Interpreter) Run(prog *ast.Program) {
	interp.stepCount = 0
	interp.exitCode = 0
	// A run that ended in a defect left the expressions it was in uncounted.
	interp.depth = 0
	// The playground runs one program after another in the same process, so a
	// position left over from the last one must not be reported against this.
	rt.Here("")
	interp.goImports = nil
	interp.goPaths = nil

	defer func() {
		if r := recover(); r != nil {
			sig, ok := r.(rt.ExitSignal)
			if !ok {
				panic(r)
			}
			interp.exitCode = sig.Code
		}
	}()

	// Every import is looked at before any statement runs, wherever it stands,
	// so a program that cannot run is refused whole rather than part-way, after
	// it has already printed something.
	for n := range ast.Preorder(prog) {
		if f, ok := n.(*ast.FetchStmt); ok {
			interp.importPackage(f)
		}
	}

	// Pass 1: collect declarations
	for _, stmt := range prog.Stmts {
		switch s := stmt.(type) {
		case *ast.StructStmt:
			if s.IsSum() {
				for _, v := range s.VariantStmts() {
					interp.structDefs[v.Name] = v
					interp.variantSum[v.Name] = s.Name
				}
				continue
			}
			interp.structDefs[s.Name] = s
		case *ast.NewTypeStmt:
			interp.newTypeDefs[s.Name] = s
		case *ast.FuncStmt:
			interp.registerFunc(s, interp.globals)
		case *ast.VarStmt:
			if s.Name != "_" {
				interp.topLevelBindings[s.Name] = true
			}
		case *ast.DestructStmt:
			for _, b := range ast.PatternBindings(s.Pattern) {
				interp.topLevelBindings[b.Name] = true
			}
		case *ast.AliasStmt:
			// type-level declarations, nothing to do at runtime
		}
	}

	// Pass 2: execute top-level statements
	for _, stmt := range prog.Stmts {
		switch stmt.(type) {
		case *ast.StructStmt, *ast.NewTypeStmt, *ast.FuncStmt,
			*ast.AliasStmt:
			continue
		}
		interp.execStmt(stmt, interp.globals)
	}
}

func (interp *Interpreter) checkStep() {
	interp.stepCount++
	if interp.stepCount > interp.stepLimit {
		panic(stepLimitExceeded{})
	}
}

// --- Statement Execution ---

func (interp *Interpreter) execStmt(stmt ast.Stmt, env *Environment) {
	// Record where the program is, so that a failure raised while this
	// statement runs can say where. Generated code makes the same note in the
	// same place, so both backends report a failure identically.
	//
	// Noted before the step limit is checked, because reaching the limit is
	// itself a failure worth a position — a program that will not stop is
	// exactly the one whose reader needs to know which line it is going round.
	if pos := stmt.Pos(); pos.Line != 0 {
		rt.Here(pos.String())
	}
	interp.checkStep()
	switch s := stmt.(type) {
	case *ast.VarStmt:
		v := interp.evalExpr(s.Value, env)
		if s.Name != "_" {
			env.Define(s.Name, v)
		}
	case *ast.DestructStmt:
		interp.destruct(s.Pattern, interp.evalExpr(s.Value, env), env)
	case *ast.ExprStmt:
		interp.evalExpr(s.Expr, env)
	case *ast.ReturnStmt:
		if interp.typeInfo != nil && interp.typeInfo.TailCalls[s] {
			// Every argument is worked out first, in this call's environment,
			// and only then does the next turn begin.
			call := s.Value.(*ast.CallExpr)
			args := make([]rt.Value, len(call.Args))
			for i, a := range call.Args {
				args[i] = interp.evalExpr(a, env)
			}
			panic(tailCallSignal{Args: args})
		}
		if m, ok := s.Value.(*ast.MatchExpr); ok && m.Tail {
			// Each arm returns on its own: whichever is taken ends the call.
			interp.execTailMatch(m, env)
		}
		var val rt.Value
		if s.Value != nil {
			val = interp.evalExpr(s.Value, env)
		} else {
			val = rt.NewUnit()
		}
		panic(returnSignal{Value: val})
	case *ast.IfStmt:
		interp.execIf(s, env)
	case *ast.FuncStmt:
		// Nested function definition
		interp.registerFunc(s, env)
	case *ast.FetchStmt:
		// Imports were dealt with, all of them, before the program began. One
		// that is met here stands where Pass 1 does not look, and is dealt with
		// the same way.
		interp.importPackage(s)
	default:
		// StructStmt, NewTypeStmt, etc. already handled in Pass 1
	}
}

func (interp *Interpreter) execBlock(stmts []ast.Stmt, env *Environment) {
	for _, stmt := range stmts {
		interp.execStmt(stmt, env)
	}
}

// condition works out a condition, which is a bool: a value of any other kind
// is a defect.
func (interp *Interpreter) condition(e ast.Expr, env *Environment) bool {
	return rt.Cond(interp.evalExpr(e, env))
}

func (interp *Interpreter) execIf(s *ast.IfStmt, env *Environment) {
	if interp.condition(s.Condition, env) {
		child := env.Child()
		interp.execBlock(s.Body, child)
	} else if len(s.ElseBody) > 0 {
		child := env.Child()
		interp.execBlock(s.ElseBody, child)
	}
}

// evalIfValue is an if written where a value is wanted: the value of the
// branch it takes, which is that branch's last expression. An if with no else
// whose condition fails has none, which is unit.
func (interp *Interpreter) evalIfValue(s *ast.IfStmt, env *Environment) rt.Value {
	if interp.condition(s.Condition, env) {
		return interp.evalValueBlock(s.Body, env.Child())
	}
	if len(s.ElseBody) > 0 {
		return interp.evalValueBlock(s.ElseBody, env.Child())
	}
	return rt.NewUnit()
}

// evalValueBlock runs a block and gives its last expression.
func (interp *Interpreter) evalValueBlock(stmts []ast.Stmt, env *Environment) rt.Value {
	for i, stmt := range stmts {
		if es, ok := stmt.(*ast.ExprStmt); ok && i == len(stmts)-1 {
			if pos := es.Pos(); pos.Line != 0 {
				rt.Here(pos.String())
			}
			interp.checkStep()
			return interp.evalExpr(es.Expr, env)
		}
		interp.execStmt(stmt, env)
	}
	return rt.NewUnit()
}

// --- Function Registration ---

func (interp *Interpreter) registerFunc(fn *ast.FuncStmt, env *Environment) {
	interp.funcDefs[fn.Name] = fn
	if env == interp.globals {
		interp.topLevelFuncs[fn] = true
	}
	captured := env
	fnVal := rt.NewFuncWithArity(fn.Name, len(fn.Params), func(args ...rt.Value) rt.Value {
		return interp.callUserFunc(fn, args, captured)
	})
	env.Define(fn.Name, fnVal)
}

// deepen adds weight to the depth, failing as a defect when that is more than
// the budget: depthLimit calls, each worth depthCallWeight.
func (interp *Interpreter) deepen(weight int) {
	if interp.depthLimit > 0 && interp.depth >= interp.depthLimit*depthCallWeight {
		failDepth(interp.depthLimit)
	}
	interp.depth += weight
}

// enter counts one more call running, failing it as a defect when that is more
// than the limit, and answers the depth to give back to leave. A lambda is
// counted as a function is, so recursion through one meets the limit too. Every
// enter is paired with a deferred leave.
func (interp *Interpreter) enter() int {
	before := interp.depth
	interp.deepen(depthCallWeight)
	return before
}

// leave sets the depth back to what it was before the call that enter counted.
// It is set, not counted down, because a panic that unwinds expressions on its
// way (a defect, or the `?` that leaves a function) does not count them down.
func (interp *Interpreter) leave(before int) { interp.depth = before }

func (interp *Interpreter) callUserFunc(fn *ast.FuncStmt, args []rt.Value, closure *Environment) rt.Value {
	// Where this call was made from, read before anything the function runs can
	// move the program: a precondition that fails is reported there.
	site := rt.TakeSite()
	if len(args) < len(fn.Params) {
		// Partial application: capture supplied args and return a new function
		captured := make([]rt.Value, len(args))
		copy(captured, args)
		remaining := len(fn.Params) - len(args)
		return rt.NewFuncWithArity(fn.Name, remaining, func(moreArgs ...rt.Value) rt.Value {
			allArgs := make([]rt.Value, 0, len(captured)+len(moreArgs))
			allArgs = append(allArgs, captured...)
			allArgs = append(allArgs, moreArgs...)
			return interp.callUserFunc(fn, allArgs, closure)
		})
	}

	before := interp.enter()
	defer interp.leave(before)
	inside := interp.depth

	// Where the call was made from. A call that comes back leaves the program
	// here rather than inside the function it returned from, so a failure later
	// in the same statement is not blamed on the callee's last line. A call that
	// fails never reaches the restore, which is what keeps a failure reported
	// against the line it happened on.
	caller := rt.Where()

	var result rt.Value
	for turn := true; turn; {
		turn = false
		// Each turn binds its arguments in an environment of its own, as a
		// call would, so a lambda made on one turn keeps what it saw.
		child := closure.Child()
		for i, p := range fn.Params {
			if i < len(args) {
				child.Define(p.Name, args[i])
			} else {
				child.Define(p.Name, rt.NewUnit())
			}
		}
		interp.checkRequires(fn, child, site)
		// A panic that is not ours is held, not raised again from the deferred
		// function: raising it there would leave this call's frames on the Go
		// stack and add to them at every level it passes, so a defect from deep
		// recursion would overflow the stack as it unwound. Raised after the
		// frames are gone, it costs nothing.
		var foreign any
		func() {
			defer func() {
				if r := recover(); r != nil {
					switch sig := r.(type) {
					case returnSignal:
						interp.depth = inside
						result = sig.Value
					case tailCallSignal:
						interp.depth = inside
						args = sig.Args
						turn = true
					default:
						foreign = r
					}
				}
			}()
			interp.execBlock(fn.Body, child)
		}()
		if foreign != nil {
			panic(foreign)
		}
	}

	if result == nil {
		result = rt.NewUnit()
	}
	// Held to its declared type first, so a mismatch is blamed on the line that
	// returned it; only a call that got through goes back to where it was
	// called from.
	result = interp.checkTypedReturn(fn, result)
	result = interp.checkEnsures(fn, closure, args, result)
	rt.Here(caller)
	return result
}

// resultName is the name the returned value is bound under while a function's
// ensures clauses are checked. No program can write it, so a binding the program
// calls result is never taken for the value.
const resultName = "\x00result"

// checkRequires holds a call's arguments, bound in env, to the function's
// preconditions. One that does not hold is a defect, reported at site, the call
// that broke it.
func (interp *Interpreter) checkRequires(fn *ast.FuncStmt, env *Environment, site string) {
	for _, e := range fn.Requires {
		interp.holds(e, env, func() {
			interp.violated(rt.KindRequires, fn, e, site, env)
		})
	}
}

// checkEnsures holds the value a function is about to return to its
// postconditions, with `result` bound to it. It answers the value itself; a
// clause that does not hold is a defect, reported at the function.
func (interp *Interpreter) checkEnsures(fn *ast.FuncStmt, closure *Environment, args []rt.Value, result rt.Value) rt.Value {
	if len(fn.Ensures) == 0 {
		return result
	}
	env := closure.Child()
	for i, p := range fn.Params {
		if i < len(args) {
			env.Define(p.Name, args[i])
		}
	}
	env.Define(resultName, result)
	for _, e := range fn.Ensures {
		interp.holds(e, env, func() {
			interp.violated(rt.KindEnsures, fn, e, fn.Pos().String(), env)
		})
	}
	return result
}

// holds evaluates one clause; when it is false it calls violated, which does
// not return.
func (interp *Interpreter) holds(e ast.Expr, env *Environment, violated func()) {
	if !rt.Cond(interp.evalExpr(e, env)) {
		violated()
	}
}

// resultWord is how Whisker writes the returned value in a clause.
func (interp *Interpreter) resultWord() string {
	return "result"
}

// violated reports a clause of fn that did not hold, as the compiled program
// does: the clause in the program's words, and the value of each name in it
// that the function has one for, in env.
func (interp *Interpreter) violated(kind string, fn *ast.FuncStmt, e ast.Expr, pos string, env *Environment) {
	params := make(map[string]bool, len(fn.Params))
	for _, p := range fn.Params {
		params[p.Name] = true
	}
	var kv []any
	for _, name := range ast.ClauseNames(e) {
		switch {
		case name == "result" && kind == rt.KindEnsures:
			kv = append(kv, interp.resultWord(), env.Get(resultName))
		case name == "self" && env.Has("self"):
			kv = append(kv, name, env.Get("self"))
		case params[name] && env.Has(name):
			kv = append(kv, name, env.Get(name))
		}
	}
	rt.Violated(kind, fn.Name, ast.ExprStringSpelled(e), pos, kv...)
}

// checkTypedReturn holds a fully native-typed function to its declared return
// type, as the compiled program does when it unboxes the result: a `match` with
// no matching arm, say, answers unit, which an `int` function cannot return.
// A value that is not of that type is a defect, as it is there.
func (interp *Interpreter) checkTypedReturn(fn *ast.FuncStmt, result rt.Value) rt.Value {
	if interp.typeInfo == nil {
		return result
	}
	// Only a top-level function has a typed signature in the compiled program; a
	// nested one is a boxed closure, and FuncTypes knows just the top-level
	// declarations — a nested `pick` must not be held to the outer `pick`'s type.
	if !interp.topLevelFuncs[fn] {
		return result
	}
	ft, ok := interp.typeInfo.FuncTypes[fn.Name]
	if !ok || !nativeSig(ft) {
		return result
	}
	var f *rt.Failure
	switch types.Unwrap(ft.Return).(type) {
	case types.IntType:
		_, f = rt.TryAsInt(result)
	case types.UIntType:
		_, f = rt.TryAsUInt(result)
	case types.FloatType:
		_, f = rt.TryAsFloat(result)
	case types.StringType:
		_, f = rt.TryAsString(result)
	case types.BoolType:
		_, f = rt.TryAsBool(result)
	}
	if f != nil {
		return rt.Defect("%s", f.Msg())
	}
	return result
}

func nativeSig(ft types.FuncType) bool {
	native := func(t types.Type) bool {
		switch types.Unwrap(t).(type) {
		case types.IntType, types.UIntType, types.FloatType, types.StringType, types.BoolType:
			return true
		}
		return false
	}
	if !native(ft.Return) {
		return false
	}
	for _, p := range ft.Params {
		if !native(p) {
			return false
		}
	}
	return true
}

// --- Expression Evaluation ---

// evalExpr counts itself in the depth: the expression it evaluates is one level
// deeper than the one that asked for it, and a level is worth one unit of the
// budget (see depthCallWeight). The count is made here and the evaluation is
// evalNode, so that no return in the switch can skip the way back up.
func (interp *Interpreter) evalExpr(expr ast.Expr, env *Environment) rt.Value {
	interp.deepen(1)
	v := interp.evalNode(expr, env)
	interp.depth -= 1
	return v
}

func (interp *Interpreter) evalNode(expr ast.Expr, env *Environment) rt.Value {
	interp.checkStep()
	switch e := expr.(type) {
	case *ast.IntLit:
		return rt.NewInt(e.Value)
	case *ast.UIntLit:
		return rt.NewUInt(e.Value)
	case *ast.RuneLit:
		return rt.NewRune(e.Value)
	case *ast.FloatLit:
		return rt.NewFloat(e.Value)
	case *ast.StringLit:
		return rt.NewString(e.Value)
	case *ast.BoolLit:
		return rt.NewBool(e.Value)
	case *ast.UnitLit:
		return rt.NewUnit()
	case *ast.Ident:
		// A binding takes the name in value position, so it is asked first;
		// only a name nothing has bound reaches the builtin. A top-level
		// binding has the name before its line has run, too. The one
		// exception is a name the checker found naming a builtin: a binding
		// the program makes later must not answer for it.
		if interp.typeInfo != nil && interp.typeInfo.BuiltinRefs[e] {
			if fn, ok := interp.builtinValue(e.Name); ok {
				return fn
			}
		}
		if !env.Has(e.Name) {
			if f, ok := interp.notYetBound(e.Name); ok {
				return f
			}
			if fn, ok := interp.builtinValue(e.Name); ok {
				return fn
			}
			if v, ok := interp.variantValue(e.Name); ok {
				return v
			}
		}
		return env.Get(e.Name)
	case *ast.ResultExpr:
		return env.Get(resultName)
	case *ast.UnaryExpr:
		return interp.evalUnary(e, env)
	case *ast.BinaryExpr:
		return interp.evalBinary(e, env)
	case *ast.CallExpr:
		return interp.evalCall(e, env)
	case *ast.LambdaExpr:
		return interp.evalLambda(e, env)
	case *ast.ListLit:
		return interp.evalList(e, env)
	case *ast.TupleLit:
		elems := make([]rt.Value, len(e.Elems))
		for i, el := range e.Elems {
			elems[i] = interp.evalExpr(el, env)
		}
		return rt.NewTuple(elems...)
	case *ast.MapLit:
		return interp.evalMap(e, env)
	case *ast.UpdateExpr:
		return interp.evalUpdate(e, env)
	case *ast.IndexExpr:
		return interp.evalIndex(e, env)
	case *ast.MemberExpr:
		return interp.evalMember(e, env)
	case *ast.PipeExpr:
		return interp.evalPipe(e, env)
	case *ast.MatchExpr:
		if e.Try != nil && e.Try.Exit {
			return interp.evalTry(e, env)
		}
		return interp.evalMatch(e, env)
	case *ast.IfStmt:
		return interp.evalIfValue(e, env)
	case *ast.BlockExpr:
		return interp.evalValueBlock(e.Stmts, env.Child())
	default:
		panic(rt.Defect("error: unsupported expression: %T", expr))
	}
}

func (interp *Interpreter) evalUnary(e *ast.UnaryExpr, env *Environment) rt.Value {
	right := interp.evalExpr(e.Right, env)
	switch e.Op {
	case token.MINUS:
		return rt.Negate(right)
	case token.NOT:
		return rt.Not(right)
	default:
		panic(rt.Defect("error: unsupported unary operator: %v", e.Op))
	}
}

func (interp *Interpreter) evalBinary(e *ast.BinaryExpr, env *Environment) rt.Value {
	// Short-circuit for AND/OR
	if e.Op == token.AND {
		if !interp.condition(e.Left, env) {
			return rt.NewBool(false)
		}
		return rt.NewBool(interp.condition(e.Right, env))
	}
	if e.Op == token.OR {
		if interp.condition(e.Left, env) {
			return rt.NewBool(true)
		}
		return rt.NewBool(interp.condition(e.Right, env))
	}

	left := interp.evalExpr(e.Left, env)
	right := interp.evalExpr(e.Right, env)

	switch e.Op {
	case token.COMPOSE_R:
		return rt.Compose(left, right)
	case token.COMPOSE_L:
		return rt.Compose(right, left)
	case token.PLUS:
		return rt.Add(left, right)
	case token.MINUS:
		return rt.Sub(left, right)
	case token.STAR:
		return rt.Mul(left, right)
	case token.SLASH:
		return rt.Div(left, right)
	case token.PERCENT:
		return rt.Mod(left, right)
	case token.EQ:
		return rt.Equal(left, right)
	case token.NEQ:
		return rt.NotEqual(left, right)
	case token.LT:
		return rt.LessThan(left, right)
	case token.GT:
		return rt.GreaterThan(left, right)
	case token.LTE:
		return rt.LessEqual(left, right)
	case token.GTE:
		return rt.GreaterEqual(left, right)
	default:
		panic(rt.Defect("error: unsupported binary operator: %v", e.Op))
	}
}

// --- Builtin Helpers ---

// builtinValue answers with a builtin named rather than called, as the value
// it has to be for anything holding a function to take it.
//
// It forwards to the same dispatch table a call goes through, so the builtin
// held as a value is the builtin — the arity check and the wording of its
// failure are the ones a direct call gets, and there is no second reading of
// what the name means to drift out of step.
func (interp *Interpreter) builtinValue(name string) (rt.Value, bool) {
	fn, ok := builtinTable[name]
	if !ok {
		return nil, false
	}
	// A builtin that is a value (a decoder constant) is read as that value.
	if b, _ := builtins.Lookup(name); b.Const {
		return b.Value, true
	}
	return rt.NewFunc(name, func(args ...rt.Value) rt.Value {
		return fn(interp, args)
	}), true
}

func requireArgs(name string, args []rt.Value, count int) {
	if len(args) != count {
		failArity(name, count, len(args))
	}
}

// builtinFn is what a builtin name does. The interpreter is handed along so
// that the few builtins with something to say — print writes to the run's
// captured output — can reach it; the rest ignore it.
type builtinFn func(interp *Interpreter, args []rt.Value) rt.Value

// builtinTable is every function a program can use without an import, keyed by the
// name it is written under.
//
// It is read off the one table in pkg/builtins, which names the runtime
// function each builtin is — the same function a compiled program calls — and
// how many arguments it takes. Only the few builtins with something of the
// interpreter's own to do are written here: print writes to the run's captured
// output, and exit leaves by panicking.
//
// The assertions are the very functions the compiled path calls, rather than
// a second reading of what they ought to mean: an assertion that fails panics
// with the AssertionFailure `whisker test` would print after FAIL. The
// playground has no test harness to report into, so it is left to end the
// program like any other.
//
// seed is the runtime's own function too, so that an argument which failed is
// passed on the way codegen passes it on (#151).
var builtinTable = func() map[string]builtinFn {
	table := make(map[string]builtinFn)
	for _, name := range builtins.Names() {
		b, _ := builtins.Lookup(name)
		table[name] = fromTable(b)
	}
	table["print"] = func(interp *Interpreter, args []rt.Value) rt.Value {
		return interp.builtinPrint(args)
	}
	table["exit"] = func(_ *Interpreter, args []rt.Value) rt.Value {
		code, fb := rt.ExitCode(args...)
		if fb != nil {
			return fb
		}
		panic(rt.ExitSignal{Code: code})
	}
	return table
}()

// fromTable wraps a builtin's runtime function, checking a fixed count before
// it is handed its arguments. A variadic builtin decides for itself.
func fromTable(b builtins.Builtin) builtinFn {
	return func(_ *Interpreter, args []rt.Value) rt.Value {
		if b.Const {
			// The checker refuses to call one; reached some other way, it is
			// still the value it names.
			return b.Value
		}
		if b.Arity != builtins.Variadic {
			requireArgs(b.Name, args, b.Arity)
		}
		return b.Run(args...)
	}
}

func (interp *Interpreter) dispatchBuiltin(name string, args []rt.Value) (rt.Value, bool) {
	fn, ok := builtinTable[name]
	if !ok {
		return nil, false
	}
	return fn(interp, args), true
}

// --- Call Expression ---

func (interp *Interpreter) evalCall(e *ast.CallExpr, env *Environment) rt.Value {
	// Handle member calls (method dispatch and stdlib)
	if member, ok := e.Fn.(*ast.MemberExpr); ok {
		return interp.evalMemberCall(e, member, e.Args, env)
	}

	// Evaluate arguments
	args := make([]rt.Value, len(e.Args))
	for i, a := range e.Args {
		args[i] = interp.evalExpr(a, env)
	}

	// A bare name here is resolved in one place, the same place a bare name
	// piped into is resolved. Two copies of that question is what let the
	// backends drift: the pipe's copy read the name as a variable and so could
	// not see a builtin at all.
	if ident, ok := e.Fn.(*ast.Ident); ok {
		interp.noteSite(ident, len(args))
		return interp.evalCallByName(ident, args, env)
	}

	// First-class function call (e.g. variable holding a Func)
	//
	// A callee that evaluated to a Failure is handed on, as the compiled
	// program's rt.Call does, rather than refused as something that cannot
	// be called: `[later][0]()` reached before `later := ...` has run has to say
	// that later is not bound yet, on both backends (#161).
	fnVal := interp.evalExpr(e.Fn, env)
	if f, ok := fnVal.(*rt.Failure); ok {
		return f
	}
	if fn, ok := fnVal.(*rt.Func); ok {
		return rt.Call(fn, args...)
	}
	return failNotCallable(fnVal)
}

// noteSite tells a function with a precondition where it is called from, now
// that the arguments are worked out, to report it if the call breaks it. It is
// the position of the name the call is written with, which is where the
// compiled program notes it too. A call that supplies fewer arguments than the
// function takes is a partial application: the function is not entered, and it
// is completed by a call through a function value, which is reported at the
// statement it is in.
func (interp *Interpreter) noteSite(ident *ast.Ident, nargs int) {
	if fn, has := interp.funcDefs[ident.Name]; has && len(fn.Requires) > 0 && nargs >= len(fn.Params) {
		rt.NoteSite(ident.Pos().String())
	}
}

func (interp *Interpreter) evalMemberCall(call *ast.CallExpr, member *ast.MemberExpr, rawArgs []ast.Expr, env *Environment) rt.Value {
	return interp.goRunes(interp.evalMemberCallPlain(member, rawArgs, env), call, member)
}

func (interp *Interpreter) evalMemberCallPlain(member *ast.MemberExpr, rawArgs []ast.Expr, env *Environment) rt.Value {
	// A Go package is looked for before any binding, as the compiled program
	// resolves the name.
	pkg, goPkg := interp.goPackageOf(member.Object)
	var obj rt.Value
	if !goPkg {
		// The receiver is worked out before the arguments, as the compiled
		// program does.
		obj = interp.evalExpr(member.Object, env)
	}
	args := make([]rt.Value, len(rawArgs))
	sawOut := false
	for i, a := range rawArgs {
		// _ is where a Go function writes its result: the bridge makes the
		// target.
		if id, ok := a.(*ast.Ident); ok && id.Name == "_" {
			args[i] = rt.Out()
			sawOut = true
			continue
		}
		args[i] = interp.evalExpr(a, env)
	}

	if goPkg {
		return interp.callGoMember(member, pkg, args)
	}

	if k, ok := obj.(*rt.Struct); ok {
		// _ only goes in a call to Go, and a field of a struct is not one.
		if sawOut {
			panic(rt.Defect("error: _ marks a Go out-parameter, so it only goes in a call to a Go function"))
		}
		// Struct field that is a function
		field := k.GetField(member.Member)
		if fn, ok := field.(*rt.Func); ok {
			return rt.Call(fn, args...)
		}
		return failMemberNotCallable(k.TypeName, member.Member)
	}

	// A method on a value held from Go.
	interp.checkRuneArgs(rt.MethodKey(obj, member.Member), args)
	return interp.goMethodRunes(rt.CallMember(obj, member.Member, args...), obj, member.Member)
}

// callGoMember calls a function of a Go package, which is how a call written
// as pkg.f(...) and a pipe into pkg.f both end.
func (interp *Interpreter) callGoMember(member *ast.MemberExpr, pkg map[string]reflect.Value, args []rt.Value) rt.Value {
	wrote := member.Object.(*ast.Ident).Name
	fn, name := interp.goMember(wrote, pkg, member.Member)
	if t, isType := goTypeMember(fn); isType {
		return convertToGoType(wrote+"."+member.Member, t, args)
	}
	if interp.goRuneParams != nil {
		interp.checkRuneArgs(interp.goPaths[wrote]+"."+name, args)
	}
	return rt.CallGo(wrote+"."+member.Member, fn.Interface(), args...)
}

// --- Lambda ---

func (interp *Interpreter) evalLambda(e *ast.LambdaExpr, env *Environment) rt.Value {
	captured := env
	arity := len(e.Params)
	evalWithArgs := func(args []rt.Value) rt.Value {
		before := interp.enter()
		defer interp.leave(before)
		child := captured.Child()
		for i, p := range e.Params {
			if i < len(args) {
				child.Define(p.Name, args[i])
			} else {
				child.Define(p.Name, rt.NewUnit())
			}
		}
		if e.Block == nil {
			return interp.evalLambdaExpr(e.Body, child)
		}
		return interp.evalLambdaBlock(e.Block, child)
	}
	return rt.NewFuncWithArity("lambda", arity, func(args ...rt.Value) rt.Value {
		if len(args) < arity {
			return rt.PartialApply(
				rt.NewFuncWithArity("lambda", arity, func(allArgs ...rt.Value) rt.Value {
					return evalWithArgs(allArgs)
				}),
				args...,
			)
		}
		return evalWithArgs(args)
	})
}

// evalLambdaExpr runs a lambda whose body is one expression. A `?` in it
// returns from the lambda.
func (interp *Interpreter) evalLambdaExpr(body ast.Expr, env *Environment) (result rt.Value) {
	var foreign any
	inside := interp.depth
	func() {
		defer func() {
			if r := recover(); r != nil {
				if sig, ok := r.(returnSignal); ok {
					interp.depth = inside
					result = sig.Value
				} else {
					foreign = r
				}
			}
		}()
		if pos := body.Pos(); pos.Line != 0 {
			rt.Here(pos.String())
		}
		result = interp.evalExpr(body, env)
	}()
	if foreign != nil {
		panic(foreign)
	}
	return result
}

// evalLambdaBlock runs a block-bodied lambda. A trailing expression statement
// is the result, mirroring the single-expression form; otherwise the value is
// whatever `return` returned, or unit.
func (interp *Interpreter) evalLambdaBlock(stmts []ast.Stmt, env *Environment) rt.Value {
	var result rt.Value
	var foreign any
	inside := interp.depth
	func() {
		defer func() {
			if r := recover(); r != nil {
				if sig, ok := r.(returnSignal); ok {
					interp.depth = inside
					result = sig.Value
				} else {
					foreign = r
				}
			}
		}()
		for i, stmt := range stmts {
			if exprStmt, ok := stmt.(*ast.ExprStmt); ok && i == len(stmts)-1 {
				if pos := exprStmt.Pos(); pos.Line != 0 {
					rt.Here(pos.String())
				}
				result = interp.evalExpr(exprStmt.Expr, env)
				return
			}
			interp.execStmt(stmt, env)
		}
	}()
	if foreign != nil {
		panic(foreign)
	}

	if result != nil {
		return result
	}
	return rt.NewUnit()
}

// --- Collections ---

func (interp *Interpreter) evalList(e *ast.ListLit, env *Environment) rt.Value {
	items := make([]rt.Value, len(e.Items))
	for i, item := range e.Items {
		items[i] = interp.evalExpr(item, env)
	}
	return rt.NewList(items...)
}

func (interp *Interpreter) evalMap(e *ast.MapLit, env *Environment) rt.Value {
	items := make(map[string]rt.Value, len(e.Keys))
	for i := range e.Keys {
		key := interp.evalExpr(e.Keys[i], env)
		val := interp.evalExpr(e.Vals[i], env)
		items[rt.AsString(key)] = val
	}
	return rt.NewMap(items)
}

// evalUpdate is { base | f: v }. It is a method of its own, not a case of
// evalExpr, so that evalExpr's frame stays as small as it was: the depth limit
// is counted in frames.
func (interp *Interpreter) evalUpdate(e *ast.UpdateExpr, env *Environment) rt.Value {
	base := interp.evalExpr(e.Base, env)
	names := make([]string, len(e.Fields))
	vals := make([]rt.Value, len(e.Fields))
	for i, f := range e.Fields {
		names[i] = f.Name
		vals[i] = interp.evalExpr(f.Value, env)
	}
	return rt.UpdateStruct(base, names, vals...)
}

func (interp *Interpreter) evalIndex(e *ast.IndexExpr, env *Environment) rt.Value {
	left := interp.evalExpr(e.Left, env)
	index := interp.evalExpr(e.Index, env)

	return rt.Index(left, index)
}

// --- Member Access ---

func (interp *Interpreter) evalMember(e *ast.MemberExpr, env *Environment) rt.Value {
	if pkg, ok := interp.goPackageOf(e.Object); ok {
		// Something a Go package holds rather than does: read it if Whisker has a
		// shape for it, hold it if not.
		wrote := e.Object.(*ast.Ident).Name
		member, _ := interp.goMember(wrote, pkg, e.Member)
		if _, isType := goTypeMember(member); isType {
			panic(rt.Defect("error: %s.%s is a Go type, not a value, so it cannot be used as one", wrote, e.Member))
		}
		return interp.goRunes(rt.FromGo(member.Interface()), e, e)
	}
	obj := interp.evalExpr(e.Object, env)
	// A member read rather than called is the same question in both backends,
	// so it is the same answer: what a struct holds, or the method bound to it.
	got := interp.goRunes(rt.GetMember(obj, e.Member), e, e)
	key := rt.MethodKey(obj, e.Member)
	if shape := interp.goRuneMethods[key]; shape != "" {
		// A method held as a value answers what it answers when it is called;
		// a field of a Go record holds what the table says it holds.
		f, ok := got.(*rt.Func)
		if !ok {
			return rt.Runes(got, shape)
		}
		got = rt.Runes(f, "F("+shape+")")
	}
	// And it takes what it takes when it is called: its arguments are
	// checked as those of a call written out are.
	if f, ok := got.(*rt.Func); ok && interp.goRuneParams[key] != "" {
		return rt.NewFuncWithArity(f.Name, f.Arity, func(args ...rt.Value) rt.Value {
			interp.checkRuneArgs(key, args)
			return f.Fn(args...)
		})
	}
	return got
}

// --- Pipe ---

func (interp *Interpreter) evalPipe(e *ast.PipeExpr, env *Environment) rt.Value {
	left := interp.evalExpr(e.Left, env)

	// x |=| f(y) → f(x, y)
	if call, ok := e.Right.(*ast.CallExpr); ok {
		args := make([]rt.Value, 0, len(call.Args)+1)
		args = append(args, left)
		member, _ := call.Fn.(*ast.MemberExpr)
		pkg, goPkg := interp.goPackageOfMember(member)
		for _, a := range call.Args {
			// _ is where a Go function writes its result, here as in a call.
			if id, ok := a.(*ast.Ident); ok && goPkg && id.Name == "_" {
				args = append(args, rt.Out())
				continue
			}
			args = append(args, interp.evalExpr(a, env))
		}
		if goPkg {
			return interp.goRunes(interp.callGoMember(member, pkg, args), e, member)
		}

		// Handle ident call
		if ident, ok := call.Fn.(*ast.Ident); ok {
			interp.noteSite(ident, len(args))
			return interp.evalCallByName(ident, args, env)
		}

		// A Failure target is handed on, as evalCall does.
		fnVal := interp.evalExpr(call.Fn, env)
		if f, ok := fnVal.(*rt.Failure); ok {
			return f
		}
		if fn, ok := fnVal.(*rt.Func); ok {
			return rt.Call(fn, args...)
		}
		panic(rt.Defect("error: pipe target is not callable"))
	}

	// x |=| f → f(x).
	//
	// A bare name here is resolved the way a name in a call position is, not as
	// a variable read: a builtin is a builtin whether it is called or piped
	// into, and so is a struct or newtype constructor. Reading it as a variable
	// is what made `nums |=| print` — the form the tutorial teaches throughout —
	// die with "undefined variable print", because a builtin lives in the call
	// dispatch and never in the environment.
	if ident, ok := e.Right.(*ast.Ident); ok {
		interp.noteSite(ident, 1)
		return interp.evalCallByName(ident, []rt.Value{left}, env)
	}

	if member, ok := e.Right.(*ast.MemberExpr); ok {
		if pkg, goPkg := interp.goPackageOfMember(member); goPkg {
			return interp.goRunes(interp.callGoMember(member, pkg, []rt.Value{left}), e, member)
		}
	}

	// A Failure target is handed on, as evalCall does.
	fnVal := interp.evalExpr(e.Right, env)
	if f, ok := fnVal.(*rt.Failure); ok {
		return f
	}
	if fn, ok := fnVal.(*rt.Func); ok {
		return rt.Call(fn, left)
	}
	return failNotCallable(fnVal)
}

func (interp *Interpreter) evalCallByName(ident *ast.Ident, args []rt.Value, env *Environment) rt.Value {
	name := ident.Name

	// A name a binding has taken over reaches that binding, and neither the
	// builtin nor the constructor it is named after. Both backends used to
	// answer from their own tables first, leaving `upper := fn(s) {...}`
	// unreachable (#154); the checker settles it once, in the scope the call
	// was written in, and codegen reads the same answer.
	if interp.typeInfo == nil || !interp.typeInfo.TakenByBinding[ident] {
		if val, ok := interp.dispatchBuiltin(name, args); ok {
			return val
		}

		// Struct constructor
		if ks, ok := interp.structDefs[name]; ok {
			return interp.construct(ks, args)
		}

		// Newtype constructor
		if _, ok := interp.newTypeDefs[name]; ok {
			return rt.NewStruct(name, []string{"value"}, args...)
		}
	}

	if env.Has(name) {
		fnVal := env.Get(name)
		if fn, ok := fnVal.(*rt.Func); ok {
			return rt.Call(fn, args...)
		}
		return failNotCallable(fnVal)
	}

	if f, ok := interp.notYetBound(name); ok {
		return f
	}

	return failUndefinedFunc(name)
}

// notYetBound answers a name that a top-level binding binds but that has not
// been bound yet, because the program reached it before the binding's line
// ran — from a function called too early, or from the top level above it.
//
// The name is defined, further down, so saying it is undefined sent the reader
// looking for a missing declaration rather than at the order of the lines, and
// a call said "undefined function" where the compiled program said "undefined
// variable" (#161). The compiled program starts every top-level binding as
// this placeholder, so it is a value here too.
//
// It is asked only once the environment has nothing under the name: anything
// bound in the meantime, at any depth, is what the name reaches.
func (interp *Interpreter) notYetBound(name string) (rt.Value, bool) {
	if !interp.topLevelBindings[name] {
		return nil, false
	}
	return rt.Defect("error: %s is used before it is bound", name), true
}

// --- Try ---

// evalTry works out the exit form of `x?` and `x ? f`: the value inside the Ok
// (or the Some) x holds, or, when x is an Err (or a None), the end of the
// program (or the test) with the error reported, which is f of it for `x ? f`.
// A `?` in a function is an ordinary match (see pkg/desugar).
func (interp *Interpreter) evalTry(e *ast.MatchExpr, env *Environment) rt.Value {
	v := interp.evalExpr(e.Subject, env)
	if rt.TryIsErr(v) {
		if e.Try.Map != nil {
			rt.TryEnd(rt.TryMapped(v, interp.evalExpr(e.Try.Map, env)))
		}
		rt.TryEnd(rt.TryError(v))
	}
	return rt.TryValue(v)
}

// --- Pattern Match ---

func (interp *Interpreter) evalMatch(e *ast.MatchExpr, env *Environment) rt.Value {
	subject := interp.evalExpr(e.Subject, env)
	for _, arm := range e.Arms {
		// An arm's bindings belong to that arm alone.
		armEnv := env
		if len(ast.PatternBindings(arm.Pattern)) > 0 {
			armEnv = env.Child()
		}
		if !interp.matchPattern(subject, arm.Pattern, armEnv) {
			continue
		}
		if arm.Guard != nil && !interp.condition(arm.Guard, armEnv) {
			continue
		}
		return interp.evalExpr(arm.Body, armEnv)
	}
	return rt.NoArm()
}

// execTailMatch runs the arm of a match that a function returns. The arm's
// statements end in a return, which leaves the function by the signal a return
// raises, so this comes back only when no arm was taken.
func (interp *Interpreter) execTailMatch(e *ast.MatchExpr, env *Environment) {
	subject := interp.evalExpr(e.Subject, env)
	for _, arm := range e.Arms {
		armEnv := env.Child()
		if !interp.matchPattern(subject, arm.Pattern, armEnv) {
			continue
		}
		if arm.Guard != nil && !interp.condition(arm.Guard, armEnv) {
			continue
		}
		interp.execBlock(arm.Tail, armEnv)
		// The arm's statements end in a return, which has left by now.
		panic(returnSignal{Value: rt.NewUnit()})
	}
	panic(rt.NoArm())
}

// matchPattern tests subject against a pattern, defining what the pattern
// binds in env as it goes.
func (interp *Interpreter) matchPattern(subject rt.Value, pattern ast.Pattern, env *Environment) bool {
	switch p := pattern.(type) {
	case *ast.WildcardPattern:
		return true
	case *ast.BindPattern:
		env.Define(p.Name, subject)
		return true
	case *ast.LiteralPattern:
		patternVal := interp.evalExpr(p.Value, env)
		return rt.MatchValue(subject, patternVal)
	case *ast.RangePattern:
		return rt.MatchRangeValue(subject, interp.evalExpr(p.Low, env), interp.evalExpr(p.High, env))
	case *ast.ConstructorPattern:
		if !rt.MatchConstructor(subject, p.Name, len(p.Args)) {
			return false
		}
		for i, a := range p.Args {
			if !interp.matchPattern(rt.ConstructorField(subject, i), a, env) {
				return false
			}
		}
		return true
	case *ast.ListPattern:
		if !rt.MatchList(subject, len(p.Elems), p.Rest != nil) {
			return false
		}
		for i, a := range p.Elems {
			if !interp.matchPattern(rt.ListElem(subject, i), a, env) {
				return false
			}
		}
		if p.Rest != nil {
			return interp.matchPattern(rt.ListRest(subject, len(p.Elems)), p.Rest, env)
		}
		return true
	case *ast.TuplePattern:
		if !rt.MatchTuple(subject, len(p.Elems)) {
			return false
		}
		for i, a := range p.Elems {
			if !interp.matchPattern(rt.TupleElem(subject, i), a, env) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// destruct binds what a tuple binding names: each name to its element, nested
// tuples taken apart in turn. A value that is not a tuple of the size the
// pattern writes is a defect, which the checker rules out where it knows the
// type.
func (interp *Interpreter) destruct(pat ast.Pattern, v rt.Value, env *Environment) {
	switch p := pat.(type) {
	case *ast.BindPattern:
		env.Define(p.Name, v)
	case *ast.TuplePattern:
		v = rt.TupleOf(v, len(p.Elems))
		for i, e := range p.Elems {
			interp.destruct(e, rt.TupleElem(v, i), env)
		}
	}
}

// construct builds a struct, or a variant of a sum type, from its arguments.
func (interp *Interpreter) construct(ks *ast.StructStmt, args []rt.Value) rt.Value {
	fieldNames := make([]string, len(ks.Fields))
	for i, f := range ks.Fields {
		fieldNames[i] = f.Name
	}
	if sum, ok := interp.variantSum[ks.Name]; ok {
		return rt.NewVariant(sum, ks.Name, fieldNames, args...)
	}
	return rt.NewStruct(ks.Name, fieldNames, args...)
}

// variantValue answers a variant named rather than called: one with no fields
// is the value itself, and one with fields is the function that builds it.
func (interp *Interpreter) variantValue(name string) (rt.Value, bool) {
	if _, ok := interp.variantSum[name]; !ok {
		return nil, false
	}
	ks := interp.structDefs[name]
	if len(ks.Fields) == 0 {
		return interp.construct(ks, nil), true
	}
	return rt.NewFuncWithArity(name, len(ks.Fields), func(args ...rt.Value) rt.Value {
		return interp.construct(ks, args)
	}), true
}

// --- Builtin print (output capture) ---

func (interp *Interpreter) builtinPrint(args []rt.Value) rt.Value {
	parts := make([]string, len(args))
	for i, v := range args {
		parts[i] = v.String()
	}
	for i, p := range parts {
		if i > 0 {
			fmt.Fprint(interp.output, " ")
		}
		fmt.Fprint(interp.output, p)
	}
	fmt.Fprintln(interp.output)
	return rt.NewUnit()
}

// importAsWritten says an import back the way Whisker writes it: `import go
// name "path"`.
func (interp *Interpreter) importAsWritten(s *ast.FetchStmt, spec string) string {
	what := "import "
	if s.Go {
		what += "go "
	}
	if s.Alias != "" {
		what += s.Alias + " "
	}
	return what + fmt.Sprintf("%q", spec)
}

// The failures below are kept out of the callers on purpose: a call frame that
// carries the arguments of a message is larger for every call made, and the
// depth limit counts on frames being small.

//go:noinline
func failDepth(limit int) {
	rt.Defect("error: recursion depth exceeded (%d calls deep)", limit)
}

//go:noinline
func failNotCallable(v rt.Value) rt.Value {
	return rt.Defect("error: %s is not callable", v.Type())
}

//go:noinline
func failMemberNotCallable(typeName, member string) rt.Value {
	return rt.Defect("error: %s.%s is not callable", typeName, member)
}

//go:noinline
func failUndefinedFunc(name string) rt.Value {
	return rt.Defect("error: undefined function %s", name)
}

//go:noinline
func failArity(name string, want, got int) {
	rt.Defect("error: %s requires %d argument(s), got %d", name, want, got)
}

// goRunes makes a Rune of what Go answered where a rune is. The checker's type
// of the expression says so when it knows one (the same types.RuneShape the
// generator uses); when it knows nothing of Go, as the playground's does not,
// the table of Go's own declarations does.
func (interp *Interpreter) goRunes(v rt.Value, at ast.Expr, member *ast.MemberExpr) rt.Value {
	shape := ""
	if interp.typeInfo != nil {
		if t := interp.typeInfo.ExprTypes[at]; t != nil && !types.IsAny(t) {
			shape = types.RuneShape(t)
			if shape == "" {
				return v
			}
		}
	}
	if shape == "" && member != nil {
		if id, ok := member.Object.(*ast.Ident); ok {
			if path, ok := interp.goPaths[id.Name]; ok {
				// Keyed by the name the member finds, which a name written
				// in another case is not spelled as.
				if _, name, problem := lookupGoMember(interp.goImports[id.Name], member.Member); problem == "" {
					shape = interp.goRuneShapes[path+"."+name]
				}
			}
		}
	}
	if shape == "" {
		return v
	}
	return rt.Runes(v, shape)
}
