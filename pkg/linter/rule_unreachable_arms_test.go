package linter

import "testing"

const armDecl = "type Option struct { Some(value), None }\n"

func TestUnreachableArm(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want int
	}{
		{"an arm after _", "print(match 3 { _ => 1, 3 => 2 })", 1},
		{"_ after every variant", armDecl + "print(match Some(1) { Some(x) => x, None => 0, _ => 5 })", 1},
		{"_ after both bools", "print(match true { true => 1, false => 0, _ => 2 })", 1},
		{"an arm after _ with a guard on it", "print(match 3 { _ => 1, _ if true => 2 })", 1},
		{"the same variant twice", armDecl + "print(match Some(1) { Some(x) => x, Some(y) => y, None => 0 })", 1},
		{"only the first dead arm is said", "print(match 3 { _ => 1, 3 => 2, 4 => 5 })", 1},
		{"a _ that is needed", armDecl + "print(match Some(1) { Some(x) => x, _ => 0 })", 0},
		{"a guard covers nothing", armDecl + "print(match Some(1) { Some(x) if x > 0 => x, Some(y) => y, None => 0 })", 0},
		{"a narrower arm does not cover its variant", armDecl + "print(match Some(1) { Some(0) => 0, Some(x) => x, None => 1 })", 0},
		{"an int literal inside a tuple is covered", "print(match (1, 2) { (1, _) => 1, (1, 3) => 2, _ => 3 })", 1},
		{"an unsigned literal inside a tuple is covered", "print(match (1u, 2u) { (1u, _) => 1, (1u, 3u) => 2, _ => 3 })", 1},
		{"a rune literal inside a tuple is covered", "print(match ('a', 2) { ('a', _) => 1, ('a', 3) => 2, _ => 3 })", 1},
		{"different runes then _", "print(match 'a' { 'a' => 1, 'b' => 2, _ => 3 })", 0},
		{"unsigned literals then _", "print(match 3u { 1u => 1, 2u => 2, _ => 3 })", 0},
		{"literals then _", "print(match 3 { 1 => 1, 2 => 2, _ => 3 })", 0},
		{"a list arm after [] and [_, .._]", "print(match [1] { [] => 0, [_, .._] => 1, [x] => 2 })", 1},
		{"the same list length twice", "print(match [1] { [] => 0, [x] => 1, [y] => 2, _ => 3 })", 1},
		{"_ after every list length", "print(match [1] { [] => 0, [x, ..r] => 1, _ => 3 })", 1},
		{"a longer list after a shorter rest", "print(match [1] { [a, ..r] => 1, [a, b, ..s] => 2, _ => 3 })", 1},
		{"list lengths that leave a gap", "print(match [1] { [] => 0, [a, b, ..r] => 1, [x] => 2 })", 0},
		{"a narrower list element covers nothing whole", "print(match [1] { [0] => 0, [x] => 1, [] => 2, [_, _, .._] => 3 })", 0},
		{"a name that is not a variant is a value", "a := 1\nprint(match 3 { a => 1, a => 2, _ => 3 })", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := findByRule(lint(t, tt.src), "unreachable-arm")
			if len(got) != tt.want {
				t.Fatalf("got %d diagnostics %v, want %d", len(got), got, tt.want)
			}
			for _, d := range got {
				if d.Severity != Warning {
					t.Errorf("%v is not a warning", d)
				}
			}
		})
	}
}

func TestUnreachableArmInWhisker(t *testing.T) {
	src := "type Option struct {\n  Some(value)\n  None\n}\nx := match Some(1) {\n  Some(v) => v,\n  None => 0,\n  _ => 9\n}\nprint(x)\n"
	got := findByRule(lint(t, src), "unreachable-arm")
	if len(got) != 1 || got[0].Pos.Line != 8 {
		t.Fatalf("got %v, want one on line 8", got)
	}
}

// A name bound in an arm that is a block is the block's own: it is used there
// or reported there.
func TestVariablesInAnArmBlockAreChecked(t *testing.T) {
	src := "fn f(n Int) Int {\n  match n {\n    0 => 1,\n    _ => {\n      y := n + 1\n      spare := 2\n      y * 2\n    }\n  }\n}\nprint(f(3))\n"
	got := findByRule(lint(t, src), "unused-var")
	if len(got) != 1 || got[0].Pos.Line != 6 {
		t.Fatalf("got %v, want spare reported on line 6", got)
	}
}

func TestUnreachableTupleArm(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want int
	}{
		{"a narrower tuple after a wider one", "print(match (1, 2) { (a, 0) => a, (1, 0) => 1, (_, _) => 2 })", 1},
		{"the same tuple twice", "print(match (1, 2) { (0, a) => a, (0, b) => b, (_, _) => 2 })", 1},
		{"a tuple after _", "print(match (1, 2) { _ => 1, (a, b) => 2 })", 1},
		{"a nested constructor after its whole variant", armDecl + "print(match (Some(1), 2) { (Some(a), _) => a, (Some(0), 1) => 1, (None, _) => 0 })", 1},
		{"a wider tuple after a narrower one", "print(match (1, 2) { (1, 0) => 1, (a, 0) => a, (_, _) => 2 })", 0},
		{"different literals", "print(match (1, 2) { (0, _) => 0, (1, _) => 1, (_, _) => 2 })", 0},
		{"a guard covers nothing", "print(match (1, 2) { (a, b) if a > b => 1, (a, b) => 2 })", 0},
		{"each variant on its own", armDecl + "print(match (Some(1), None) { (Some(a), _) => a, (None, _) => 0 })", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := findByRule(lint(t, tt.src), "unreachable-arm")
			if len(got) != tt.want {
				t.Fatalf("got %d diagnostics %v, want %d", len(got), got, tt.want)
			}
		})
	}
}
