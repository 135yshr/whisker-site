package cli

import (
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/135yshr/whisker/compiler"
	"github.com/135yshr/whisker/pkg/ast"
	"github.com/135yshr/whisker/pkg/goreader"
	"github.com/135yshr/whisker/pkg/token"
	"github.com/135yshr/whisker/pkg/types"
	"github.com/135yshr/whisker/pkg/verify"
	rttesting "github.com/135yshr/whisker/runtime/testing"
)

// newGoRun builds what runs the Go functions a proof read, compiled, to be
// compared with their model. A test stands in Go with a bug planted.
var newGoRun = func(b verify.GoBuild, funcs []*goreader.Func) (verify.GoRun, error) {
	run, err := verify.BuildGoRunner(b, funcs)
	if err != nil {
		return nil, err
	}
	return run, nil
}

// runCall runs the function fn of the program in path on args (see
// verify.Report.Raw for raw and verify.Report.Runes for runes), built as
// `whisker run` builds it (see compiler.RunCall). A test stands in a run.
var runCall = func(path, fn string, args []string, raw map[string]string, runes map[rune]rune) (string, error) {
	return compiler.New(nil).RunCall(path, fn, args, raw, runes)
}

// propSettings is the seed and the number of inputs that the Go functions of
// every file are compared on, read once, when a Go function is first compared:
// a verify that compares none does not fail on a variable it never uses. A
// seed given with -seed is the one used, and the environment's is not read;
// WHISKER_PROP_COUNT is read either way.
type propSettings struct {
	given *uint64

	read  bool
	seed  uint64
	count int
	err   error
}

// get reads the settings the first time it is called, and answers them.
func (s *propSettings) get() (seed uint64, count int, err error) {
	if !s.read {
		s.read = true
		s.count, s.err = rttesting.PropCount()
		switch {
		case s.err != nil:
		case s.given != nil:
			s.seed = *s.given
		default:
			s.seed, _, s.err = rttesting.PropConfig()
		}
	}
	return s.seed, s.count, s.err
}

// goComparer compares the Go functions the proofs of a file read with their
// model: each once, on inputs drawn as settings say. One program runs them
// all, built in the build directory gp was read in, and built again only for
// a proof that reads a function it was not built for.
type goComparer struct {
	gp       types.GoPackages
	z3       string
	settings *propSettings

	run      verify.GoRun
	builtFor []*goreader.Func
	compared map[*goreader.Func]*verify.GoMismatch
}

// buildDir is what the compiler's Go packages say of where they were read.
type buildDir interface {
	BuildDir() (string, func(dir string, args ...string) *exec.Cmd)
}

// apply compares the Go functions a proof read, and takes the proof back
// when the model of one of them differs from Go, or when they could not be
// compared: what was proved is a fact about the model, and the model has to
// be Go's. A counterexample stands: a run of the function decides it (see
// confirmInGo). The error is a setting of the inputs that is not valid, which
// stops the whole run.
func (c *goComparer) apply(o *outcome, funcs []*goreader.Func) error {
	if len(funcs) == 0 {
		return nil
	}
	if _, _, err := c.settings.get(); err != nil {
		return err
	}
	var differ []string
	for _, f := range funcs {
		m, err := c.compare(funcs, f)
		if err != nil {
			if o.rep.Status == verify.Proved {
				o.rep = verify.Report{Func: o.rep.Func, Status: verify.Unknown,
					Detail: "the Go functions it reads could not be compared with Go: " + firstLine(err.Error())}
			}
			return nil
		}
		if m != nil {
			o.differs = append(o.differs, m.String())
			differ = append(differ, f.Qualified)
		}
	}
	if len(differ) > 0 && o.rep.Status == verify.Proved {
		o.rep = verify.Report{Func: o.rep.Func, Status: verify.Unknown,
			Detail: fmt.Sprintf("its proof rests on the model of %s, which differs from Go", strings.Join(differ, ", "))}
	}
	return nil
}

// compare compares f, one of funcs, building the program for them first
// when it was not built for f.
func (c *goComparer) compare(funcs []*goreader.Func, f *goreader.Func) (*verify.GoMismatch, error) {
	if m, ok := c.compared[f]; ok {
		return m, nil
	}
	if !slices.Contains(c.builtFor, f) {
		all := slices.Clone(c.builtFor)
		for _, g := range funcs {
			if !slices.Contains(all, g) {
				all = append(all, g)
			}
		}
		run, err := c.build(all)
		if err != nil {
			return nil, err
		}
		c.run, c.builtFor = run, all
	}
	seed, count, err := c.settings.get()
	if err != nil {
		return nil, err
	}
	m, err := verify.DiffGo(f, c.run, c.z3, seed, count)
	if err != nil {
		return nil, err
	}
	if c.compared == nil {
		c.compared = map[*goreader.Func]*verify.GoMismatch{}
	}
	c.compared[f] = m
	return m, nil
}

// build builds the program for funcs.
func (c *goComparer) build(funcs []*goreader.Func) (verify.GoRun, error) {
	bd, ok := c.gp.(buildDir)
	if !ok {
		return nil, errors.New("the Go packages were not read in a build directory")
	}
	dir, goCmd := bd.BuildDir()
	if dir == "" {
		return nil, errors.New("the Go packages were not read in a build directory")
	}
	return newGoRun(verify.GoBuild{Dir: dir, Go: goCmd}, funcs)
}

// confirmInGo runs each function of the file that reads Go, and has a
// counterexample, on it, built as `whisker run` builds it but with none of
// the effects of the file's top level (see compiler.RunCall): the counterexample
// is one only if the run breaks too, on a contract or a defect. One the run
// does not break, or that could not be run, is unknown.
func confirmInGo(path string, order []*ast.FuncStmt, outcomes map[string]*outcome) {
	for _, fn := range order {
		o := outcomes[fn.Name]
		if o == nil || o.err != nil || o.skipped != "" || o.rep.Status != verify.Counterexample || len(o.reads) == 0 {
			continue
		}
		call := showCall(fn.Name, o.rep.Args, o.rep.Raw, o.rep.Runes)
		said, err := runCall(path, fn.Name, o.rep.Args, o.rep.Raw, o.rep.Runes)
		switch {
		case err != nil:
			o.rep = verify.Report{Func: fn.Name, Status: verify.Unknown, InGo: o.rep.InGo,
				Detail: fmt.Sprintf("the solver found %s, which breaks %s, but a run of %s in Go could not be made to confirm it: %s",
					o.rep.Detail, o.rep.Violates, call, firstLine(err.Error()))}
		case said == "":
			o.rep = verify.Report{Func: fn.Name, Status: verify.Unknown,
				Detail: fmt.Sprintf("the solver found %s, which breaks %s, but a run of %s in Go returns, so it is not reported as a counterexample",
					o.rep.Detail, o.rep.Violates, call)}
		case strings.Contains(said, "contract violated: "+fn.Name+" requires "):
			// The run never got to the function's body: the input is one the
			// function is not given.
			o.rep = verify.Report{Func: fn.Name, Status: verify.Unknown,
				Detail: fmt.Sprintf("the solver found %s, which breaks %s, but a run of %s in Go stops on the requires of %s, which the input does not satisfy there, so it is not reported as a counterexample",
					o.rep.Detail, o.rep.Violates, call, fn.Name)}
		default:
			o.run = firstLine(said)
		}
	}
}

// showCall writes a call of fn on args as the user is shown it: a placeholder
// for bytes (see verify.Report.Raw), an argument or inside one, is the bytes,
// quoted, and one for a Rune that is no code point (see verify.Report.Runes)
// is the number it is, as the counterexample shows it.
func showCall(fn string, args []string, raw map[string]string, runes map[rune]rune) string {
	shown := make([]string, len(args))
	for i, a := range args {
		for placeholder, value := range raw {
			a = strings.ReplaceAll(a, strconv.Quote(placeholder), strconv.Quote(value))
		}
		for placeholder, value := range runes {
			a = strings.ReplaceAll(a, token.QuoteRune(placeholder), strconv.Itoa(int(value)))
		}
		shown[i] = a
	}
	return fmt.Sprintf("%s(%s)", fn, strings.Join(shown, ", "))
}

// firstLine is the first line of s.
func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}
