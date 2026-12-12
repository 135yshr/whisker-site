package lexer_test

import (
	"testing"

	"github.com/135yshr/whisker/pkg/lexer"
	"github.com/135yshr/whisker/pkg/token"
)

func TestRuneLiteral(t *testing.T) {
	tokens := collect(lexer.New(`'a' '\n' '\'' '\\' '\u{3042}' 'あ' "it's"`, "test.wsk"))
	want := []struct {
		typ token.TokenType
		lit string
	}{
		{token.CHAR, "a"}, {token.CHAR, `\n`}, {token.CHAR, `\'`}, {token.CHAR, `\\`},
		{token.CHAR, `\u{3042}`}, {token.CHAR, "あ"}, {token.STRING, "it's"}, {token.EOF, ""},
	}
	if len(tokens) != len(want) {
		t.Fatalf("got %d tokens, want %d: %v", len(tokens), len(want), tokens)
	}
	for i, w := range want {
		if tokens[i].Type != w.typ || tokens[i].Literal != w.lit {
			t.Errorf("token[%d] = %v %q, want %v %q", i, tokens[i].Type, tokens[i].Literal, w.typ, w.lit)
		}
	}
}

// A rune literal that is not closed on its line is ILLEGAL.
func TestRuneLiteralUnterminated(t *testing.T) {
	for _, src := range []string{"'a", "'a\nx", "'", `'\'`} {
		tokens := collect(lexer.New(src, "test.wsk"))
		if tokens[0].Type != token.ILLEGAL {
			t.Errorf("%q: first token = %v, want ILLEGAL", src, tokens[0])
		}
	}
}

// The empty literal and one of many characters are read as one token; the
// parser refuses them with the reason.
func TestRuneLiteralShape(t *testing.T) {
	tokens := collect(lexer.New("'' 'ab'", "test.wsk"))
	if tokens[0].Type != token.CHAR || tokens[0].Literal != "" || tokens[1].Type != token.CHAR || tokens[1].Literal != "ab" {
		t.Fatalf("got %v", tokens)
	}
}
