package interpreter_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/135yshr/whisker/pkg/checker"
	"github.com/135yshr/whisker/pkg/interpreter"
	"github.com/135yshr/whisker/pkg/whisker"
)

// TestWhiskerGoldensPrintTheSameUnderTheInterpreter holds the interpreter to
// what the compiled program prints, for the programs in testdata/whisker that
// the playground can run. These are the programs written to pin a rule for the
// compiled path: each rule was a place where the two backends disagreed, and
// the fixes are worth nothing if they drift again. Only the goldens whose
// programs the interpreter can run belong here: most of the corpus reaches for
// `import`, a file or a clock, and the playground has none of those.
func TestWhiskerGoldensPrintTheSameUnderTheInterpreter(t *testing.T) {
	for _, name := range []string{
		// toBytes gives the bytes of a String.
		"to_bytes",
		// A Rune is a code point of a type of its own.
		"rune",
		// A failure is a value of a type the program names, and ? takes the
		// forms the function around it allows.
		"error_types",
		"question",
		// An if is an expression, and a block is worth its last expression.
		"if_expr",
		// A self tail call in the arm of a match that ends a function is a loop.
		"tail_match",
		// Result is an ordinary sum, ? binds over the rest of the block.
		"result", "try_question", "unwrap_or_forms",
		// A ? in a branch of an if or an arm of a match binds over the rest of
		// the branch.
		"try_in_branch",
		// Type parameters are checked and erased: nothing generic at run time.
		"generics",
		// Option and Result are predeclared.
		"prelude",
		// A binding takes a builtin's or a constructor's name wherever it is
		// written (#154).
		"binding_shadows_builtin",
		// assert, assertEq and assertNot work outside `whisker test`, and seed's
		// arguments are evaluated (#151).
		"assertions_anywhere",
		// A member read, a call and a subscript follow any operand, and a
		// native-typed one is unboxed inside a typed function (#153).
		"postfix_chains",
		// && and || answer the left operand without evaluating the right one;
		// a Go keyword is a fine name; a match range takes any bounds.
		"short_circuit",
		"go_keyword_idents",
		"match_patterns",
		"alias_signatures",
		"typed_div_zero",
		"ident_collisions",
		// Function types: fn(Int) Int on parameters, returns and fields.
		"func_types",
		// A self tail call runs past the depth limit without growing it.
		"tail_calls",
		// Sum types taken apart by match, with guards and nested patterns.
		"sum_variants",
	} {
		t.Run(name, func(t *testing.T) {
			src, err := os.ReadFile(filepath.Join("..", "..", "testdata", "whisker", name+".wsk"))
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(filepath.Join("..", "..", "testdata", "whisker", name+".golden"))
			if err != nil {
				t.Fatal(err)
			}
			prog, perrs := whisker.Parse(string(src), name+".wsk")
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
			if err := in.RunSafe(prog); err != nil {
				t.Fatalf("runtime error: %v", err)
			}
			if buf.String() != string(want) {
				t.Errorf("the interpreter prints\n%s\nthe compiled program prints\n%s", buf.String(), want)
			}
		})
	}
}
