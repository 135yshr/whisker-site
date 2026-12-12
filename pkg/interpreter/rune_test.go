package interpreter

import "testing"

func TestRuneInTheInterpreter(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"print", "print('a', 'あ')\n", "a あ\n"},
		{"list", "print(['a', 'b'])\n", "[a, b]\n"},
		{"toString", "print(toString('a') + \"!\")\n", "a!\n"},
		{"compare", "print('a' < 'b', 'a' == 'a', 'b' <= 'a')\n", "true true false\n"},
		{"match", "print(match 'c' { 'a' => 1\n 'b'..'z' => 2\n _ => 3 })\n", "2\n"},
		{"toRunes", `print(toRunes("aあ"))`, "[a, あ]\n"},
		{"runeToInt", "print(runeToInt('\\u{3042}'))\n", "12354\n"},
		{"intToRune", "print(intToRune(97), intToRune(55296))\n", "Some(a) None\n"},
		{"runesToString", `print(runesToString(toRunes("héllo")))`, "héllo\n"},
	} {
		if got := run(t, tc.src); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
