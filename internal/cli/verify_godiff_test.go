package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/135yshr/whisker/pkg/goreader"
	"github.com/135yshr/whisker/pkg/verify"
	"github.com/135yshr/whisker/runtime/rt"
)

// Each planted bug is a counterexample only once a run of the function, built
// as `whisker run` builds it, breaks in Go on it too: the report says what
// the run said.
func TestAPlantedGoBugReproducesInARun(t *testing.T) {
	needZ3(t)
	offlineGo(t)
	for _, c := range []struct {
		name, wsk string
		want      []string
	}{
		{"wrong comparison", "fn biggest(a Int, b Int) Int\n  ensures result >= a && result >= b\n{\n  calc.badMax(a, b)\n}\n",
			[]string{"counterexample: biggest (", "  confirmed by a run: ", "contract violated: biggest ensures result >= a && result >= b"}},
		{"overflow", "fn next(n Int) Int\n  requires n >= 0 && n <= 127\n  ensures result > n\n{\n  calc.inc(n)\n}\n",
			[]string{"counterexample: next (n = 127)\n", "  confirmed by a run: ", "contract violated: next ensures result > n"}},
		{"division by zero", "fn ratio(a Int, b Int) Int\n  ensures true\n{\n  calc.ratio(a, b)\n}\n",
			[]string{"counterexample: ratio (", "  confirmed by a run: ", "divide by zero"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := calcApp(t, c.wsk)
			out, errs, code := verifyIn(t, path)
			if code != 1 {
				t.Fatalf("code %d\nstdout:\n%s\nstderr:\n%s", code, out, errs)
			}
			for _, w := range c.want {
				if !strings.Contains(out, w) {
					t.Errorf("missing %q in:\n%s", w, out)
				}
			}
		})
	}
}

// The run that confirms a counterexample has none of the effects of the
// program's top level: check writes nothing, whatever the program does when it
// is run.
func TestARunThatConfirmsHasNoEffect(t *testing.T) {
	needZ3(t)
	offlineGo(t)
	path := calcApp(t, "import go \"os\"\n\n"+
		"fn next(n Int) Int\n  requires n >= 0 && n <= 127\n  ensures result > n\n{\n  calc.inc(n)\n}\n\n"+
		"made := os.mkdir(\"made-by-the-top-level\", 493)\n"+
		"if true {\n  _ := os.mkdir(\"made-by-an-if\", 493)\n}\n"+
		"print(made)\n")
	before := snapshot(t, filepath.Dir(path))
	out, errs, code := checkIn(t, path)
	if code != 1 || !strings.Contains(out, "counterexample: next (n = 127)\n") ||
		!strings.Contains(out, "  confirmed by a run: main.wsk:5:1: contract violated: next ensures result > n\n") {
		t.Fatalf("code %d\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}
	unchanged(t, filepath.Dir(path), before)
	for _, made := range []string{"made-by-the-top-level", "made-by-an-if"} {
		if _, err := os.Stat(filepath.Join(filepath.Dir(path), made)); err == nil {
			t.Errorf("the run made %s", made)
		}
	}
}

// initGo is a file of the calc package with a func init that makes the
// directory made, so a program that links calc and starts shows it.
func initGo(made string) string {
	return fmt.Sprintf("package calc\n\nimport \"os\"\n\nfunc init() {\n\t_ = os.Mkdir(%q, 0o755)\n}\n", made)
}

// verify does not run the initialization code of a package of the module,
// which it never read: a proof whose Go cannot be compared without it is
// unknown, and so is a counterexample that cannot be run without it.
func TestInitializationCodeIsNotRun(t *testing.T) {
	needZ3(t)
	offlineGo(t)
	for _, c := range []struct {
		name, wsk, want string
	}{
		{"comparison", "fn biggest(a Int, b Int) Int\n  ensures result >= a && result >= b\n{\n  calc.max(a, b)\n}\n",
			"unknown: biggest (the Go functions it reads could not be compared with Go: example.com/app/calc (calc/setup.go:5) has initialization code, which verify does not run)\n"},
		{"confirmation", "fn next(n Int) Int\n  requires n >= 0 && n <= 127\n  ensures result > n\n{\n  calc.inc(n)\n}\n",
			"unknown: next (the solver found n = 127, which breaks ensures result > n, but a run of next(127) in Go could not be made to confirm it: example.com/app/calc (calc/setup.go:5) has initialization code, which verify does not run)\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := calcApp(t, c.wsk)
			made := filepath.Join(t.TempDir(), "made-by-init")
			writeGuardFile(t, filepath.Dir(path), "calc/setup.go", initGo(made))
			out, errs, code := verifyIn(t, path)
			if code != 1 || !strings.Contains(out, c.want) {
				t.Errorf("code %d\nstdout:\n%s\nstderr:\n%s", code, out, errs)
			}
			if _, err := os.Stat(made); err == nil {
				t.Errorf("the init of calc ran")
			}
		})
	}
}

// A counterexample that a run of the function does not break is not reported
// as one: the solver's model and Go do not agree on it, so it is unknown.
func TestACounterexampleARunDoesNotBreakIsUnknown(t *testing.T) {
	needZ3(t)
	offlineGo(t)
	saved := runCall
	t.Cleanup(func() { runCall = saved })
	runCall = func(path, fn string, args []string, raw map[string]string, runes map[rune]rune) (string, error) {
		return "", nil
	}
	path := calcApp(t, "fn next(n Int) Int\n  requires n >= 0 && n <= 127\n  ensures result > n\n{\n  calc.inc(n)\n}\n")
	out, errs, code := verifyIn(t, path)
	want := "unknown: next (the solver found n = 127, which breaks ensures result > n, but a run of next(127) in Go returns, so it is not reported as a counterexample)\n"
	if code != 1 || !strings.Contains(out, want) || strings.Contains(out, "counterexample:") {
		t.Fatalf("code %d\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}
}

// A run that stops on the function's own requires does not confirm anything:
// the input does not satisfy it there, so it is not one the function can be
// given. It is unknown, as a run that returns is.
func TestARunThatStopsOnTheRequiresIsNotAConfirmation(t *testing.T) {
	needZ3(t)
	offlineGo(t)
	saved := runCall
	t.Cleanup(func() { runCall = saved })
	runCall = func(path, fn string, args []string, raw map[string]string, runes map[rune]rune) (string, error) {
		return "f.wsk:1:1: contract violated: next requires n >= 0 && n <= 127", nil
	}
	path := calcApp(t, "fn next(n Int) Int\n  requires n >= 0 && n <= 127\n  ensures result > n\n{\n  calc.inc(n)\n}\n")
	out, errs, code := verifyIn(t, path)
	if code != 1 || !strings.Contains(out, "unknown: next (the solver found n = 127, which breaks ensures result > n, but a run of next(127) in Go stops on the requires of next, which the input does not satisfy there") || strings.Contains(out, "counterexample:") {
		t.Fatalf("code %d\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}
}

// The call a report shows has the string a placeholder stands for, as the
// counterexample shows it, and not the placeholder.
func TestTheCallShownHasTheBytesNotThePlaceholder(t *testing.T) {
	got := showCall("f", []string{`"whisker-raw-bytes-0"`, "1", `"é"`}, map[string]string{"whisker-raw-bytes-0": "\xff"}, nil)
	if want := `f("\xff", 1, "é")`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	got = showCall("f", []string{`["a", "whisker-raw-bytes-0"]`}, map[string]string{"whisker-raw-bytes-0": "\xff"}, nil)
	if want := `f(["a", "\xff"])`; got != want {
		t.Errorf("inside a list: got %s, want %s", got, want)
	}
	got = showCall("f", []string{`['\u{100000}', 'a']`}, nil, map[rune]rune{0x100000: -1})
	if want := `f([-1, 'a'])`; got != want {
		t.Errorf("a Rune that is no code point: got %s, want %s", got, want)
	}
}

// plantedGo is Go with a bug planted: what calc.Max returns is one more when
// a is past 10.
type plantedGo struct{ run verify.GoRun }

func (p plantedGo) Run(f *goreader.Func, cases [][]rt.Value) ([]verify.GoOutcome, error) {
	out, err := p.run.Run(f, cases)
	if err != nil || f.Name != "Max" {
		return out, err
	}
	for i, c := range cases {
		if c[0].(*rt.Int).Val > 10 {
			out[i].Results[0] += "0"
		}
	}
	return out, nil
}

// A proof rests on the model of each Go function it reads, so each is run
// against Go compiled on generated inputs, edges first. One that differs
// leaves the proof unknown, and the report shows the smallest input it
// differs on and the seed.
func TestAProofOnAModelThatDiffersFromGoIsUnknown(t *testing.T) {
	needZ3(t)
	offlineGo(t)
	saved := newGoRun
	t.Cleanup(func() { newGoRun = saved })
	newGoRun = func(b verify.GoBuild, funcs []*goreader.Func) (verify.GoRun, error) {
		run, err := saved(b, funcs)
		if err != nil {
			return nil, err
		}
		return plantedGo{run}, nil
	}
	path := calcApp(t, "fn biggest(a Int, b Int) Int\n  ensures result >= a && result >= b\n  ensures result == a || result == b\n{\n  calc.max(a, b)\n}\n")
	out, errs, code := verifyIn(t, "-seed", "5", path)
	for _, w := range []string{
		"unknown: biggest (its proof rests on the model of calc.Max, which differs from Go)\n",
		"  reads Go: calc.Max (calc/calc.go:4)\n",
		"  differs from Go: calc.Max (calc/calc.go:4) on a = 11, b = 0: Go returns 110, the model returns 11 (seed 5)\n",
	} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q", w)
		}
	}
	if code != 1 {
		t.Errorf("code %d", code)
	}
	if t.Failed() {
		t.Logf("stdout:\n%s\nstderr:\n%s", out, errs)
	}
}

// With no bug planted, a Go function agrees with its model, and the proof
// stands; the comparison writes nothing.
func TestAProofOnAModelThatAgreesWithGoIsProved(t *testing.T) {
	needZ3(t)
	offlineGo(t)
	path := calcApp(t, "fn biggest(a Int, b Int) Int\n  ensures result >= a && result >= b\n{\n  calc.max(a, b)\n}\n")
	out, errs, code := verifyIn(t, path)
	if code != 0 || out != "proved: biggest\n  reads Go: calc.Max (calc/calc.go:4)\n" {
		t.Fatalf("code %d\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}
}

// Proofs in one file that read different Go functions are each compared: the
// program that runs them is built again for a function it was not built for.
func TestProofsThatReadDifferentGoFunctionsAreEachCompared(t *testing.T) {
	needZ3(t)
	offlineGo(t)
	path := calcApp(t, "fn biggest(a Int, b Int) Int\n  ensures result >= a && result >= b\n{\n  calc.max(a, b)\n}\n\n"+
		"fn next(n Int) Int\n  requires n >= 0 && n <= 126\n  ensures result > n\n{\n  calc.inc(n)\n}\n")
	out, errs, code := verifyIn(t, path)
	want := "proved: biggest\n  reads Go: calc.Max (calc/calc.go:4)\nproved: next\n  reads Go: calc.Inc (calc/calc.go:20)\n"
	if code != 0 || out != want {
		t.Fatalf("code %d\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}
}

// A seed given with -seed is the one used, so a bad WHISKER_PROP_SEED does not
// matter; WHISKER_PROP_COUNT is read either way.
func TestVerifySeedFlagLeavesTheSeedVariableAlone(t *testing.T) {
	needZ3(t)
	offlineGo(t)
	path := calcApp(t, "fn biggest(a Int, b Int) Int\n  ensures result >= a && result >= b\n{\n  calc.max(a, b)\n}\n")
	t.Setenv("WHISKER_PROP_SEED", "not a number")
	out, errs, code := verifyIn(t, "-seed", "5", path)
	if code != 0 || out != "proved: biggest\n  reads Go: calc.Max (calc/calc.go:4)\n" {
		t.Fatalf("code %d\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}
	t.Setenv("WHISKER_PROP_COUNT", "0")
	for _, args := range [][]string{{"-seed", "5", path}, {path}} {
		if _, errs, code := verifyIn(t, args...); code != 1 || !strings.Contains(errs, "the number of cases") {
			t.Errorf("%v: code %d, stderr %s", args, code, errs)
		}
	}
}

// WHISKER_PROP_COUNT and WHISKER_PROP_SEED are read when a Go function is first
// compared, not before: a file that reads no Go does not fail on them.
func TestVerifyReadsTheCaseVariablesOnlyToCompareGo(t *testing.T) {
	needZ3(t)
	offlineGo(t)
	t.Setenv("WHISKER_PROP_COUNT", "0")
	t.Setenv("WHISKER_PROP_SEED", "not a number")
	path := filepath.Join(t.TempDir(), "main.wsk")
	if err := os.WriteFile(path, []byte(absWhisker), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, errs, code := verifyIn(t, path); code != 0 || out != "proved: abs\n" {
		t.Fatalf("code %d\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}
	t.Setenv("WHISKER_PROP_COUNT", "")
	goPath := calcApp(t, "fn biggest(a Int, b Int) Int\n  ensures result >= a && result >= b\n{\n  calc.max(a, b)\n}\n")
	if _, errs, code := verifyIn(t, goPath); code != 1 || !strings.Contains(errs, "the seed must be") {
		t.Errorf("code %d, stderr %s", code, errs)
	}
}

// -seed must be a number.
func TestVerifySeedMustBeANumber(t *testing.T) {
	_, errs, code := verifyIn(t, "-seed", "x")
	if code != 1 || !strings.Contains(errs, "-seed") {
		t.Fatalf("code %d, stderr %s", code, errs)
	}
}
