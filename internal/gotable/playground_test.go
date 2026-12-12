package gotable_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/135yshr/whisker/internal/gotable"
	"github.com/135yshr/whisker/pkg/ast"
	"github.com/135yshr/whisker/pkg/checker"
	"github.com/135yshr/whisker/pkg/interpreter"
	"github.com/135yshr/whisker/pkg/whisker"
)

// run is what the playground page does with a program: read it, check it, and
// run it on the interpreter with the real table of Go packages. It answers what
// was printed and the error the run ended with.
func run(t *testing.T, source string) (string, error) {
	t.Helper()
	prog, perrs := whisker.Parse(source, "test.wsk")
	if len(perrs) > 0 {
		t.Fatalf("parse errors: %v", perrs)
	}
	ti, errs := checker.New().Check(prog)
	if len(errs) > 0 {
		t.Fatalf("checker errors: %v", errs)
	}
	var buf bytes.Buffer
	in := interpreter.New(&buf)
	in.SetTypeInfo(ti)
	in.SetGoPackages(gotable.Packages)
	in.SetGoRuneShapes(gotable.RuneShapes)
	in.SetGoRuneMethods(gotable.RuneMethods)
	in.SetGoRuneParams(gotable.RuneParams)
	err := in.RunSafe(prog)
	return buf.String(), err
}

// The functions of each of the eight packages answer through the real table
// as they do compiled.
func TestRealTableAnswersForEachPackage(t *testing.T) {
	tests := []struct {
		name, imports, call, want string
	}{
		{"strings", `import go "strings"`, `strings.toUpper("whisker")`, "WHISKER"},
		{"strconv", `import go "strconv"`, `unwrapOr(strconv.atoi("12"), -1)`, "12"},
		{"math", `import go "math"`, `math.sqrt(16.0)`, "4"},
		{"math uint64 constant", `import go "math"`, `math.maxUint64`, "18446744073709551615"},
		{"math uint64 constant arithmetic", `import go "math"`, `math.maxUint64 % 1024u`, "1023"},
		{"unicode", `import go "unicode"`, `unicode.isUpper('A')`, "true"},
		{"unicode rune result", `import go "unicode"`, `unicode.toUpper('a')`, "A"},
		{"utf8 rune and int", `import go "unicode/utf8"`, `utf8.decodeRuneInString("字x")`, "(字, 3)"},
		{"utf8 rune constant", `import go "unicode/utf8"`, `utf8.maxRune`, "\U0010ffff"},
		{"utf8 rune in a result", `import go "unicode/utf8"`, `utf8.runeLen('字')`, "3"},
		{"utf8", `import go "unicode/utf8"`, `utf8.runeCountInString("wisp字")`, "5"},
		{"a method answering a rune", `import go "strings"`, `strings.newReader("héllo").readRune()`, "Ok((h, 1))"},
		{"a method of a named slice", `import go "unicode"`, `unicode.turkishCase.toUpper('i')`, "İ"},
		{"a pipe into a rune function", `import go "unicode"`, `'a' |> unicode.toUpper`, "A"},
		{"regexp", `import go "regexp"`, `regexp.matchString("[0-9]+", "a1")?`, "true"},
		{"json", `import go "encoding/json"`, `json.unmarshal("{\"a\": 1}", _)?["a"]`, "1"},
		{"time", `import go "time"`, `time.parseDuration("1m30s")?`, "90000000000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := run(t, tt.imports+"\nprint("+tt.call+")\n")
			if err != nil || out != tt.want+"\n" {
				t.Errorf("printed %q, %v; want %q", out, err, tt.want)
			}
		})
	}
}

// goImportsOf lists the Go packages a program imports.
func goImportsOf(t *testing.T, source string) []string {
	t.Helper()
	prog, perrs := whisker.Parse(source, "x.wsk")
	if len(perrs) > 0 {
		t.Fatalf("parse errors: %v", perrs)
	}
	var paths []string
	for _, s := range prog.Stmts {
		if f, ok := s.(*ast.FetchStmt); ok && f.Go {
			paths = append(paths, f.Path)
		}
	}
	return paths
}

func reachable(paths []string) bool {
	for _, p := range paths {
		if _, ok := gotable.Packages[p]; !ok {
			return false
		}
	}
	return true
}

// Every program in testdata that calls Go prints, on the interpreter, what
// the compiled program prints — when the playground can reach its packages —
// and is refused, printing nothing, when it cannot.
func TestInterpreterMatchesCompiledProgramsThatCallGo(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "testdata", "whisker", "*.wsk"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no programs in testdata (%v)", err)
	}
	ran, refused := 0, 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.wsk") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		paths := goImportsOf(t, string(src))
		if len(paths) == 0 {
			continue
		}
		golden, err := os.ReadFile(strings.TrimSuffix(file, ".wsk") + ".golden")
		if err != nil {
			continue // a program that cannot run here has no golden
		}
		t.Run(filepath.Base(file), func(t *testing.T) {
			if !reachable(paths) {
				refused++
				out, err := run(t, string(src))
				if out != "" || err == nil || !strings.Contains(err.Error(), "not supported in the playground") {
					t.Errorf("want a refusal before any output; printed %q, error %v", out, err)
				}
				return
			}
			ran++
			out, err := run(t, string(src))
			if err != nil {
				t.Fatalf("stopped after printing\n%s\n%v", out, err)
			}
			if out != string(golden) {
				t.Errorf("the interpreter printed\n%s\nthe compiled program printed\n%s", out, golden)
			}
		})
	}
	if ran < 2 || refused == 0 {
		t.Errorf("ran %d programs and refused %d: the testdata no longer covers both", ran, refused)
	}
}

// examplesOf reads each program in examples/, the ones the site and its
// playground show, with what it prints: the .out file beside it.
func examplesOf(t *testing.T) map[string][2]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", "examples", "*.wsk"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][2]string{}
	for _, f := range files {
		code, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(strings.TrimSuffix(f, ".wsk") + ".out")
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(f)] = [2]string{string(code), string(want)}
	}
	if len(out) < 8 {
		t.Fatalf("read only %d examples from examples/", len(out))
	}
	return out
}

// Every example in the playground prints what its .out file says. An example
// that ends with an error has the error's line last in that file, after what
// was printed before it; scripts/check-examples.js compares that line too, in
// the playground's own words.
func TestPlaygroundExamplesRun(t *testing.T) {
	for name, ex := range examplesOf(t) {
		t.Run(name, func(t *testing.T) {
			code, want := ex[0], ex[1]
			out, err := run(t, code)
			if before, _, failed := strings.Cut(want, "ERROR: "); failed {
				if err == nil {
					t.Fatalf("ran to the end, want an error after\n%s", before)
				}
				want = before
			} else if err != nil {
				t.Fatalf("stopped after printing\n%s\n%v", out, err)
			}
			if out != want {
				t.Errorf("printed\n%s\nwant\n%s", out, want)
			}
		})
	}
}

// A refusal with the real table lists all eight packages, sorted.
func TestRefusalListsTheEightPackages(t *testing.T) {
	out, err := run(t, "print(\"before\")\nimport go \"net/http\"\n")
	if out != "" || err == nil {
		t.Fatalf("out %q, err %v", out, err)
	}
	want := "encoding/json, math, regexp, strconv, strings, time, unicode, unicode/utf8"
	if !strings.Contains(err.Error(), want) {
		t.Errorf("refusal %q lacks %q", err, want)
	}
}

// A Go type written as a call converts to it on the interpreter too (#325),
// with the table holding the types that can be converted to, and what is wrong
// with a conversion is a refusal in the same words as the checker's.
func TestRealTableConvertsToGoTypes(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{"prints as the number", `print(time.Duration(5))`, "5"},
		{"has its methods", `print(time.Duration(90000000000).string())`, "1m30s"},
		{"after arithmetic", `print((time.Duration(90) * time.second).string())`, "1m30s"},
		{"a month", `print(time.Month(3).string())`, "March"},
		{"another type with the same representation", `print(time.Month(time.Duration(2)).string())`, "February"},
		{"text read as a time", `print(time.Time("2026-01-02T03:04:05Z").year())`, "2026"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := run(t, "import go \"time\"\n"+tt.src+"\n")
			if err != nil || out != tt.want+"\n" {
				t.Errorf("printed %q, %v; want %q", out, err, tt.want)
			}
		})
	}
}

func TestRealTableRefusesWhatCannotBeConverted(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{"lowercase", `print(time.duration(5))`, "time.duration is a Go type; write time.Duration(5)"},
		{"a float", `print(time.Duration(1.5))`, "time.Duration"},
		{"text", `print(time.Duration("x"))`, "time.Duration"},
		{"no argument", `print(time.Duration())`, "time.Duration converts one value but got 0"},
		{"two arguments", `print(time.Duration(1, 2))`, "time.Duration converts one value but got 2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := run(t, "import go \"time\"\n"+tt.src+"\n")
			if out != "" || err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("printed %q, error %v; want a refusal containing %q", out, err, tt.want)
			}
		})
	}
}
