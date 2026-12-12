//go:build js && wasm

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"syscall/js"

	"github.com/135yshr/whisker/internal/gotable"
	"github.com/135yshr/whisker/pkg/checker"
	"github.com/135yshr/whisker/pkg/interpreter"
	"github.com/135yshr/whisker/pkg/whisker"
)

type result struct {
	Output string `json:"output"`
	Error  string `json:"error,omitempty"`
	// Defect is set when the run stopped at a broken contract, which is not an
	// error: the report is the same text a compiled program prints before it
	// ends with status 3.
	Defect bool `json:"defect,omitempty"`
	// Heading names a defect in Whisker's voice, to stand above its report.
	Heading string `json:"heading,omitempty"`
}

// runWhisker runs a Whisker program; the playground page calls it.
func runWhisker(_ js.Value, args []js.Value) any {
	return run(args)
}

func run(args []js.Value) any {
	if len(args) < 1 {
		b, _ := json.Marshal(result{Error: "no source provided"})
		return string(b)
	}
	source := args[0].String()

	prog, parseErrs := whisker.Parse(source, "playground.wsk")
	if len(parseErrs) > 0 {
		msgs := make([]string, len(parseErrs))
		for i, e := range parseErrs {
			msgs[i] = e.Error()
		}
		b, _ := json.Marshal(result{Error: fmt.Sprintf("Parse error:\n%s", strings.Join(msgs, "\n"))})
		return string(b)
	}

	c := checker.New()
	ti, checkErrs := c.Check(prog)
	if len(checkErrs) > 0 {
		msgs := make([]string, len(checkErrs))
		for i, e := range checkErrs {
			msgs[i] = e.Error()
		}
		b, _ := json.Marshal(result{Error: fmt.Sprintf("Type error:\n%s", strings.Join(msgs, "\n"))})
		return string(b)
	}

	var buf bytes.Buffer
	interp := interpreter.New(&buf)
	interp.SetTypeInfo(ti)
	// The Go packages compiled into this build are the ones a program can call.
	interp.SetGoPackages(gotable.Packages)
	interp.SetGoRuneShapes(gotable.RuneShapes)
	interp.SetGoRuneMethods(gotable.RuneMethods)
	interp.SetGoRuneParams(gotable.RuneParams)
	// Explicit playground step limit — adjust here if playground limit should differ from default
	interp.SetStepLimit(10_000_000)
	// WASM goroutine stacks are small, so cap recursion to get a catchable
	// "recursion depth exceeded" rather than a crash. This is the interpreter's
	// default too; it is set here so the playground's limit is written down.
	// The interpreter counts nested expressions against this too (a call is worth
	// 32 of them; see depthCallWeight), so the real budget is 320000 units.
	interp.SetDepthLimit(10_000)
	if err := interp.RunSafe(prog); err != nil {
		f := interpreter.Describe(err)
		b, _ := json.Marshal(result{Output: buf.String(), Error: f.Message, Defect: f.Defect, Heading: f.Heading})
		return string(b)
	}

	b, _ := json.Marshal(result{Output: buf.String()})
	return string(b)
}

func main() {
	js.Global().Set("runWhisker", js.FuncOf(runWhisker))
	select {}
}
