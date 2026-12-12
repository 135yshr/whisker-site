package formatter

import (
	"testing"
)

// `whisker fmt` moves a program written with let, or with a bare binding, over
// to `:=` (#242).
func TestFormatWhiskerRewritesTheRetiredBindings(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"let":              {"let x = 1\n", "x := 1\n"},
		"let with a type":  {"let x int = 1\n", "x Int := 1\n"},
		"let fn type":      {"let f fn(Int) Int = fn(x) { x * 2 }\n", "f fn(Int) Int := fn(x) { x * 2 }\n"},
		"bare binding":     {"x = 1\n", "x := 1\n"},
		"bare typed":       {"x uint8 = 255\n", "x uint8 := 255\n"},
		"nested let":       {"fn f() Int {\n  let y = 2\n  return y\n}\n", "fn f() Int {\n  y := 2\n  return y\n}\n"},
		"already new":      {"x := 1\nsize uint8 := 255\n", "x := 1\nsize uint8 := 255\n"},
		"tight":            {"x:=1\n", "x := 1\n"},
		"let after a note": {"// n\nlet x = 1 // c\n", "// n\nx := 1 // c\n"},
		"Dict value":       {"let d = {\"a\": 1}\n", "d := {\"a\": 1}\n"},
	} {
		t.Run(name, func(t *testing.T) {
			got := plain(tc.in, "t.wsk")
			if got != tc.want {
				t.Errorf("formatted\n%q\nwant\n%q", got, tc.want)
			}
			if again := plain(got, "t.wsk"); again != got {
				t.Errorf("not idempotent: %q then %q", got, again)
			}
		})
	}
}

// An assignment to a name that is bound is not a binding: rewriting it would
// hide the name rather than refuse the program.
func TestFormatWhiskerLeavesAReassignmentAlone(t *testing.T) {
	in := "xs := [1, 2]\ntotal := 0\nfor i in xs {\n  total = total + i\n}\nfn f(n Int) Int {\n  n = 3\n  return n\n}\n"
	if got := plain(in, "t.wsk"); got != in {
		t.Errorf("formatted\n%s\nwant it unchanged", got)
	}
}

// A name bound in a block is not bound after it, so the same name is a
// binding again out there.
func TestFormatWhiskerScopesEndAtTheirBrace(t *testing.T) {
	in := "if true {\n  a := 1\n}\na = 2\n"
	want := "if true {\n  a := 1\n}\na := 2\n"
	if got := plain(in, "t.wsk"); got != want {
		t.Errorf("formatted\n%s\nwant\n%s", got, want)
	}
}

// A name a match arm or an import binds is bound: assigning to it is a
// reassignment the checker refuses, and is left as written (#242).
func TestFormatWhiskerLeavesAssignmentToMatchAndImportNamesAlone(t *testing.T) {
	for name, in := range map[string]string{
		"match arm": "fn f(o Opt) Int {\n  return match o {\n    Some(n) => fn() {\n      n = 5\n      n\n    }(),\n    None => 0\n  }\n}\n",
		"import":    "import go \"strings\"\nfn f() {\n  strings = 1\n}\n",
		"alias":     "import go s \"strings\"\nfn f() {\n  s = 1\n}\n",
	} {
		t.Run(name, func(t *testing.T) {
			if got := plain(in, "t.wsk"); got != in {
				t.Errorf("formatted\n%s\nwant it unchanged", got)
			}
		})
	}
}

// The parameters of a lambda with no braces are bound for its expression only.
func TestFormatWhiskerBracelessLambdaParamsDoNotLeak(t *testing.T) {
	in := "sq := fn(x) x * 2\nif true {\n  x = 1\n}\n"
	want := "sq := fn(x) x * 2\nif true {\n  x := 1\n}\n"
	if got := plain(in, "t.wsk"); got != want {
		t.Errorf("formatted\n%s\nwant\n%s", got, want)
	}
}

// A function's parameters are bound in its body, and a tuple result type that
// follows them is not a second parameter list: `a = 3` in the body reassigns
// the parameter, while a name from the result type is not bound.
func TestFormatWhiskerParamsStopAtTheResultType(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"plain": {
			"fn f(n Int) Int {\n  n = 3\n  return n\n}\n",
			"fn f(n Int) Int {\n  n = 3\n  return n\n}\n",
		},
		"tuple result": {
			"fn f(n Int) (Int, Int) {\n  n = 3\n  return (n, n)\n}\n",
			"fn f(n Int) (Int, Int) {\n  n = 3\n  return (n, n)\n}\n",
		},
		"tuple result names are not params": {
			"fn f(n Int) (Int, Int) {\n  Int = 3\n  return (n, n)\n}\n",
			"fn f(n Int) (Int, Int) {\n  Int := 3\n  return (n, n)\n}\n",
		},
		"tuple result with a comment": {
			"fn f(n Int) (Int /* first */, Int) {\n  n = 3\n  return (n, n)\n}\n",
			"fn f(n Int) (Int /* first */, Int) {\n  n = 3\n  return (n, n)\n}\n",
		},
		"lambda": {
			"g := fn(n) {\n  n = 3\n  n\n}\n",
			"g := fn(n) {\n  n = 3\n  n\n}\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := plain(tc.in, "t.wsk")
			if got != tc.want {
				t.Errorf("formatted\n%q\nwant\n%q", got, tc.want)
			}
		})
	}
}

// A variant's `=` gives the value it stands for and binds nothing, so `fmt`
// leaves it as written; a binding after the type is still rewritten.
func TestFormatWhiskerLeavesVariantValuesAlone(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"one line": {
			"type Level struct { Low = 16, High = -9 }\n",
			"type Level struct { Low = 16, High = -9 }\n",
		},
		"one per line": {
			"type Level struct {\n  Debug = 0\n  Info\n  Warn = 10\n  Error\n}\n",
			"type Level struct {\n  Debug = 0\n  Info\n  Warn = 10\n  Error\n}\n",
		},
		"strings": {
			"type Color struct {\n  Red = \"red\"\n  Green = \"green\"\n}\n",
			"type Color struct {\n  Red = \"red\"\n  Green = \"green\"\n}\n",
		},
		"generic, brace on the next line": {
			"type Box[T] struct\n{\n  Small = 1\n}\n",
			"type Box[T] struct\n{\n  Small = 1\n}\n",
		},
		"a binding after the type": {
			"type Level struct {\n  Low = 1\n}\nx = 1\nfn f() Int {\n  y = 2\n  y\n}\n",
			"type Level struct {\n  Low = 1\n}\nx := 1\nfn f() Int {\n  y := 2\n  y\n}\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := plain(tc.in, "t.wsk")
			if got != tc.want {
				t.Errorf("formatted\n%q\nwant\n%q", got, tc.want)
			}
			if again := plain(got, "t.wsk"); again != got {
				t.Errorf("not idempotent: %q then %q", got, again)
			}
		})
	}
}
