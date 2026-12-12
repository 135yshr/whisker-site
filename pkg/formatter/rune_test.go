package formatter

import "testing"

func TestFormatWritesARunePrintableAsItself(t *testing.T) {
	const wsk = "fn f(c Rune) Rune {\n  c\n}\nx := 'a'\ny := 'あ'\nz := [' ', '😀']\n"
	if got := FormatSource(wsk, "t.wsk"); got != wsk {
		t.Errorf("got:\n%s\nwant:\n%s", got, wsk)
	}
}

func TestFormatSpellsARuneItsOneWay(t *testing.T) {
	for src, want := range map[string]string{
		`x := '\u{61}'`:     `x := 'a'`,
		`x := '\u{3042}'`:   `x := 'あ'`,
		`x := '\u{0A}'`:     `x := '\n'`,
		`x := '\u{9}'`:      `x := '\t'`,
		`x := '\u{D}'`:      `x := '\r'`,
		`x := '\u{5C}'`:     `x := '\\'`,
		`x := '\u{27}'`:     `x := '\''`,
		`x := '\u{0}'`:      `x := '\u{0}'`,
		`x := '\u{7F}'`:     `x := '\u{7f}'`,
		`x := '\u{200B}'`:   `x := '\u{200b}'`,
		`x := '\u{10FFFF}'`: `x := '\u{10ffff}'`,
		`x:='a'+'b'`:        `x := 'a' + 'b'`,
	} {
		if got := format(t, src+"\n"); got != want+"\n" {
			t.Errorf("%s: got %q, want %q", src, got, want+"\n")
		}
	}
}

// A literal the parser refuses is left as it was written.
func TestFormatLeavesABadRuneAlone(t *testing.T) {
	if got := format(t, "x := 'ab'\n"); got != "x := 'ab'\n" {
		t.Errorf("got %q", got)
	}
}

func TestFormatRuneAfterMinusIsNotUnary(t *testing.T) {
	if got := format(t, "x := 'b'-'a'\n"); got != "x := 'b' - 'a'\n" {
		t.Errorf("got %q", got)
	}
}
