package compiler_test

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// RunCall runs one function of a program on the arguments it is given, built
// as `whisker run` builds it: what the program's top level does is left out,
// a broken contract or a division by zero is what the run says, and a run
// that returns says nothing.
func TestRunCallRunsOneFunction(t *testing.T) {
	src := "fn next(n Int) Int\n  ensures result > n + 1\n{\n  n + 1\n}\n\n" +
		"fn ratio(a Int, b Int) Int {\n  a / b\n}\n\n" +
		"fn total(xs List[UInt]) UInt {\n  fold(xs, 0u, fn(acc, x) { acc + x })\n}\n\n" +
		"print(\"the top level\")\n_ := ratio(1, 0)\n"
	path := filepath.Join(t.TempDir(), "a.wsk")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	c := whiskerCompiler()
	for _, tc := range []struct {
		fn   string
		args []string
		want string
	}{
		{"next", []string{"1"}, "a.wsk:1:1: contract violated: next ensures result > n + 1"},
		{"ratio", []string{"1", "0"}, "Division by zero"},
		{"ratio", []string{"4", "2"}, ""},
		{"total", []string{"[1u, 18446744073709551614u]"}, ""},
	} {
		said, err := c.RunCall(path, tc.fn, tc.args, nil, nil)
		if err != nil {
			t.Fatalf("%s%v: %v", tc.fn, tc.args, err)
		}
		if tc.want == "" && said != "" || !strings.Contains(said, tc.want) {
			t.Errorf("%s%v: got %q, want %q", tc.fn, tc.args, said, tc.want)
		}
	}
}

// The top level is where a program has effects, and a run that confirms a
// counterexample must not have them: only declarations, and bindings that call
// nothing, are kept. The run is not in the program's directory either.
func TestRunCallDoesNotRunTheTopLevel(t *testing.T) {
	dir := t.TempDir()
	// Each effect makes a directory named by its whole path, so it is seen
	// wherever the run is.
	mk := func(name string) string {
		return fmt.Sprintf("os.mkdir(%q, 493)", filepath.Join(dir, name))
	}
	src := "import go \"os\"\n\n" +
		"limit := 10\n\n" +
		"fn capped(n Int) Int\n  ensures result < limit\n{\n  n + limit\n}\n\n" +
		"made := " + mk("made-by-a-binding") + "\n" +
		"(a, b) := (" + mk("made-by-a-tuple") + ", 1)\n" +
		"m := {\"k\": " + mk("made-by-a-dict") + "}\n" +
		"(n, _) := ({\"k\": " + mk("made-by-a-dict-in-a-tuple") + "}, 1)\n" +
		"if true {\n  _ := " + mk("made-by-an-if") + "\n}\n" +
		"print(made, a, b, m, n)\n"
	path := filepath.Join(dir, "a.wsk")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	said, err := whiskerCompiler().RunCall(path, "capped", []string{"1"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(said, "contract violated: capped ensures result < limit") {
		t.Errorf("the run said %q", said)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "a.wsk" {
			t.Errorf("the run made %s", e.Name())
		}
	}
}

// A kept binding that stops the program stops it before the function is
// called, so what the run says is not about the function: it is an error.
func TestRunCallThatStopsBeforeTheCallIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.wsk")
	src := "zero := 0\nbad := 1 / zero\n\nfn id(n Int) Int {\n  n\n}\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	said, err := whiskerCompiler().RunCall(path, "id", []string{"1"}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "the program stopped before id was called: ") ||
		!strings.Contains(err.Error(), "Division by zero") {
		t.Fatalf("said %q, error %v", said, err)
	}
}

// A program may declare a function named print of its own, and the mark the
// run prints before the call is still printed: a function that stops is what
// the run says, not a program that stopped before it.
func TestRunCallMarksTheCallThoughTheProgramDeclaresPrint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.wsk")
	src := "fn print(s String) Unit {\n  ()\n}\n\nfn ratio(a Int, b Int) Int {\n  a / b\n}\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	said, err := whiskerCompiler().RunCall(path, "ratio", []string{"1", "0"}, nil, nil)
	if err != nil || !strings.Contains(said, "Division by zero") {
		t.Fatalf("said %q, error %v", said, err)
	}
}

// A call that does not build is an error, not something the run said.
func TestRunCallThatDoesNotBuildIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.wsk")
	if err := os.WriteFile(path, []byte("fn id(n Int) Int {\n  n\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if said, err := whiskerCompiler().RunCall(path, "id", []string{"\"x\""}, nil, nil); err == nil {
		t.Fatalf("no error; the run said %q", said)
	}
}

// A string that is not valid UTF-8 has no spelling in Whisker, so it is given
// as a placeholder, and the run has the bytes in its place.
func TestRunCallPutsTheBytesOfAStringInItsPlace(t *testing.T) {
	src := "fn one(s String) Int\n  ensures result != 1\n{\n  len(s)\n}\n"
	path := filepath.Join(t.TempDir(), "a.wsk")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	c := whiskerCompiler()
	// One byte that is not UTF-8: with the bytes in, len is 1 and the
	// contract breaks. The placeholder itself is longer, and would not.
	said, err := c.RunCall(path, "one", []string{`"whisker-raw-bytes-0"`}, map[string]string{"whisker-raw-bytes-0": "\xff"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(said, "contract violated: one ensures result != 1") {
		t.Errorf("the run did not have the bytes: %q", said)
	}
	said, err = c.RunCall(path, "one", []string{`"whisker-raw-bytes-0"`}, nil, nil)
	if err != nil || said != "" {
		t.Errorf("without them the placeholder is the string: %q, %v", said, err)
	}
}

// The bytes go in the call alone: a literal of the program's own that reads
// as a placeholder does is left as it is, and the bytes inside a list are put
// in too.
func TestRunCallPutsTheBytesInTheCallAlone(t *testing.T) {
	src := "fn one(xs List[String]) Int\n  ensures result != 1\n{\n  if \"whisker-raw-bytes-0\" == \"\" { 0 } else { len(fold(xs, \"\", fn(a, s) { a + s })) }\n}\n"
	path := filepath.Join(t.TempDir(), "a.wsk")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	said, err := whiskerCompiler().RunCall(path, "one", []string{`["whisker-raw-bytes-0"]`}, map[string]string{"whisker-raw-bytes-0": "\xff"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(said, "contract violated: one ensures result != 1") {
		t.Errorf("the run did not have the bytes: %q", said)
	}
}

// A Rune that is no code point has no literal, so it is given as a placeholder
// rune literal, and the run has the Rune in its place: -1 here, which no
// code point is.
func TestRunCallPutsARuneThatIsNoCodePointInItsPlace(t *testing.T) {
	src := "fn code(c Rune) Int\n  ensures result >= 0\n{\n  runeToInt(c)\n}\n"
	path := filepath.Join(t.TempDir(), "a.wsk")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	c := whiskerCompiler()
	said, err := c.RunCall(path, "code", []string{`'\u{100000}'`}, nil, map[rune]rune{0x100000: -1})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(said, "contract violated: code ensures result >= 0") {
		t.Errorf("the run did not have the Rune: %q", said)
	}
	if _, err := c.RunCall(path, "code", []string{`'a'`}, nil, map[rune]rune{0x100000: -1}); err == nil || !strings.Contains(err.Error(), `'\u{100000}'`) {
		t.Errorf("want an error naming the placeholder that is not there, got %v", err)
	}
}

func TestRunCallWithAPlaceholderThatIsNotThereIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.wsk")
	if err := os.WriteFile(path, []byte("fn id(s String) String {\n  s\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := whiskerCompiler().RunCall(path, "id", []string{`"x"`}, map[string]string{"whisker-raw-bytes-0": "\xff"}, nil)
	if err == nil || !strings.Contains(err.Error(), "whisker-raw-bytes-0") {
		t.Fatalf("want an error naming the placeholder, got %v", err)
	}
}

// An installed compiler, with no source tree of Whisker to point the build at,
// keeps the user's go.mod replacing Whisker, and the program then links the
// runtime that replacement holds. Only the runtime the compiler chose is left
// out of the search for initialization code: a replaced one is looked in, so
// the program is not run, and a func init added to it does not run.
func TestRunCallRunsNoInitializationCodeOfAReplacedRuntime(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not installed")
	}
	// The compiler also looks for its source tree from the directory of the
	// executable: a test binary built inside this checkout finds it there.
	if executableInsideCheckout(t) {
		t.Skip("the test binary is inside the Whisker checkout, where the compiler finds its source tree")
	}
	runtimeDir, err := filepath.Abs(filepath.Join("..", "runtime"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	made := filepath.Join(t.TempDir(), "made-by-the-runtime")
	// A copy of the runtime, with an init of its own.
	replaced := filepath.Join(root, "whisker")
	err = filepath.WalkDir(runtimeDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		rel, err := filepath.Rel(runtimeDir, path)
		if err != nil {
			return err
		}
		text, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		to := filepath.Join(replaced, "runtime", rel)
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		return os.WriteFile(to, text, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(root, "app")
	for name, text := range map[string]string{
		filepath.Join(replaced, "go.mod"):                      "module github.com/135yshr/whisker\n\ngo 1.27\n",
		filepath.Join(replaced, "runtime", "rt", "zz_init.go"): fmt.Sprintf("package rt\n\nimport \"os\"\n\nfunc init() {\n\t_ = os.Mkdir(%q, 0o755)\n}\n", made),
		filepath.Join(app, "go.mod"):                           "module example.com/app\n\ngo 1.27\n\nrequire github.com/135yshr/whisker v0.0.0\n\nreplace github.com/135yshr/whisker => ../whisker\n",
		filepath.Join(app, "calc", "calc.go"):                  "package calc\n\nfunc Inc(n int64) int64 { return n + 1 }\n",
		filepath.Join(app, "a.wsk"):                            "import go \"example.com/app/calc\"\n\nfn next(n Int) Int {\n  calc.inc(n)\n}\n",
	} {
		if err = os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Nowhere above the working directory, nor above the test binary, is a
	// source tree of Whisker: the compiler is as one installed.
	t.Chdir(root)
	said, err := whiskerCompiler().RunCall(filepath.Join(app, "a.wsk"), "next", []string{"1"}, nil, nil)
	// The runtime has package variables of its own that are not plain: the
	// search stops on the first, wherever it is.
	if err == nil || !strings.HasPrefix(err.Error(), "github.com/135yshr/whisker/runtime/") ||
		!strings.HasSuffix(err.Error(), "has initialization code, which verify does not run") {
		t.Errorf("said %q, error %v", said, err)
	}
	if _, err := os.Stat(made); err == nil {
		t.Errorf("the run made %s", made)
	}
}

// executableInsideCheckout reports whether the running test binary is in this
// checkout of Whisker, its directory and the checkout's links resolved.
func executableInsideCheckout(t *testing.T) bool {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(exe))
	if err != nil {
		return false
	}
	repo, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	if repo, err = filepath.EvalSymlinks(repo); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(repo, dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
