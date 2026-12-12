package checker

import (
	"errors"
	"strconv"
	"strings"

	"github.com/135yshr/whisker/pkg/ast"
	"github.com/135yshr/whisker/pkg/prelude"
	"github.com/135yshr/whisker/pkg/types"
)

// This file is the checker's half of calling Go: a function of a package
// imported with `import go` is checked against the signature Go gives it, and its
// result takes the type the bridge gives what the function returns. Where
// nothing is known (no Go packages, a package that could not be read, a
// generic function) the call is left as it always was, to be answered when the
// program runs.

// goMember finds what the member expression m names in a Go package imported
// with `import go`, when that can be known.
func (c *Checker) goMember(m *ast.MemberExpr) (types.GoMember, bool) {
	id, ok := m.Object.(*ast.Ident)
	if !ok || c.goPackages == nil || c.bound(id.Name) || !c.goImports[id.Name] {
		return types.GoMember{}, false
	}
	path := c.info.ImportNames[id.Name]
	key := path + "\x00" + m.Member
	r, seen := c.goMembers[key]
	if !seen {
		member, err := c.goPackages.Member(path, m.Member)
		r = goMemberResult{member, err == nil, err}
		if c.goMembers == nil {
			c.goMembers = make(map[string]goMemberResult)
		}
		c.goMembers[key] = r
	}
	c.goMemberMissing(id.Name, m, r.err)
	return r.member, r.ok
}

type goMemberResult struct {
	member types.GoMember
	ok     bool
	err    error
}

// goMemberMissing refuses a member the package was read and does not have: a
// call of it could not be built. It is only done when WithGoMemberErrors asked
// for it, by a caller that does not generate code, which is where the missing
// name would be told otherwise. A package that could not be read leaves it
// undetermined, and the build reports why. The same mistake written twice at
// one place is told once.
func (c *Checker) goMemberMissing(pkg string, m *ast.MemberExpr, err error) {
	if !c.goMemberErrors || err == nil {
		return
	}
	// A package that could not be read is an error too: a caller that asks for
	// member errors is a gate, and does not pass what it could not look at.
	if errors.Is(err, types.ErrGoUnavailable) {
		why := strings.TrimPrefix(err.Error(), types.ErrGoUnavailable.Error())
		why = strings.TrimPrefix(why, ": ")
		msg := "Go package %q could not be read, so %s.%s cannot be checked"
		if why != "" {
			msg += ": " + strings.ReplaceAll(why, "%", "%%")
		}
		c.addError(m.Token.Pos, msg, c.info.ImportNames[pkg], pkg, m.Member)
		return
	}
	var miss *types.GoMemberError
	if !errors.As(err, &miss) {
		return
	}
	if len(miss.Candidates) > 0 {
		c.addError(m.Token.Pos, "Go package %q has several names for %s.%s (%s); write the one you mean as Go spells it",
			miss.Path, pkg, m.Member, strings.Join(miss.Candidates, ", "))
		return
	}
	c.addError(m.Token.Pos, "Go package %q has no member for %s.%s", miss.Path, pkg, m.Member)
}

// goFuncOf is the signature of the Go function a call names, and what to call
// it in a message.
func (c *Checker) goFuncOf(e *ast.CallExpr) (f *types.GoFunc, name string) {
	m, ok := e.Fn.(*ast.MemberExpr)
	if !ok {
		return nil, ""
	}
	member, ok := c.goMember(m)
	if !ok || member.Kind != types.GoFuncMember || member.Func == nil {
		return nil, ""
	}
	return member.Func, ast.ExprStringSpelled(e.Fn)
}

// checkPipedGoCall checks a pipe into a function of a Go package, `n |>
// lib.add`, as the call it is: the function is called with the value on the
// left as its one argument, so its arity and the type of that argument are
// checked as they are in `lib.add(n)`. A method of a Go value piped into is
// checked where its type is known, and is not this.
//
// It gives the type of the call, and nil when the piped function is not a Go
// function that is known.
func (c *Checker) checkPipedGoCall(e *ast.PipeExpr, m *ast.MemberExpr) types.Type {
	if _, isGoValue := goOwnerOf(c.typeOf(m.Object)); isGoValue {
		return nil
	}
	member, ok := c.goMember(m)
	if !ok || member.Kind != types.GoFuncMember || member.Func == nil {
		return nil
	}
	call := &ast.CallExpr{Token: m.Token, Fn: m}
	c.pipedInto[call] = e.Left
	defer delete(c.pipedInto, call)
	return c.checkGoCall(call, member.Func, ast.ExprStringSpelled(m), nil)
}

// resultType is the type Result[value, String].
func (c *Checker) resultType(value types.Type) types.Type {
	st, ok := c.info.SumTypes[prelude.Result]
	if !ok {
		return types.AnyType{}
	}
	st.Args = []types.Type{value, types.StringType{}}
	return st
}

// checkGoCall checks a call of a Go function against its signature, and gives
// the type of what it answers.
//
// recv is the Go value a method is called on, and nil for a function. A method
// with nothing of its own to answer returns its receiver when the program runs,
// so that is the type of the call.
func (c *Checker) checkGoCall(e *ast.CallExpr, f *types.GoFunc, name string, recv types.Type) types.Type {
	args := c.callArgs(e)
	var outAt []int
	for i, a := range args {
		if !isOutParam(a) {
			continue
		}
		outAt = append(outAt, i)
		if p, ok := f.ParamAt(i); ok && p.Out == nil {
			c.addError(a.Pos(), "%s argument %d: _ marks where a Go function writes its result, so the parameter has to be a pointer or any; this one is %s", name, i+1, p.Go)
		}
	}
	value, fails := f.Outcome(outAt...)
	if recv != nil && len(outAt) == 0 && len(f.Results) == 0 {
		value = recv
	}
	if fails {
		value = c.resultType(value)
	}
	lo, hi := f.Arity()
	switch {
	case len(args) < lo && hi == -1:
		c.addError(e.Token.Pos, "%s expects at least %s but got %d", name, plural(lo, "argument"), len(args))
		return value
	case len(args) < lo || (hi >= 0 && len(args) > hi):
		c.addError(e.Token.Pos, "%s expects %s but got %d", name, plural(lo, "argument"), len(args))
		return value
	}
	for i, a := range args {
		p, ok := f.ParamAt(i)
		if !ok || isOutParam(a) {
			continue
		}
		if got := c.typeOf(a); got != nil && !c.goFits(p, got) {
			c.addError(e.Token.Pos, "Argument %d: expected %s but got %s%s", i+1, p.Type, got, goArgNote(p.Type, got))
		}
	}
	return value
}

// goFits reports whether an argument of type got may be passed where the Go
// parameter p is. It follows what the bridge accepts when the call runs: a
// number goes where a float is asked for, a dict where a struct is, text
// where bytes are, and () where Go has a nil.
func (c *Checker) goFits(p types.GoParam, got types.Type) bool {
	if _, unit := types.Unwrap(got).(types.UnitType); unit && p.Nilable {
		return true
	}
	return goFitsType(p.Type, got)
}

func goFitsType(want, got types.Type) bool {
	want, got = types.Unwrap(want), types.Unwrap(got)
	if types.IsAny(want) || types.IsAny(got) {
		return true
	}
	if w, ok := want.(types.GoType); ok {
		// A pointer to a number or text goes where one is asked for, and so
		// does the number or text: the bridge makes the pointer.
		if w.Pointee != nil {
			if g, isGo := got.(types.GoType); isGo && g.Pointee != nil {
				return w.Equals(g)
			}
			return goFitsType(w.Pointee, got)
		}
		if g, isGo := got.(types.GoType); isGo {
			if w.Equals(g) {
				return true
			}
			if a, assigns := g.Members.(types.GoAssigner); assigns && a.AssignableTo(w) {
				return true
			}
		}
		if w.Repr != nil {
			return goFitsType(w.Repr, got)
		}
		// A dict stands for a struct, as it does when the program runs.
		_, isDict := got.(types.MapType)
		return isDict
	}
	if g, ok := got.(types.GoType); ok && g.Repr != nil {
		return goFitsType(want, g.Repr)
	}
	switch w := want.(type) {
	case types.FloatType:
		// An Int goes where a float is asked for; a UInt is converted first.
		switch got.(type) {
		case types.IntType, types.FloatType:
			return true
		}
		return false
	case types.ListType:
		// A tuple goes where Go wants a slice or an array, as a list does.
		if g, isTuple := got.(types.TupleType); isTuple {
			for _, e := range g.Elems {
				if !goFitsType(w.Elem, e) {
					return false
				}
			}
			return true
		}
		g, ok := got.(types.ListType)
		return ok && goFitsType(w.Elem, g.Elem)
	case types.MapType:
		g, ok := got.(types.MapType)
		return ok && goFitsType(w.Val, g.Val)
	}
	return want.Equals(got)
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

// checkGoConversion checks a call that writes a Go named type as a function,
// time.Duration(5): the number is converted to the type, as Go converts it
// (#325). It says whether the call is one, and then what its type is.
//
// The type is written the way Go spells it, so that a capital means a type, as it does everywhere else. A member of a
// package that is a type but is written the way a function would be
// (time.duration) is refused, with the spelling to write.
//
// A type that is read as nothing (a struct) has nothing to convert to, so
// calling it is refused here, with the words the build used to say after the
// fact. The argument is what the type is read as: an Int for a Duration, text
// for a type read as text; a Float is not an Int.
func (c *Checker) checkGoConversion(e *ast.CallExpr, m *ast.MemberExpr) (types.Type, bool) {
	member, ok := c.goMember(m)
	if !ok || member.Kind != types.GoTypeMember {
		return nil, false
	}
	written := ast.ExprStringSpelled(e.Fn)
	t := types.Unwrap(member.Type)
	if member.Type == nil || types.IsAny(t) {
		return types.AnyType{}, true
	}
	gt, isGo := t.(types.GoType)
	if !isGo || gt.Repr == nil {
		c.addError(e.Token.Pos, "%s is a Go type, not a value, so it cannot be used as one", written)
		return types.AnyType{}, true
	}
	args := c.callArgs(e)
	if m.Member != member.Name {
		shown := make([]string, len(args))
		for i, a := range args {
			shown[i] = ast.ExprStringSpelled(a)
		}
		id, _ := m.Object.(*ast.Ident)
		c.addError(e.Token.Pos, "%s is a Go type; write %s.%s(%s) to convert to it", written, id.Name, member.Name, strings.Join(shown, ", "))
		return gt, true
	}
	if len(args) != 1 {
		c.addError(e.Token.Pos, "%s converts one value but got %d", written, len(args))
		return gt, true
	}
	if got := c.typeOf(args[0]); got != nil && !goFitsType(gt, got) {
		c.addError(e.Token.Pos, "Cannot convert %s to %s, which is read as %s", c.typeName(got), c.typeName(gt), c.typeName(gt.Repr))
	}
	c.info.GoConversions[e] = true
	return gt, true
}

// goArgNote is what a Go argument error adds: the Go types two pointers point
// at, or, for a pointer given where something else is wanted, .deref().
func goArgNote(want, got types.Type) string {
	if note := pointeeNote(want, got); note != "" {
		return note
	}
	if note := goRuneNote(want, got); note != "" {
		return note
	}
	return derefNote(got)
}

// goRuneNote says how to rewrite a call that passes an Int where Go wants a
// rune, or a Rune where Go wants a number: Go's rune is a Rune here. A named
// Go type is read as what it is made of, as the argument check reads it.
func goRuneNote(want, got types.Type) string {
	want, got = types.Peel(want), types.Peel(got)
	switch {
	case isRune(want) && isNumber(got):
		return types.RuneWantedNote
	case isRune(got) && isNumber(want):
		return types.IntWantedNote
	}
	return ""
}

func isNumber(t types.Type) bool {
	switch types.Unwrap(t).(type) {
	case types.IntType, types.UIntType:
		return true
	}
	return false
}

// pointeeNote names the Go types two pointers point at when they differ, which
// their shared display (*int for *int and *int64) does not show.
func pointeeNote(want, got types.Type) string {
	w, wok := types.Unwrap(want).(types.GoType)
	g, gok := types.Unwrap(got).(types.GoType)
	if wok && gok && w.Pointee != nil && g.Pointee != nil && w.PointeeGo != g.PointeeGo {
		return "; the Go type pointed at is " + g.PointeeGo + ", not " + w.PointeeGo
	}
	return ""
}
