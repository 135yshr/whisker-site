package whisker_test

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/135yshr/whisker/internal/gotable"
	"github.com/135yshr/whisker/pkg/ast"
	"github.com/135yshr/whisker/pkg/checker"
	"github.com/135yshr/whisker/pkg/interpreter"
	"github.com/135yshr/whisker/pkg/whisker"
)

// interpret runs a program on the playground's backend and answers what it
// printed, with the error it stopped on, if any.
func interpret(t *testing.T, source string) string {
	t.Helper()
	prog, errs := parse(source)
	if len(errs) > 0 {
		t.Fatalf("parse: %v", errs)
	}
	ti, checkErrs := checker.New().Check(prog)
	if len(checkErrs) > 0 {
		t.Fatalf("check: %v", checkErrs)
	}
	var buf bytes.Buffer
	in := interpreter.New(&buf)
	in.SetTypeInfo(ti)
	in.SetGoPackages(gotable.Packages)
	in.SetGoRuneShapes(gotable.RuneShapes)
	in.SetGoRuneMethods(gotable.RuneMethods)
	in.SetGoRuneParams(gotable.RuneParams)
	if err := in.RunSafe(prog); err != nil {
		t.Fatalf("stopped on an uncaught error after printing\n%s\n%v", buf.String(), err)
	}
	return buf.String()
}

func parse(source string) (*ast.Program, []*whisker.ParseError) {
	return whisker.Parse(source, "prog.wsk")
}

var goImport = regexp.MustCompile(`(?m)^import go (?:\w+ )?"([^"]+)"`)

// unreachableGo says whether a program imports a Go package the playground
// cannot reach, and which.
func unreachableGo(source string) (string, bool) {
	for _, m := range goImport.FindAllStringSubmatch(source, -1) {
		if _, ok := gotable.Packages[m[1]]; !ok {
			return m[1], true
		}
	}
	return "", false
}

// TestWhiskerProgramsRunOnTheInterpreter runs each program in testdata/whisker
// on the interpreter, and holds what it prints to the golden of the compiled
// program where there is one.
func TestWhiskerProgramsRunOnTheInterpreter(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "testdata", "whisker", "*.wsk"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no Whisker programs in testdata/whisker (%v)", err)
	}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			src, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if path, ok := unreachableGo(string(src)); ok {
				t.Skip("calls Go's " + path + ", which the playground cannot reach")
			}
			// More turns than the interpreter's step limit allows: it is
			// checked against the compiled program only.
			if strings.HasSuffix(file, "_deep.wsk") {
				t.Skip("runs more turns than the interpreter allows")
			}
			if strings.HasSuffix(file, "_test.wsk") {
				t.Skip("a test file is run by whisker test")
			}
			got := interpret(t, string(src))
			want, err := os.ReadFile(strings.TrimSuffix(file, ".wsk") + ".golden")
			if err != nil {
				return
			}
			if got != string(want) {
				t.Errorf("the interpreter printed\n%s\nthe compiled program printed\n%s", got, want)
			}
		})
	}
}

func TestPredeclaredNamesCanBeBoundAgain(t *testing.T) {
	for src, want := range map[string]string{
		"print(true, false)\n":                                    "true false\n",
		"true := 5\nprint(true)\n":                                "5\n",
		"effect fn show(nil Int) { print(nil) }\nshow(3)\n":       "3\n",
		"print := fn(x) { x }\ny := print(2)\n":                   "",
		"tama := \"cat\"\nprint(tama)\n":                          "cat\n",
		"xs := [1, 2, 3]\nxs |> map(fn(x) { x * 10 }) |> print\n": "[10, 20, 30]\n",
	} {
		if got := interpret(t, src); got != want {
			t.Errorf("%q printed %q, want %q", src, got, want)
		}
	}
}

// TestABodyOfOneExpressionIsItsResult covers #200: a named function or method
// with a result type and a body of one expression returns that expression,
// as a lambda does. One expression, not one line: a pipe may span lines.
func TestABodyOfOneExpressionIsItsResult(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"fn double(x Int) Int { x * 2 }\nprint(double(4))\n", "8\n"},
		{"fn total(xs List) Int {\n  xs\n    |> filter(fn(x) { x > 0 })\n    |> fold(0, fn(a, x) { a + x })\n}\nprint(total([1, -2, 3]))\n", "4\n"},
		{"fn sq(x Int) Int { x * x }\nprint(sq(5))\n", "25\n"},
		{"fn sign(n Int) String { match n { 0 => \"zero\", _ if n < 0 => \"neg\", _ => \"pos\" } }\nprint(sign(-3))\n", "neg\n"},
		{"effect fn show(s String) { print(s) }\nr := show(\"once\")\nprint(r)\n", "once\n()\n"},
		{"fn early(n Int) Int {\n  if n < 0 {\n    0\n  } else {\n    n\n  }\n}\nprint(early(-1), early(5))\n", "0 5\n"},
	} {
		src, want := tc.src, tc.want
		if got := interpret(t, src); got != want {
			t.Errorf("%q printed %q, want %q", src, got, want)
		}
	}
}

// TestALongerBodyYieldsItsLastExpression: the value of a body is its last
// expression, however many statements come before it.
func TestALongerBodyYieldsItsLastExpression(t *testing.T) {
	src := "fn f(x Int) Int {\n  y := x + 1\n  y\n}\nprint(f(1))\n"
	prog, errs := whisker.Parse(src, "p.wsk")
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if _, checkErrs := checker.New().Check(prog); len(checkErrs) != 0 {
		t.Errorf("checked with %v, want none", checkErrs)
	}
}

// TestABodyThatEndsInABindingStillNeedsReturn: a body whose last statement is
// not an expression has no value to give.
func TestABodyThatEndsInABindingStillNeedsReturn(t *testing.T) {
	src := "fn f(x Int) Int {\n  y := x + 1\n}\nprint(f(1))\n"
	prog, errs := whisker.Parse(src, "p.wsk")
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	_, checkErrs := checker.New().Check(prog)
	if len(checkErrs) == 0 || !strings.Contains(checkErrs[0].Error(), "does not return on all paths") {
		t.Errorf("checked with %v, want a missing-return error", checkErrs)
	}
}

// TestWhiskerErrorsSpeakWhisker: a Whisker program's compile errors name
// Whisker's words and types, never the retired ones the checker's
// internal vocabulary came from. The voice — "error: …" — stays.
func TestWhiskerErrorsSpeakWhisker(t *testing.T) {
	retiredWords := regexp.MustCompile(`\b(nyan|bring|sniff|scratch|purr|bolt|slink|peek|nab|paw|kitty|pose|trill|breed|collar|groom|litter|basket|furball|catnap|tag)\b`)
	for src, want := range map[string]string{
		"d := {\"a\": 1}\nn Int := d\n":       "assigned Dict[Dynamic]",
		"f := fn(x Int) { x }\nn Int := f\n":  "assigned fn(Int) Int",
		"import \"file\"\nfile := 1\n":        "use an alias to rename the import (e.g., import f \"file\")",
		"n := 0\nif true {\n  n = n + 1\n}\n": "use n := ... to declare a new one",

		"type S struct {\n  A\n  B\n}\nfn f(s S) Int {\n  match s {\n    A => 1\n  }\n}\n": "match does not cover B",
	} {
		prog, errs := whisker.Parse(src, "p.wsk")
		if len(errs) > 0 {
			t.Fatalf("%q: parse: %v", src, errs)
		}
		_, checkErrs := checker.New().Check(prog)
		var msgs []string
		for _, e := range checkErrs {
			msgs = append(msgs, e.Error())
		}
		all := strings.Join(msgs, "\n")
		if !strings.Contains(all, want) {
			t.Errorf("%q: errors\n%s\nwant one containing %q", src, all, want)
		}
		if w := retiredWords.FindString(all); w != "" {
			t.Errorf("%q: errors\n%s\nuse the retired word %q", src, all, w)
		}
	}
}

// TestAUserTypeKeepsItsNameInErrors: only the built-in types' spellings are
// Whisker's; a type the program declared is named as it was declared, even
// when its name is one of the words the checker's internal vocabulary uses.
func TestAUserTypeKeepsItsNameInErrors(t *testing.T) {
	for src, want := range map[string]string{
		"type furball struct { n Int }\nx Int := furball(1)\n":                "assigned furball",
		"type basket struct { n Int }\nf := fn(b basket) { b }\nx Int := f\n": "assigned fn(basket) basket",
	} {
		prog, errs := whisker.Parse(src, "p.wsk")
		if len(errs) > 0 {
			t.Fatalf("%q: parse: %v", src, errs)
		}
		_, checkErrs := checker.New().Check(prog)
		var msgs []string
		for _, e := range checkErrs {
			msgs = append(msgs, e.Error())
		}
		if all := strings.Join(msgs, "\n"); !strings.Contains(all, want) {
			t.Errorf("%q: errors\n%s\nwant one containing %q", src, all, want)
		}
	}
}

// TestThePlaygroundNamesAnImportAsWhiskerWritesIt: the interpreter, told it
// runs Whisker, says back an import the way Whisker wrote it.
func TestThePlaygroundNamesAnImportAsWhiskerWritesIt(t *testing.T) {
	for src, want := range map[string]string{
		"import \"file\"\n":                   `import "file" is not supported in the playground`,
		"import go \"strings\"\n":             `import go "strings" is not supported in the playground`,
		"import go s \"strings\"\nprint(1)\n": `import go s "strings" is not supported in the playground`,
	} {
		prog, errs := whisker.Parse(src, "p.wsk")
		if len(errs) > 0 {
			t.Fatalf("%q: parse: %v", src, errs)
		}
		ti, _ := checker.New().Check(prog)
		var buf bytes.Buffer
		in := interpreter.New(&buf)
		in.SetTypeInfo(ti)
		err := in.RunSafe(prog)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: stopped with %v, want %q", src, err, want)
		}
	}
}

func TestABlockCommentIsWhitespaceInsideAnExpression(t *testing.T) {
	src := "n := 1 /* note */ + 2\nprint(n /* end */)\n"
	if got := interpret(t, src); got != "3\n" {
		t.Errorf("printed %q, want %q", got, "3\n")
	}
}

func TestAnImportAliasTakesOverAPredeclaredName(t *testing.T) {
	prog, errs := whisker.Parse("import nil \"file\"\nx := nil.snoop\n", "p.wsk")
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	v := prog.Stmts[1].(*ast.VarStmt).Value
	m, ok := v.(*ast.MemberExpr)
	if !ok {
		t.Fatalf("value is %T, want a member read", v)
	}
	if id, ok := m.Object.(*ast.Ident); !ok || id.Name != "nil" {
		t.Errorf("object is %#v, want the package nil", m.Object)
	}
}

// TestTheInterpreterPrintsWhatTheCompiledProgramPrints runs each program in
// testdata/whisker that has a .golden file — the output of the compiled
// program, which the compiler's own test holds it to — on the interpreter,
// and compares. This is how the playground is kept answering as the CLI does.
func TestTheInterpreterPrintsWhatTheCompiledProgramPrints(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "testdata", "whisker", "*.wsk"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no Whisker programs in testdata/whisker (%v)", err)
	}
	ran := 0
	for _, file := range files {
		// A test file is run by the test runner, which the playground has not.
		if strings.HasSuffix(file, "_test.wsk") {
			continue
		}
		// A program that runs more turns than the interpreter's step limit
		// allows is checked against the compiled program only.
		if strings.HasSuffix(file, "_deep.wsk") {
			continue
		}
		golden, err := os.ReadFile(strings.TrimSuffix(file, ".wsk") + ".golden")
		if err != nil {
			continue
		}
		ran++
		t.Run(filepath.Base(file), func(t *testing.T) {
			src, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if path, ok := unreachableGo(string(src)); ok {
				t.Skip("calls Go's " + path + ", which the playground cannot reach")
			}
			if got := interpret(t, string(src)); got != string(golden) {
				t.Errorf("the interpreter printed\n%s\nthe compiled program printed\n%s", got, golden)
			}
		})
	}
	if ran == 0 {
		t.Fatal("no golden files in testdata/whisker")
	}
}

func TestWhiskerParserFixes(t *testing.T) {
	for src, want := range map[string]string{
		"x := 1 /*\n*/ y := 2\nprint(x + y)\n": "3\n",
		"true := 1\nprint(true)\n":             "1\n",
		"type Box struct { n Int }\nfn get(true Box) Int { true.n }\nprint(get(Box(3)))\n": "3\n",
		"type Int = String\nx Int := \"cat\"\nprint(x)\n":                                  "cat\n",
	} {
		if got := interpret(t, src); got != want {
			t.Errorf("%q printed %q, want %q", src, got, want)
		}
	}
	for src, want := range map[string]string{
		"x := 1 let y = 2\n":   "expected end of line but got let",
		"import \"fi\\qle\"\n": "unknown escape",
	} {
		_, errs := whisker.Parse(src, "p.wsk")
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), want) {
			t.Errorf("%q: errors %v, want one containing %q", src, errs, want)
		}
	}
	prog, errs := whisker.Parse("import go \"example.com/tama\"\n", "p.wsk")
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if name := prog.Stmts[0].(*ast.FetchStmt).Name(); name != "tama" {
		t.Errorf("a Go package at example.com/tama is named %q, want tama", name)
	}
}
