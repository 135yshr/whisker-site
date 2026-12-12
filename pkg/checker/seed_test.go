package checker_test

import (
	"strings"
	"testing"
)

// A seed is an example the test runner uses before it makes inputs of its own,
// so each value has to be the type of the parameter it stands for. Int, UInt and
// Float are never mixed, here as everywhere, so a seed that is off by one of
// them is an error that says how to write the one the parameter wants.
func TestASeedOfAnotherNumberTypeIsRefusedWithTheRightSpelling(t *testing.T) {
	for name, tc := range map[string]struct{ src, want string }{
		"fuzz uint gets int":     {"fn fuzzA(x UInt) {\n  seed(7)\n}\n", "write 7u"},
		"fuzz int gets uint":     {"fn fuzzA(x Int) {\n  seed(7u)\n}\n", "write 7"},
		"fuzz float gets int":    {"fn fuzzA(x Float) {\n  seed(7)\n}\n", "write 7.0"},
		"fuzz int gets float":    {"fn fuzzA(x Int) {\n  seed(7.0)\n}\n", "write 7"},
		"fuzz negative float":    {"fn fuzzA(x Float) {\n  seed(-3)\n}\n", "write -3.0"},
		"prop uint gets int":     {"fn propA(x UInt) {\n  seed(7)\n  assert(true)\n}\n", "write 7u"},
		"prop int gets uint":     {"fn propA(x Int) {\n  seed(7u)\n  assert(true)\n}\n", "write 7"},
		"prop float gets int":    {"fn propA(x Float) {\n  seed(7)\n  assert(true)\n}\n", "write 7.0"},
		"prop int gets float":    {"fn propA(x Int) {\n  seed(7.0)\n  assert(true)\n}\n", "write 7"},
		"second value":           {"fn fuzzA(s String, x UInt) {\n  seed(\"a\", 7)\n}\n", "write 7u"},
		"second seed is counted": {"fn fuzzA(x UInt) {\n  seed(1u)\n  seed(7)\n}\n", "seed 2"},
	} {
		_, errs := check(t, tc.src)
		got := messages(errs)
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: errors %q, want %q", name, got, tc.want)
		}
		if len(errs) != 1 {
			t.Errorf("%s: %d errors, want 1: %q", name, len(errs), got)
		}
	}
}

func TestASeedOfAnotherTypeIsAnOrdinaryMismatch(t *testing.T) {
	for name, src := range map[string]string{
		"fuzz string gets int":  "fn fuzzA(s String) {\n  seed(1)\n}\n",
		"fuzz bool gets string": "fn fuzzA(b Bool) {\n  seed(\"a\")\n}\n",
		"prop string gets bool": "fn propA(s String) {\n  seed(true)\n  assert(true)\n}\n",
		"prop list gets int":    "fn propA(xs List) {\n  seed(1)\n  assert(true)\n}\n",
	} {
		_, errs := check(t, src)
		got := messages(errs)
		if !strings.Contains(got, "seed 1 of") || strings.Contains(got, "write ") {
			t.Errorf("%s: errors %q, want a plain mismatch with no spelling to suggest", name, got)
		}
	}
}

func TestASeedOfTheRightTypeIsAccepted(t *testing.T) {
	for name, src := range map[string]string{
		"negative int":     "fn fuzzA(x Int) {\n  seed(-3)\n}\n",
		"uint":             "fn fuzzA(x UInt) {\n  seed(7u)\n}\n",
		"float":            "fn fuzzA(x Float) {\n  seed(1.5)\n}\n",
		"negative float":   "fn fuzzA(x Float) {\n  seed(-1.5)\n}\n",
		"string":           "fn fuzzA(s String) {\n  seed(\"a\")\n}\n",
		"bool":             "fn fuzzA(b Bool) {\n  seed(true)\n  seed(false)\n}\n",
		"several":          "fn fuzzA(a Int, s String, f Float) {\n  seed(1, \"x\", 2.5)\n  seed(-1, \"\", 0.0)\n}\n",
		"prop list":        "fn propA(xs List) {\n  seed([1, 2, 3])\n  assert(true)\n}\n",
		"prop empty":       "fn propA(xs List) {\n  seed([])\n  assert(true)\n}\n",
		"prop uint":        "fn propA(x UInt) {\n  seed(7u)\n  assert(true)\n}\n",
		"not a test":       "effect fn helper(x UInt) {\n  seed(7)\n}\n",
		"seed then lambda": "fn fuzzA(x Int) {\n  seed(1)\n  f := fn(y) { y }\n}\n",
	} {
		if _, errs := check(t, src); len(errs) > 0 {
			t.Errorf("%s: errors %q, want none", name, messages(errs))
		}
	}
}

// A fuzz seed becomes an entry of Go's fuzz corpus, whose value has to be known
// before the fuzzer starts, so it is a literal. It used to turn into 0 without a
// word.
func TestAFuzzSeedIsALiteral(t *testing.T) {
	for name, src := range map[string]string{
		"a name":       "x := 1\nfn fuzzA(n Int) {\n  seed(x)\n}\n",
		"a parameter":  "fn fuzzA(n Int) {\n  seed(n)\n}\n",
		"arithmetic":   "fn fuzzA(n Int) {\n  seed(1 + 2)\n}\n",
		"a call":       "fn fuzzA(n Int) {\n  seed(len(\"ab\"))\n}\n",
		"a list":       "fn fuzzA(n Int) {\n  seed([1])\n}\n",
		"second value": "fn fuzzA(n Int, m Int) {\n  seed(1, 1 + 2)\n}\n",
	} {
		_, errs := check(t, src)
		if !strings.Contains(messages(errs), "must be a literal") {
			t.Errorf("%s: errors %q, want a literal asked for", name, messages(errs))
		}
	}
}

// A prop seed may still be any expression that does not need the body.
func TestAPropSeedMayBeAnExpressionButNotUseWhatTheBodyBinds(t *testing.T) {
	ok := "sample := [1, 2]\nfn propA(n Int, xs List) {\n  seed(1 + 2, sample)\n  assert(true)\n}\n"
	if _, errs := check(t, ok); len(errs) > 0 {
		t.Errorf("errors %q, want none", messages(errs))
	}
	for name, src := range map[string]string{
		"a parameter": "fn propB(x Int) {\n  seed(x)\n  assert(true)\n}\n",
		"in an expr":  "fn propB(x Int) {\n  seed(x + 1)\n  assert(true)\n}\n",
		"a local":     "fn propA(xs List) {\n  example := [1, 2, 3]\n  seed(example)\n  assert(len(xs) >= 0)\n}\n",
		"bound later": "fn propA(xs List) {\n  seed(example)\n  example := [1, 2, 3]\n  assert(len(xs) >= 0)\n}\n",
	} {
		_, errs := check(t, src)
		got := messages(errs)
		if !strings.Contains(got, "which the function binds") {
			t.Errorf("%s: errors %q, want the name refused", name, got)
		}
		if len(errs) != 1 || errs[0].Pos.Line == 0 {
			t.Errorf("%s: want one error with a position, got %v", name, errs)
		}
	}
	// A name bound only in a nested block is not in scope at the seed.
	nested := "sample := [1, 2]\nfn propD(xs List) {\n  seed(sample)\n  if false {\n    sample := [3, 4]\n    print(sample)\n  }\n  assert(len(xs) >= 0)\n}\n"
	if _, errs := check(t, nested); len(errs) > 0 {
		t.Errorf("errors %q, want none", messages(errs))
	}
}

func TestAFuzzParameterIsOneOfTheFiveTypesGoFuzzes(t *testing.T) {
	for name, src := range map[string]string{
		"list":        "fn fuzzA(xs List) {\n  seed([1])\n}\n",
		"typed list":  "fn fuzzA(xs List[Int]) {\n  assert(true)\n}\n",
		"a user type": "type Color Int\nfn fuzzA(c Color) {\n  assert(true)\n}\n",
		"dynamic":     "fn fuzzA(x Dynamic) {\n  assert(true)\n}\n",
	} {
		_, errs := check(t, src)
		got := messages(errs)
		if !strings.Contains(got, "parameter") || !strings.Contains(got, "cannot be fuzzed (use Int, UInt, Rune, Float, String or Bool)") {
			t.Errorf("%s: errors %q, want the type refused with the five listed", name, got)
		}
	}
	_, errs := check(t, "fn fuzzA(x) {\n  assert(true)\n}\n")
	if !strings.Contains(messages(errs), "must have a type annotation") {
		t.Errorf("errors %q, want the missing annotation named", messages(errs))
	}
	for _, ty := range []string{"Int", "UInt", "Float", "String", "Bool"} {
		if _, errs := check(t, "fn fuzzA(x "+ty+") {\n  assert(true)\n}\n"); len(errs) > 0 {
			t.Errorf("%s: errors %q, want none", ty, messages(errs))
		}
	}
	// A property takes a list; only a fuzz target does not.
	if _, errs := check(t, "fn propA(xs List) {\n  assert(true)\n}\n"); len(errs) > 0 {
		t.Errorf("prop list: errors %q, want none", messages(errs))
	}
}

func TestASeedWithTheWrongNumberOfValuesIsAnError(t *testing.T) {
	for name, tc := range map[string]struct{ src, want string }{
		"fuzz too many": {"fn fuzzA(x Int) {\n  seed(1, 2)\n}\n", "fuzz function fuzzA: seed 1 has 2 values but function takes 1 parameters"},
		"fuzz too few":  {"fn fuzzA(x Int, y Int) {\n  seed(1)\n}\n", "seed 1 has 1 values but function takes 2 parameters"},
		"fuzz none":     {"fn fuzzA(x Int) {\n  seed()\n}\n", "seed 1 has 0 values"},
		"prop too many": {"fn propA(x Int) {\n  seed(1, 2)\n  assert(true)\n}\n", "property function propA: seed 1 has 2 values but function takes 1 parameters"},
		"second seed":   {"fn propA(x Int) {\n  seed(1)\n  seed(1, 2)\n  assert(true)\n}\n", "seed 2 has 2 values"},
	} {
		_, errs := check(t, tc.src)
		got := messages(errs)
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: errors %q, want %q", name, got, tc.want)
		}
		if len(errs) != 1 || errs[0].Pos.Line == 0 {
			t.Errorf("%s: want one error with a position, got %v", name, errs)
		}
	}
}

func TestWhiskerSeedsAreCheckedToo(t *testing.T) {
	for name, tc := range map[string]struct{ src, want string }{
		"uint gets int":  {"fn fuzzA(x UInt) {\n  seed(7)\n}\n", "write 7u"},
		"int gets uint":  {"fn fuzzA(x Int) {\n  seed(7u)\n}\n", "write 7"},
		"float gets int": {"fn fuzzA(x Float) {\n  seed(7)\n}\n", "write 7.0"},
		"int gets float": {"fn fuzzA(x Int) {\n  seed(7.0)\n}\n", "write 7"},
		"prop uint":      {"fn propA(x UInt) {\n  seed(7)\n  assert(true)\n}\n", "write 7u"},
		"not a literal":  {"fn fuzzA(x Int) {\n  seed(1 + 2)\n}\n", "must be a literal"},
		"not a name":     {"fn fuzzA(x Int) {\n  seed(x)\n}\n", "must be a literal"},
		"list":           {"fn fuzzA(xs List[Int]) {\n  assert(true)\n}\n", "cannot be fuzzed (use Int, UInt, Rune, Float, String or Bool)"},
		"count":          {"fn fuzzA(x Int) {\n  seed(1, 2)\n}\n", "seed 1 has 2 values but function takes 1 parameters"},
		"prop binds":     {"fn propA(x Int) {\n  seed(x)\n  assert(true)\n}\n", "which the function binds"},
	} {
		got := messages(wskCheck(t, tc.src))
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: errors %q, want %q", name, got, tc.want)
		}
	}
	ok := "fn fuzzA(x Int, u UInt, f Float, s String, b Bool) {\n  seed(-1, 7u, 1.5, \"a\", true)\n}\nfn propB(n Int) {\n  seed(1 + 2)\n  assert(true)\n}\n"
	if errs := wskCheck(t, ok); len(errs) > 0 {
		t.Errorf("errors %q, want none", messages(errs))
	}
}
