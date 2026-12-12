package compiler

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/135yshr/whisker/pkg/ast"
	"github.com/135yshr/whisker/pkg/goreader"
	"github.com/135yshr/whisker/pkg/token"
)

// RunCallTimeout is how long a run of RunCall may take.
const RunCallTimeout = 30 * time.Second

// RunCall builds the program in srcPath as one that does nothing but call fn
// on args, each a Whisker expression, and runs it: verify asks it whether a
// counterexample the solver found breaks the function in Go too.
//
// Only the program's declarations are kept (see declarationsOf): its top
// level is where it has effects, and a run that confirms a counterexample
// must have none. The run is the build `whisker run` makes, contracts
// checked, in the build directory rather than the program's. When it stops on a defect,
// a broken contract, a division by zero or a Go function that panicked, what
// it wrote to its error stream is answered; when it returns, "". An error is a
// program that could not be built or run, one that stopped before fn was
// called (on a binding it keeps), or a run that took longer than
// RunCallTimeout. A program that links a package with initialization code,
// of the user's module or of a module it requires (see
// goreader.FindInitCode), is not run: that is an error too. The run is in an empty directory of its own, with nothing of the
// environment but PATH and the temporary directory (see goreader.RunEnv).
//
// A string that is not valid UTF-8 cannot be written in Whisker, which has no
// escape for a byte. Such an argument is written as a placeholder, a string
// literal of text that is not the string's, and raw maps each placeholder to
// the bytes it stands for: they are put in the literal's place in the call,
// before it is made into Go, so a literal of the program's own that reads the
// same is left as it is. A placeholder that is not in the call exactly once is
// an error.
//
// A Rune that is no code point has no literal either: it is written as a
// placeholder rune literal, and runes maps each placeholder to the Rune it
// stands for, put in the literal's place in the same way.
func (c *Compiler) RunCall(srcPath, fn string, args []string, raw map[string]string, runes map[rune]rune) (string, error) {
	source, err := os.ReadFile(srcPath)
	if err != nil {
		return "", &ReadError{Path: srcPath, Err: err}
	}
	name := filepath.Base(srcPath)
	prog, err := c.parse(string(source), name)
	if err != nil {
		return "", err
	}
	// The program prints a mark right before the call, so that a run that
	// stops before it, on a binding that is kept, is told from one the
	// function stopped. The mark is bound in Whisker, where it holds its place
	// among the statements, and printed in the Go made of it, by the runtime
	// itself: a print of the program's own cannot take it over.
	var nonce [8]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return "", err
	}
	mark := "whisker-confirm-" + hex.EncodeToString(nonce[:])
	call, err := c.parse(fmt.Sprintf("_ := %q\n_ := %s(%s)\n", mark, fn, strings.Join(args, ", ")), name)
	if err != nil {
		return "", err
	}
	err = putRawBytes(call.Stmts, raw, runes)
	if err != nil {
		return "", err
	}
	prog.Stmts = append(declarationsOf(prog), call.Stmts...)

	site, err := newBuildSite("whisker-confirm-*", srcPath)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(site.dir)
	goCode, err := c.compileProgToGo(prog, name, site)
	if err != nil {
		return "", err
	}
	bound := fmt.Sprintf("_ = rt.NewString(%q)", mark)
	if strings.Count(goCode, bound) != 1 {
		return "", errors.New("error: Cannot mark the call in the program built to run it")
	}
	goCode = strings.Replace(goCode, bound, fmt.Sprintf("rt.Print(rt.NewString(%q))", mark), 1)
	err = c.finishBuildDir(site, buildFile{"main.go", goCode})
	if err != nil {
		return "", err
	}
	// What a package the program links does when it starts was never read,
	// so a program that would do it is not run. The program itself, whose
	// top level keeps only plain values (see declarationsOf), is left out,
	// and so is Whisker's runtime, which `whisker run` links as well, but
	// only the runtime the compiler chose: its own source tree, or the
	// release it requires, not one the user's go.mod replaces it with.
	gomod, err := os.ReadFile(filepath.Join(site.dir, "go.mod"))
	if err != nil {
		return "", fmt.Errorf("error: Cannot read the build module: %w", err)
	}
	trusted := []goreader.Trusted{{Path: modulePath(string(gomod))}}
	if site.userPath != whiskerModulePath {
		trusted = append(trusted, goreader.Trusted{Path: whiskerModulePath, Dir: c.findModuleRoot()})
	}
	found, err := goreader.FindInitCode(c.goCommand, site.dir, []string{"."}, trusted)
	if err != nil {
		return "", err
	}
	if found != nil {
		return "", found
	}
	bin := filepath.Join(site.dir, "confirm")
	build := c.goCommand(site.dir, "build", "-o", bin, ".")
	var buildOut bytes.Buffer
	build.Stderr = &buildOut
	err = build.Run()
	if err != nil {
		return "", site.withGoWorkNote(fmt.Errorf("error: go build failed: %w\n%s", err, strings.TrimSpace(buildOut.String())))
	}

	ctx, cancel := context.WithTimeout(context.Background(), RunCallTimeout)
	defer cancel()
	// It runs in a directory of its own, with nothing of the environment but
	// what a program needs.
	home, err := os.MkdirTemp("", "whisker-confirm-run-*")
	if err != nil {
		return "", fmt.Errorf("error: Cannot create a directory to run in: %w", err)
	}
	defer os.RemoveAll(home)
	run := exec.CommandContext(ctx, bin)
	run.Dir, run.Env = home, goreader.RunEnv(home)
	var stdout, stderr bytes.Buffer
	run.Stdout, run.Stderr = &stdout, &stderr
	err = run.Run()
	if ctx.Err() != nil {
		return "", fmt.Errorf("error: the run did not end within %s", RunCallTimeout)
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && !strings.Contains(stdout.String(), mark) {
		said := strings.TrimSpace(stderr.String())
		if said == "" {
			said = fmt.Sprintf("it exited with status %d", exit.ExitCode())
		}
		return "", fmt.Errorf("error: the program stopped before %s was called: %s", fn, said)
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		if text := strings.TrimSpace(stderr.String()); text != "" {
			return text, nil
		}
		return fmt.Sprintf("it exited with status %d", exit.ExitCode()), nil
	}
	if err != nil {
		return "", fmt.Errorf("error: the run could not start: %w", err)
	}
	return "", nil
}

// declarationsOf is what a program declares, with nothing it does: imports,
// functions and types, and the bindings of its top level whose value is plain
// (see plainValue), so cannot have an effect. Every other statement of the top
// level is left out, a binding with a call in it too, whether that call has
// effects or not: a function that relies on one does not build, and is not
// run.
func declarationsOf(prog *ast.Program) []ast.Stmt {
	var kept []ast.Stmt
	for _, s := range prog.Stmts {
		switch s := s.(type) {
		case *ast.FetchStmt, *ast.FuncStmt, *ast.StructStmt, *ast.AliasStmt, *ast.NewTypeStmt:
			kept = append(kept, s)
		case *ast.VarStmt:
			if s.Name != "_" && plainValue(s.Value) {
				kept = append(kept, s)
			}
		case *ast.DestructStmt:
			if plainValue(s.Value) {
				kept = append(kept, s)
			}
		}
	}
	return kept
}

// plainValue reports whether e is made only of what cannot do anything:
// literals, names, operators, indexing, a record update, and lists, tuples and
// dicts of those. Each kind is named here and its parts looked at here, so a
// kind of expression this does not know, a call, a pipe, a member, a lambda or
// a match among them, is not plain, whatever it holds.
func plainValue(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.IntLit, *ast.UIntLit, *ast.RuneLit, *ast.FloatLit, *ast.StringLit, *ast.BoolLit, *ast.UnitLit, *ast.Ident:
		return true
	case *ast.UnaryExpr:
		return plainValue(e.Right)
	case *ast.BinaryExpr:
		return plainValue(e.Left) && plainValue(e.Right)
	case *ast.IndexExpr:
		return plainValue(e.Left) && plainValue(e.Index)
	case *ast.ListLit:
		return allPlain(e.Items)
	case *ast.TupleLit:
		return allPlain(e.Elems)
	case *ast.MapLit:
		return allPlain(e.Keys) && allPlain(e.Vals)
	case *ast.UpdateExpr:
		for _, f := range e.Fields {
			if !plainValue(f.Value) {
				return false
			}
		}
		return plainValue(e.Base)
	}
	return false
}

// allPlain reports whether every one of es is a plain value.
func allPlain(es []ast.Expr) bool {
	for _, e := range es {
		if !plainValue(e) {
			return false
		}
	}
	return true
}

// putRawBytes puts, in each string literal of stmts that is a placeholder of
// raw, the bytes it stands for, and in each rune literal that is a placeholder
// of runes, the Rune it stands for (see RunCall). Each placeholder must be
// there exactly once.
func putRawBytes(stmts []ast.Stmt, raw map[string]string, runes map[rune]rune) error {
	if len(raw) == 0 && len(runes) == 0 {
		return nil
	}
	found := map[string]int{}
	foundRunes := map[rune]int{}
	seen := map[uintptr]bool{}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Pointer:
			if v.IsNil() || seen[v.Pointer()] {
				return
			}
			seen[v.Pointer()] = true
			if lit, ok := v.Interface().(*ast.StringLit); ok {
				if value, ok := raw[lit.Value]; ok {
					found[lit.Value]++
					lit.Value = value
				}
				return
			}
			if lit, ok := v.Interface().(*ast.RuneLit); ok {
				if value, ok := runes[lit.Value]; ok {
					foundRunes[lit.Value]++
					lit.Value = value
				}
				return
			}
			walk(v.Elem())
		case reflect.Struct:
			for i := range v.NumField() {
				if v.Type().Field(i).IsExported() {
					walk(v.Field(i))
				}
			}
		case reflect.Slice, reflect.Array:
			for i := range v.Len() {
				walk(v.Index(i))
			}
		}
	}
	walk(reflect.ValueOf(stmts))
	for placeholder := range raw {
		if found[placeholder] != 1 {
			return fmt.Errorf("error: Cannot put the bytes of an argument in the program built to run it: %s is not in the call once", strconv.Quote(placeholder))
		}
	}
	for placeholder := range runes {
		if foundRunes[placeholder] != 1 {
			return fmt.Errorf("error: Cannot put a Rune of an argument in the program built to run it: %s is not in the call once", token.QuoteRune(placeholder))
		}
	}
	return nil
}
