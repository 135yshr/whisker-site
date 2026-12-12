package token

import "fmt"

// TokenType represents the type of a lexical token.
//
//go:generate stringer -type=TokenType
type TokenType int

const (
	// Special
	ILLEGAL TokenType = iota
	EOF
	COMMENT

	// Literals
	IDENT
	INT
	FLOAT
	UINT // 1024u: the literal keeps its u
	CHAR // 'a': the literal is the text between the quotes
	STRING

	// Operators
	PLUS       // +
	MINUS      // -
	STAR       // *
	SLASH      // /
	PERCENT    // %
	ASSIGN     // =
	EQ         // ==
	NEQ        // !=
	LT         // <
	GT         // >
	LTE        // <=
	GTE        // >=
	AND        // &&
	OR         // ||
	NOT        // !
	PIPE       // |=|
	COMPOSE_R  // >> (f >> g is g after f)
	COMPOSE_L  // << (f << g is f after g)
	TILDEARROW // ~>
	DOT        // .
	DOTDOT     // ..
	ARROW      // =>
	DEFINE     // :=
	BAR        // | (the bar of `int | error`)
	QUESTION   // ? (the postfix that passes a failure on)

	// Delimiters
	LPAREN   // (
	RPAREN   // )
	LBRACE   // {
	RBRACE   // }
	LBRACKET // [
	RBRACKET // ]
	COMMA    // ,
	COLON    // :
	NEWLINE  // \n

	// Keywords
	//
	// The names are neutral: they say what the token does, not how a dialect
	// spells it. Which word lexes to which token is each dialect's own table, in
	// pkg/dialect — Whisker spells LET `let`, which it keeps reserved though a
	// binding is `:=` (DEFINE).
	keywordsStart
	LET     // binding (let, reserved only to refuse it)
	FUNC    // function (fn)
	RETURN  // return (return)
	IF      // if (if)
	ELSE    // else (else)
	LAMBDA  // lambda
	PRINT   // print
	MAP     // map
	FILTER  // filter
	REDUCE  // reduce
	MATCH   // match (match)
	FAIL    // raise an error
	IMPORT  // import (import)
	EXPORT  // export, reserved
	TRUE    // true literal
	FALSE   // false literal
	STRUCT  // struct
	ALIAS   // type alias
	NEWTYPE // newtype
	RETIRED // a word whose construct was removed, kept reserved so the parser can say so (for, break, continue)
	TYPE    // type declaration (whisker: type)

	// Type keywords
	TYPE_INT    // int
	TYPE_FLOAT  // float
	TYPE_UINT   // uint
	TYPE_STRING // string
	TYPE_BOOL   // bool
	TYPE_ERROR  // error value type
	TYPE_LIST   // list type
	TYPE_MAP    // map type
	TYPE_UNIT   // unit: the type of what has no value

	// The built-in sum types and their constructors. Whisker reserves no word
	// for them and lexes none of these: it writes Option, Result, Some, None,
	// Ok and Err as ordinary names, and the parser reads each as the name the
	// sum has in the AST.
	TYPE_OPTION // Option[T]
	TYPE_RESULT // Result[T, E]
	SOME        // Some(x)
	NONE        // None
	OK          // Ok(v)
	ERR         // Err(e)

	// Function modifiers
	// EFFECT marks a function, method, lambda or function type as one that may
	// have side effects. Whisker reads `effect` as a contextual
	// word before `fn`, so its lexer never makes this token.
	EFFECT

	// Contract clauses, written between a signature and its body. Whisker
	// reads requires, ensures and result as contextual words, so its lexer
	// never makes these tokens.
	REQUIRES // precondition clause (requires)
	ENSURES  // postcondition clause (ensures)
	RESULT   // the returned value, inside an ensures clause (result)
	keywordsEnd
)

// IsKeyword reports whether the token type is a keyword.
func (t TokenType) IsKeyword() bool {
	return t > keywordsStart && t < keywordsEnd
}

// Position represents a source location.
type Position struct {
	// File is the source file name.
	File string
	// Line is the 1-based line number.
	Line int
	// Column is the 1-based column number.
	Column int
}

func (p Position) String() string {
	if p.File != "" {
		return fmt.Sprintf("%s:%d:%d", p.File, p.Line, p.Column)
	}
	return fmt.Sprintf("%d:%d", p.Line, p.Column)
}

// AsToken creates a zero-value Token with this position.
func (p Position) AsToken() Token {
	return Token{Pos: p}
}

// Token represents a lexical token with its position.
type Token struct {
	// Type is the token type.
	Type TokenType
	// Literal is the raw text of the token.
	Literal string
	// Pos is the source location of the token.
	Pos Position
	// BlockComment is true when Type is COMMENT and the comment uses -~ ~- delimiters.
	BlockComment bool
}
