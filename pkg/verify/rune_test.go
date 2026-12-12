package verify_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/135yshr/whisker/pkg/token"
	"github.com/135yshr/whisker/pkg/verify"
)

func verifyRuneSrc(t *testing.T, src, fn string) verify.Report {
	t.Helper()
	return solveWith(t, mustTranslate(t, src, fn))
}

// A Rune is a signed 32-bit vector, and nothing more is assumed of one: it is
// any int32, as Go's rune is, so it is not held to the code points.
func TestARuneIsASignedBitVectorAndNotHeldToCodePoints(t *testing.T) {
	v := mustTranslate(t, "fn isLower(c Rune) Bool\n  ensures result == (c >= 'a' && c <= 'z')\n{\n  c >= 'a' && c <= 'z'\n}\n", "isLower")
	if len(v.Params) != 1 || v.Params[0].Bits != 32 || !v.Params[0].Signed {
		t.Errorf("params %+v, want one signed 32-bit", v.Params)
	}
	s := script(v)
	for _, want := range []string{"(_ BitVec 32)", "bvsge", "bvsle", "(_ bv97 32)"} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q:\n%s", want, s)
		}
	}
	for _, not := range []string{"bvuge", "bvule", "bv1114111", "bv55296", "bv57343"} {
		if strings.Contains(s, not) {
			t.Errorf("script holds the Rune to the code points with %q:\n%s", not, s)
		}
	}
}

func TestRuneComparisonsAreProved(t *testing.T) {
	const code = "  requires runeToInt(c) >= 0 && runeToInt(c) <= 1114111 && (runeToInt(c) < 55296 || runeToInt(c) > 57343)\n"
	for name, tc := range map[string]struct {
		src  string
		want verify.Status
	}{
		"literal compare":    {"fn f(c Rune) Bool\n  ensures result == (c == 'a')\n{\n  c == 'a'\n}\n", verify.Proved},
		"lower is not upper": {"fn f(c Rune) Bool\n  requires c >= 'a' && c <= 'z'\n  ensures result == false\n{\n  c >= 'A' && c <= 'Z'\n}\n", verify.Proved},
		"wrong bound":        {"fn f(c Rune) Bool\n  ensures result\n{\n  c < 'z'\n}\n", verify.Counterexample},
		"not equal":          {"fn f(a Rune, b Rune) Bool\n  requires a < b\n  ensures result\n{\n  a != b\n}\n", verify.Proved},
		"a literal's code":   {"fn f(c Rune) Bool\n  ensures result\n{\n  runeToInt('あ') == 12354\n}\n", verify.Proved},
		// A Rune from Go may be no code point, so none of these is proved of
		// any Rune; each is proved once the Rune is said to be one.
		"in range, unproved":      {"fn f(c Rune) Bool\n  ensures result\n{\n  runeToInt(c) <= 1114111\n}\n", verify.Counterexample},
		"in range, with requires": {"fn f(c Rune) Bool\n" + code + "  ensures result\n{\n  runeToInt(c) <= 1114111\n}\n", verify.Proved},
		"no surrogate, unproved":  {"fn f(c Rune) Bool\n  ensures result\n{\n  runeToInt(c) < 55296 || runeToInt(c) > 57343\n}\n", verify.Counterexample},
		"no surrogate, requires":  {"fn f(c Rune) Bool\n" + code + "  ensures result\n{\n  runeToInt(c) < 55296 || runeToInt(c) > 57343\n}\n", verify.Proved},
		"never negative":          {"fn f(c Rune) Bool\n  ensures result\n{\n  runeToInt(c) >= 0\n}\n", verify.Counterexample},
		"the last one":            {"fn f(c Rune) Bool\n" + code + "  ensures result\n{\n  runeToInt(c) < 1114111\n}\n", verify.Counterexample},
		"negative order":          {"fn f(c Rune) Bool\n  requires runeToInt(c) < 0\n  ensures result\n{\n  c < 'a'\n}\n", verify.Proved},
	} {
		if rep := verifyRuneSrc(t, tc.src, "f"); rep.Status != tc.want {
			t.Errorf("%s: want %s, got %+v", name, tc.want, rep)
		}
	}
}

func TestIntToRuneAnswersAnOption(t *testing.T) {
	for name, tc := range map[string]struct {
		src  string
		want verify.Status
	}{
		"the letter":             {"fn f(n Int) Bool\n  requires n == 97\n  ensures result\n{\n  match intToRune(n) {\n    Some(c) => c == 'a'\n    None => false\n  }\n}\n", verify.Proved},
		"a surrogate is none":    {"fn f(n Int) Bool\n  requires n >= 55296 && n <= 57343\n  ensures result\n{\n  match intToRune(n) {\n    Some(c) => false\n    None => true\n  }\n}\n", verify.Proved},
		"negative is none":       {"fn f(n Int) Bool\n  requires n < 0\n  ensures result\n{\n  match intToRune(n) {\n    Some(c) => false\n    None => true\n  }\n}\n", verify.Proved},
		"above the last is none": {"fn f(n Int) Bool\n  requires n > 1114111\n  ensures result\n{\n  match intToRune(n) {\n    Some(c) => false\n    None => true\n  }\n}\n", verify.Proved},
		"the round trip":         {"fn f(n Int) Bool\n  ensures result\n{\n  match intToRune(n) {\n    Some(c) => runeToInt(c) == n\n    None => true\n  }\n}\n", verify.Proved},
		"every int is a rune":    {"fn f(n Int) Bool\n  ensures result\n{\n  match intToRune(n) {\n    Some(c) => true\n    None => false\n  }\n}\n", verify.Counterexample},
		"and back, any Rune":     {"fn f(c Rune) Bool\n  ensures result\n{\n  intToRune(runeToInt(c)) == Some(c)\n}\n", verify.Counterexample},
		"and back, a code point": {"fn f(c Rune) Bool\n  requires runeToInt(c) >= 0 && runeToInt(c) <= 55295\n  ensures result\n{\n  intToRune(runeToInt(c)) == Some(c)\n}\n", verify.Proved},
	} {
		if rep := verifyRuneSrc(t, tc.src, "f"); rep.Status != tc.want {
			t.Errorf("%s: want %s, got %+v", name, tc.want, rep)
		}
	}
}

// A counterexample shows a Rune as it is written in a program, and as a
// literal in the arguments a confirming run is given.
func TestARuneCounterexampleIsAnRuneLiteral(t *testing.T) {
	rep := verifyRuneSrc(t, "fn f(c Rune) Bool\n  requires c >= 'a'\n  ensures c != 'b'\n{\n  true\n}\n", "f")
	if rep.Status != verify.Counterexample || rep.Detail != "c = 'b'" {
		t.Fatalf("want c = 'b', got %+v", rep)
	}
	if len(rep.Args) != 1 || rep.Args[0] != "'b'" {
		t.Errorf("args = %q, want 'b'", rep.Args)
	}
	// A Rune that is no code point has no literal and is shown as its number.
	rep = verifyRuneSrc(t, "fn f(c Rune) Bool\n  ensures runeToInt(c) >= 0\n{\n  true\n}\n", "f")
	if rep.Status != verify.Counterexample || !strings.HasPrefix(rep.Detail, "c = -") {
		t.Fatalf("want a negative number, got %+v", rep)
	}
	// As an argument it is not that number, an Int the function would not
	// take, but a placeholder rune literal a run puts the Rune in place of.
	if len(rep.Args) != 1 || len(rep.Runes) != 1 {
		t.Fatalf("args = %q, runes = %v, want one placeholder", rep.Args, rep.Runes)
	}
	for placeholder, r := range rep.Runes {
		if rep.Args[0] != token.QuoteRune(placeholder) || "c = "+strconv.Itoa(int(r)) != rep.Detail {
			t.Errorf("args = %q, runes = %v, detail %q", rep.Args, rep.Runes, rep.Detail)
		}
	}
}

func TestARuneInATupleParameter(t *testing.T) {
	rep := verifyRuneSrc(t, "fn f(p (Rune, Int)) Bool\n  ensures result\n{\n  match p {\n    (c, n) => runeToInt(c) >= -2147483648\n  }\n}\n", "f")
	if rep.Status != verify.Proved {
		t.Errorf("want proved, got %+v", rep)
	}
}

// A Rune holds any int32, so one inside a list, a struct, an Option, a Dict or
// a function type needs no hold at each element and is read like any other.
func TestARuneInsideOtherTypesIsRead(t *testing.T) {
	for name, src := range map[string]string{
		"list":   "fn f(cs List[Rune]) Bool\n  ensures result\n{\n  true\n}\n",
		"option": "fn f(c Option[Rune]) Bool\n  ensures result\n{\n  true\n}\n",
		"struct": "type P struct { c Rune }\nfn f(p P) Bool\n  ensures result\n{\n  true\n}\n",
		"dict":   "fn f(d Dict[Rune]) Bool\n  ensures result\n{\n  true\n}\n",
	} {
		if rep := verifyRuneSrc(t, src, "f"); rep.Status != verify.Proved {
			t.Errorf("%s: %+v", name, rep)
		}
	}
	// And nothing is assumed of one in them: a struct's Rune may be -1.
	rep := verifyRuneSrc(t, "type P struct { c Rune }\nfn f(p P) Bool\n  ensures result\n{\n  runeToInt(p.c) >= 0\n}\n", "f")
	if rep.Status != verify.Counterexample {
		t.Errorf("a struct's Rune is assumed to be a code point: %+v", rep)
	}
}

// toRunes and runesToString take UTF-8 apart and put it together, which is a
// later stage: they are refused with the reason.
func TestToRunesAndRunesToStringAreRefused(t *testing.T) {
	for name, src := range map[string]string{
		"toRunes":       "fn f(s String) Bool\n  ensures result\n{\n  len(toRunes(s)) >= 0\n}\n",
		"runesToString": "fn f(c Rune) Bool\n  ensures result\n{\n  len(runesToString([c])) >= 0\n}\n",
	} {
		_, err := translate(t, src, "f")
		if err == nil || !strings.Contains(err.Error(), "UTF-8") || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: err = %v, want a refusal that names it and says UTF-8 is not read yet", name, err)
		}
	}
}
