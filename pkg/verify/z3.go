package verify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Status is what became of verifying one function.
type Status string

const (
	// Proved: no input breaks the contract.
	Proved Status = "proved"
	// Counterexample: the solver found an input that does.
	Counterexample Status = "counterexample"
	// Unknown: the solver gave no answer, or not in time.
	Unknown Status = "unknown"
	// Skipped: the function is outside what is translated.
	Skipped Status = "skipped"
)

// Report is the outcome for one function.
type Report struct {
	Func   string
	Status Status
	// Detail is, for a counterexample, the input that breaks the contract
	// (`x = -9223372036854775808`); for unknown and skipped, the reason.
	Detail string
	// Violates says which obligation the counterexample breaks.
	Violates string
	// InGo says, for a counterexample, where the Go functions the proof
	// expanded returned on it: `calc.Add returned at calc/calc.go:4`.
	InGo []string
	// ReadsGo names the Go functions the proof expanded, as
	// Verification.ReadsGo does.
	ReadsGo []string
	// Args is, for a counterexample, its input as the arguments of a call of
	// the function, one Whisker expression per parameter, for a run to try.
	Args []string
	// Raw is, for a counterexample, the strings of Args that are not valid
	// UTF-8, which Whisker cannot write: each is a placeholder literal in
	// Args, mapped to the bytes it stands for. A run replaces them.
	Raw map[string]string
	// Runes is, for a counterexample, the Runes of Args that are no code
	// point, which no rune literal writes: each is a placeholder rune literal
	// in Args, mapped to the Rune it stands for. A run replaces them.
	Runes map[rune]rune
}

// DefaultTimeout is how long the solver is given for each obligation.
const DefaultTimeout = 10 * time.Second

// ErrNoSolver is returned when z3 cannot be found.
var ErrNoSolver = errors.New("error: z3 was not found on your PATH\n" +
	"  verify needs the z3 solver. Install it, then try again:\n" +
	"    macOS:           brew install z3\n" +
	"    Debian, Ubuntu:  apt install z3\n" +
	"    anywhere:        pip install z3-solver")

// FindSolver looks z3 up on the PATH.
func FindSolver() (string, error) {
	path, err := exec.LookPath("z3")
	if err != nil {
		return "", ErrNoSolver
	}
	return path, nil
}

// Run puts every obligation of v to the solver at z3, each given at most
// timeout. The function is proved when every obligation is unsatisfiable; a
// satisfiable one is a counterexample, and the model is read back as the
// parameters' values.
func Run(v *Verification, z3 string, timeout time.Duration) (Report, error) {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	rep, err := run(v, z3, timeout)
	rep.ReadsGo = v.ReadsGo
	return rep, err
}

func run(v *Verification, z3 string, timeout time.Duration) (Report, error) {
	rep := Report{Func: v.Func, Status: Proved}
	for _, o := range v.Obligations {
		verdict, model, agree, err := solve(z3, o.Script, withTraces(v.Params, o.traces), v.bytesArgs, timeout)
		if err != nil {
			return Report{}, err
		}
		switch verdict {
		case "unsat":
		case "sat":
			for _, p := range v.Params {
				if _, ok := model[p.Sym]; !ok {
					return Report{Func: v.Func, Status: Unknown, Violates: o.Description,
						Detail: "the solver found a violation but did not give a complete input for it"}, nil
				}
			}
			if isFinite, ok := finite(v.Params, model); !ok || !isFinite {
				// The solver gave a dict a value under every key it does not
				// name, which no dict has. Asked again for dicts of finitely
				// many keys, it either finds one that breaks the contract too
				// or the answer is not known.
				var again map[string]sexp
				if ok {
					again, agree = v.finiteModel(z3, o, timeout)
				}
				if again == nil {
					return Report{Func: v.Func, Status: Unknown, Violates: o.Description,
						Detail: "the solver found a violation only for a dict that holds a value under every key, which no dict does"}, nil
				}
				model = again
			}
			if v.bytesLoose {
				return Report{Func: v.Func, Status: Unknown, Violates: o.Description,
					Detail: fmt.Sprintf("the solver found %s, but it takes the bytes of a string in a function given to map, filter or fold, which are not checked against the string, so this may not be a real counterexample",
						formatModel(v.Params, model))}, nil
			}
			if !agree {
				return Report{Func: v.Func, Status: Unknown, Violates: o.Description,
					Detail: fmt.Sprintf("the solver found %s, but its bytes of a string did not match the string, so this may not be a real counterexample",
						formatModel(v.Params, model))}, nil
			}
			inGo := traced(o.traces, model)
			if reliesOn := append(append([]string{}, v.Calls...), v.Group...); len(reliesOn) > 0 {
				confirmed, ok := v.confirm(z3, o, model, timeout)
				if !ok {
					// The solver was given what the callees promise, not what
					// they do, so the input it found may make a callee do
					// something it never does. Running the function on it did
					// not show otherwise.
					return Report{Func: v.Func, Status: Unknown, Violates: o.Description,
						Detail: fmt.Sprintf("the solver found %s, but it relies on the contract of %s and not on what it does, so this may not be a real counterexample",
							formatModel(v.Params, model), strings.Join(reliesOn, ", "))}, nil
				}
				// What a callee promises may lead Go down another path than
				// the one the run takes: the run's is the one named.
				inGo = confirmed
			}
			args, raw, runes := modelArgs(v.Params, model)
			return Report{Func: v.Func, Status: Counterexample, Detail: formatModel(v.Params, model), Violates: o.Description, InGo: inGo,
				Args: args, Raw: raw, Runes: runes}, nil
		default:
			if rep.Status == Proved {
				rep = Report{Func: v.Func, Status: Unknown, Violates: o.Description,
					Detail: fmt.Sprintf("the solver did not answer within %s", timeout)}
				if verdict != "timeout" {
					rep.Detail = "the solver answered unknown"
				}
			}
		}
	}
	return rep, nil
}

// solve puts script to the solver and answers its verdict and the model's
// values of params. bytesArgs are the strings toBytes is taken of, as terms:
// those the script uses are asked of the same model with their bytes, and
// agree says whether each one's bytes are its own (see bytesAgree).
func solve(z3, script string, params []Param, bytesArgs []string, timeout time.Duration) (verdict string, model map[string]sexp, agree bool, err error) {
	var sb strings.Builder
	sb.WriteString(script)
	if len(params) > 0 {
		syms := make([]string, len(params))
		for i, p := range params {
			syms[i] = p.Sym
		}
		fmt.Fprintf(&sb, "(get-value (%s))\n", strings.Join(syms, " "))
	}
	asked := bytesAsked(script, bytesArgs)
	if len(asked) > 0 {
		fmt.Fprintf(&sb, "(get-value (%s))\n", strings.Join(asked, " "))
	}
	verdict, rest, err := ask(z3, sb.String(), timeout)
	if err != nil || verdict == "timeout" || verdict == "" {
		return verdict, nil, false, err
	}
	agree = true
	if len(asked) > 0 {
		tops := readSexps(rest)
		agree = len(tops) > 0 && bytesAgree(tops[len(tops)-1], len(asked))
	}
	return verdict, parseModel(rest), agree, nil
}

// ask puts a script to the solver and answers its verdict, `sat`, `unsat`,
// `unknown` or `timeout`, and what it wrote after it.
func ask(z3, script string, timeout time.Duration) (verdict, rest string, err error) {
	// z3 stops itself at -t, in milliseconds; the context is the backstop for a
	// solver that does not.
	ctx, cancel := context.WithTimeout(context.Background(), timeout+2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, z3, fmt.Sprintf("-t:%d", timeout.Milliseconds()), "-in")
	cmd.Stdin = strings.NewReader(script)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	runErr := cmd.Run()
	text := out.String()
	first, rest, _ := strings.Cut(strings.TrimSpace(text), "\n")
	first = strings.TrimSpace(first)
	switch first {
	case "sat", "unsat", "unknown", "timeout":
		return first, rest, nil
	}
	if ctx.Err() != nil {
		return "timeout", "", nil
	}
	if runErr != nil || strings.Contains(text, "error") {
		return "", "", fmt.Errorf("error: z3 could not read the script: %s", strings.TrimSpace(text))
	}
	return "unknown", "", nil
}

// finiteModel asks again for an input that breaks the obligation with every
// dict of finitely many keys, and answers its model, or nil when there is none
// or it is not read, and whether its bytes of strings agree (see bytesAgree).
func (v *Verification) finiteModel(z3 string, o Obligation, timeout time.Duration) (map[string]sexp, bool) {
	verdict, model, agree, err := solve(z3, o.head+finiteTemplate(v.Params, v.dictKeys)+finish("", o.goal), withTraces(v.Params, o.traces), v.bytesArgs, timeout)
	if err != nil || verdict != "sat" {
		return nil, false
	}
	for _, p := range v.Params {
		if _, ok := model[p.Sym]; !ok {
			return nil, false
		}
	}
	if isFinite, ok := finite(v.Params, model); !ok || !isFinite {
		return nil, false
	}
	return model, agree
}

// fixParams asserts that each parameter is the value the model gives it.
func fixParams(params []Param, model map[string]sexp) string {
	var fixed strings.Builder
	for _, p := range params {
		fmt.Fprintf(&fixed, "(assert (= %s %s))\n", p.Sym, render(valueOf(model, p)))
	}
	return fixed.String()
}

// withTraces is params and the symbol of each Go return in traces, all the
// values a counterexample is read from.
func withTraces(params []Param, traces []goTrace) []Param {
	asked := params[:len(params):len(params)]
	for _, tr := range traces {
		asked = append(asked, Param{Sym: tr.sym, Sort: "Bool"})
	}
	return asked
}

// traced lists the Go returns the model goes through.
func traced(traces []goTrace, model map[string]sexp) []string {
	var out []string
	for _, tr := range traces {
		if v, ok := model[tr.sym]; ok && v.isAtom() && v.atom == "true" && !contains(out, tr.text) {
			out = append(out, tr.text)
		}
	}
	return out
}
