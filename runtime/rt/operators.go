package rt

// Add performs addition on same-type operands only.
// int+int→int, float+float→float, string+string→string.
func Add(a, b Value) Value {
	switch a := a.(type) {
	case *Int:
		if b, ok := b.(*Int); ok {
			return carry(NewInt(AddInt(a.Val, b.Val)), a, b)
		}
	case *UInt:
		if b, ok := b.(*UInt); ok {
			return carry(NewUInt(AddUInt(a.Val, b.Val)), a, b)
		}
	case *Float:
		if b, ok := b.(*Float); ok {
			return carry(NewFloat(a.Val+b.Val), a, b)
		}
	case *String:
		if b, ok := b.(*String); ok {
			return carry(NewString(a.Val+b.Val), a, b)
		}
	}
	return Defect("error: Cannot add %s and %s", a.Type(), b.Type())
}

// Sub performs subtraction on same-type operands only.
// int-int→int, float-float→float.
func Sub(a, b Value) Value {
	switch a := a.(type) {
	case *Int:
		if b, ok := b.(*Int); ok {
			return carry(NewInt(SubInt(a.Val, b.Val)), a, b)
		}
	case *UInt:
		if b, ok := b.(*UInt); ok {
			return carry(NewUInt(SubUInt(a.Val, b.Val)), a, b)
		}
	case *Float:
		if b, ok := b.(*Float); ok {
			return carry(NewFloat(a.Val-b.Val), a, b)
		}
	}
	return Defect("error: Cannot subtract %s and %s", a.Type(), b.Type())
}

// Mul performs multiplication on same-type operands only.
// int*int→int, float*float→float.
func Mul(a, b Value) Value {
	switch a := a.(type) {
	case *Int:
		if b, ok := b.(*Int); ok {
			return carry(NewInt(MulInt(a.Val, b.Val)), a, b)
		}
	case *UInt:
		if b, ok := b.(*UInt); ok {
			return carry(NewUInt(MulUInt(a.Val, b.Val)), a, b)
		}
	case *Float:
		if b, ok := b.(*Float); ok {
			return carry(NewFloat(a.Val*b.Val), a, b)
		}
	}
	return Defect("error: Cannot multiply %s and %s", a.Type(), b.Type())
}

// Div performs division on same-type operands only.
// int/int→int, float/float→float.
func Div(a, b Value) Value {
	switch a := a.(type) {
	case *Int:
		if b, ok := b.(*Int); ok {
			return carry(NewInt(DivInt(a.Val, b.Val)), a, b)
		}
	case *UInt:
		if b, ok := b.(*UInt); ok {
			return carry(NewUInt(DivUInt(a.Val, b.Val)), a, b)
		}
	case *Float:
		if b, ok := b.(*Float); ok {
			if b.Val == 0 {
				return Defect("error: Division by zero")
			}
			return carry(NewFloat(a.Val/b.Val), a, b)
		}
	}
	return Defect("error: Cannot divide %s and %s", a.Type(), b.Type())
}

// Mod performs modulo on integers only.
func Mod(a, b Value) Value {
	if ai, aok := a.(*Int); aok {
		if bi, bok := b.(*Int); bok {
			return carry(NewInt(ModInt(ai.Val, bi.Val)), ai, bi)
		}
	}
	if au, aok := a.(*UInt); aok {
		if bu, bok := b.(*UInt); bok {
			return carry(NewUInt(ModUInt(au.Val, bu.Val)), au, bu)
		}
	}
	return Defect("error: Cannot modulo %s and %s", a.Type(), b.Type())
}

// Negate negates a value.
func Negate(v Value) Value {
	switch v := v.(type) {
	case *Int:
		return carry(NewInt(NegInt(v.Val)), v, v)
	case *Float:
		return carry(NewFloat(-v.Val), v, v)
	case *UInt:
		return Defect("error: Cannot negate %s, an unsigned integer has no negative", v.Type())
	default:
		return Defect("error: Cannot negate %s", v.Type())
	}
}

// Not performs logical NOT. Only a bool can be negated.
func Not(v Value) Value {
	return NewBool(!Cond(v))
}

// Equal checks equality between same-type operands. The unit value is equal
// only to itself, and comparing it to a value of another type answers false
// rather than failing: a value that came from Go or from JSON may be () where
// the program expected something else.
func Equal(a, b Value) Value {
	_, aNil := a.(*UnitValue)
	_, bNil := b.(*UnitValue)
	if aNil || bNil {
		return NewBool(aNil && bNil)
	}
	switch a := a.(type) {
	case *Int:
		if b, ok := b.(*Int); ok {
			return NewBool(a.Val == b.Val)
		}
	case *UInt:
		if b, ok := b.(*UInt); ok {
			return NewBool(a.Val == b.Val)
		}
	case *Rune:
		if b, ok := b.(*Rune); ok {
			return NewBool(a.Val == b.Val)
		}
	case *Float:
		if b, ok := b.(*Float); ok {
			return NewBool(a.Val == b.Val)
		}
	case *String:
		if b, ok := b.(*String); ok {
			return NewBool(a.Val == b.Val)
		}
	case *Bool:
		if b, ok := b.(*Bool); ok {
			return NewBool(a.Val == b.Val)
		}
	case *List:
		if b, ok := b.(*List); ok {
			return NewBool(listEqual(a, b))
		}
	case *Tuple:
		if b, ok := b.(*Tuple); ok {
			return NewBool(tupleEqual(a, b))
		}
	case *Failure:
		// Only a handled Failure reaches here: it is an ordinary value.
		if b, ok := b.(*Failure); ok {
			return NewBool(a.Msg() == b.Msg())
		}
	case *Struct:
		if b, ok := b.(*Struct); ok {
			return NewBool(structEqual(a, b))
		}
	}
	return Defect("error: Cannot compare %s and %s", a.Type(), b.Type())
}

func listEqual(a, b *List) bool {
	if len(a.Items) != len(b.Items) {
		return false
	}
	for i := range a.Items {
		r := Equal(a.Items[i], b.Items[i])
		if !r.(*Bool).Val {
			return false
		}
	}
	return true
}

func structEqual(a, b *Struct) bool {
	if a.TypeName != b.TypeName {
		// Two variants of one sum type are simply unequal: telling them apart
		// is the question being asked.
		if a.Sum != "" && a.Sum == b.Sum {
			return false
		}
		// Two different newtypes are simply unequal; two different structs (or a
		// struct and a newtype) are not comparable at all.
		if a.isWrapper() && b.isWrapper() {
			return false
		}
		Defect("error: Cannot compare %s and %s", a.TypeName, b.TypeName)
		return false
	}
	if len(a.FieldNames) != len(b.FieldNames) {
		return false
	}
	for _, name := range a.FieldNames {
		r := Equal(a.Fields[name], b.Fields[name])
		if !r.(*Bool).Val {
			return false
		}
	}
	return true
}

// NotEqual checks inequality between same-type operands only.
func NotEqual(a, b Value) Value {
	r := Equal(a, b)
	if f, ok := r.(*Failure); ok {
		return f
	}
	return NewBool(!r.(*Bool).Val)
}

// LessThan performs less-than comparison on same-type operands only.
func LessThan(a, b Value) Value {
	switch a := a.(type) {
	case *Int:
		if b, ok := b.(*Int); ok {
			return NewBool(a.Val < b.Val)
		}
	case *UInt:
		if b, ok := b.(*UInt); ok {
			return NewBool(a.Val < b.Val)
		}
	case *Rune:
		if b, ok := b.(*Rune); ok {
			return NewBool(a.Val < b.Val)
		}
	case *Float:
		if b, ok := b.(*Float); ok {
			return NewBool(a.Val < b.Val)
		}
	}
	return Defect("error: Cannot compare %s and %s", a.Type(), b.Type())
}

// GreaterThan performs greater-than comparison on same-type operands only.
func GreaterThan(a, b Value) Value {
	switch a := a.(type) {
	case *Int:
		if b, ok := b.(*Int); ok {
			return NewBool(a.Val > b.Val)
		}
	case *UInt:
		if b, ok := b.(*UInt); ok {
			return NewBool(a.Val > b.Val)
		}
	case *Rune:
		if b, ok := b.(*Rune); ok {
			return NewBool(a.Val > b.Val)
		}
	case *Float:
		if b, ok := b.(*Float); ok {
			return NewBool(a.Val > b.Val)
		}
	}
	return Defect("error: Cannot compare %s and %s", a.Type(), b.Type())
}

// LessEqual performs less-than-or-equal comparison on same-type operands only.
func LessEqual(a, b Value) Value {
	switch a := a.(type) {
	case *Int:
		if b, ok := b.(*Int); ok {
			return NewBool(a.Val <= b.Val)
		}
	case *UInt:
		if b, ok := b.(*UInt); ok {
			return NewBool(a.Val <= b.Val)
		}
	case *Rune:
		if b, ok := b.(*Rune); ok {
			return NewBool(a.Val <= b.Val)
		}
	case *Float:
		if b, ok := b.(*Float); ok {
			return NewBool(a.Val <= b.Val)
		}
	}
	return Defect("error: Cannot compare %s and %s", a.Type(), b.Type())
}

// GreaterEqual performs greater-than-or-equal comparison on same-type operands only.
func GreaterEqual(a, b Value) Value {
	switch a := a.(type) {
	case *Int:
		if b, ok := b.(*Int); ok {
			return NewBool(a.Val >= b.Val)
		}
	case *UInt:
		if b, ok := b.(*UInt); ok {
			return NewBool(a.Val >= b.Val)
		}
	case *Rune:
		if b, ok := b.(*Rune); ok {
			return NewBool(a.Val >= b.Val)
		}
	case *Float:
		if b, ok := b.(*Float); ok {
			return NewBool(a.Val >= b.Val)
		}
	}
	return Defect("error: Cannot compare %s and %s", a.Type(), b.Type())
}

// And performs logical AND (short-circuit). Both operands are bools, and the
// answer is one.
func And(a, b Value) Value {
	if !Cond(a) {
		return NewBool(false)
	}
	return NewBool(Cond(b))
}

// Or performs logical OR (short-circuit). Both operands are bools, and the
// answer is one.
func Or(a, b Value) Value {
	if Cond(a) {
		return NewBool(true)
	}
	return NewBool(Cond(b))
}

// Cond reads a condition: the test of an if, a guard, an operand of `&&`, `||`
// or `!`. There is no truthiness, so only a bool is one; anything else is a
// defect, which is how a value of a type the checker could not see gets
// refused where a bool was needed.
func Cond(v Value) bool {
	if b, ok := v.(*Bool); ok {
		return b.Val
	}
	if f, ok := v.(*Failure); ok {
		f.IsTruthy() // a failure has its own report
	}
	Defect("error: condition must be bool, got %s", v.Type())
	return false
}
