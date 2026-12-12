package goreader

import "go/types"

// convertType gives the type that is read for t, or the reason it is not.
func convertType(t types.Type, word int) (typ Type, why string) {
	if _, ok := t.(*types.TypeParam); ok {
		return Type{}, "generics are not read"
	}
	spell := types.TypeString(t, func(p *types.Package) string { return p.Name() })
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch u.Kind() {
		case types.Bool, types.UntypedBool:
			return Type{Kind: Bool, Go: spell}, ""
		case types.Int, types.UntypedInt:
			if word == 0 {
				return Type{}, "the width of int is not known for this target"
			}
			return Type{Kind: Int, Bits: word, Signed: true, Go: spell}, ""
		case types.Int64:
			return Type{Kind: Int, Bits: 64, Signed: true, Go: spell}, ""
		case types.Int8:
			return Type{Kind: Int, Bits: 8, Signed: true, Go: spell}, ""
		case types.Int16:
			return Type{Kind: Int, Bits: 16, Signed: true, Go: spell}, ""
		case types.UntypedRune:
			return Type{}, "a rune is not read yet"
		case types.Int32:
			if u.Name() == "rune" {
				return Type{}, "a rune is not read yet"
			}
			return Type{Kind: Int, Bits: 32, Signed: true, Go: spell}, ""
		case types.Uint8:
			return Type{Kind: Int, Bits: 8, Go: spell}, ""
		case types.Uint16:
			return Type{Kind: Int, Bits: 16, Go: spell}, ""
		case types.Uint32:
			return Type{Kind: Int, Bits: 32, Go: spell}, ""
		case types.Uint:
			switch word {
			case 0:
				return Type{}, "the width of uint is not known for this target"
			case 64:
				return Type{Kind: UInt, Bits: 64, Go: spell}, ""
			}
			return Type{Kind: Int, Bits: word, Go: spell}, ""
		case types.Uint64:
			return Type{Kind: UInt, Bits: 64, Go: spell}, ""
		case types.Uintptr:
			return Type{}, "uintptr is not read"
		case types.Float32, types.Float64, types.UntypedFloat:
			return Type{}, "floating point is not read"
		case types.Complex64, types.Complex128, types.UntypedComplex:
			return Type{}, "complex numbers are not read"
		case types.String, types.UntypedString:
			return Type{}, "strings are not read"
		case types.UntypedNil:
			return Type{}, "nil is not read"
		}
		return Type{}, spell + " is not read"
	case *types.Struct:
		return Type{}, "structs are not read"
	case *types.Pointer:
		return Type{}, "pointers are not read"
	case *types.Slice:
		return Type{}, "slices are not read"
	case *types.Array:
		return Type{}, "arrays are not read"
	case *types.Map:
		return Type{}, "maps are not read"
	case *types.Chan:
		return Type{}, "channels are not read"
	case *types.Signature:
		return Type{}, "function values are not read"
	case *types.Interface:
		if types.Identical(t, types.Universe.Lookup("error").Type()) {
			return Type{}, "error values are not read"
		}
		return Type{}, "interfaces are not read"
	case *types.TypeParam:
		return Type{}, "generics are not read"
	}
	return Type{}, spell + " is not read"
}
