package formatter

import (
	"slices"
	"strings"

	"github.com/135yshr/whisker/pkg/dialect"
	"github.com/135yshr/whisker/pkg/lexer"
	"github.com/135yshr/whisker/pkg/token"
)

// Config holds formatter settings.
type Config struct {
	IndentWidth   int
	MaxBlankLines int
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		IndentWidth:   2,
		MaxBlankLines: 1,
	}
}

// readsReturn is Whisker's table with the retired return statement readable.
// The formatter alone reads it, to migrate an old source; every other reader
// refuses it.
var readsReturn = dialect.Whisker.WithReturn()

// FormatSource formats Whisker source code.
func FormatSource(source, filename string) string {
	return formatSource(source, filename, true)
}

// formatSource is FormatSource; style says whether the rewrites of deprecated
// style, such as dropping a `return`, are made.
func formatSource(source, filename string, style bool) string {
	cfg := DefaultConfig()
	lex := func(src string) []token.Token {
		var toks []token.Token
		for tok := range lexer.NewWithDialect(src, filename, readsReturn).Tokens() {
			toks = append(toks, tok)
			if tok.Type == token.EOF {
				break
			}
		}
		return toks
	}
	toks := lex(source)
	// A marker that no longer means anything is a parse error, so it goes
	// before anything reads the tree.
	if dropped, ok := dropRetiredMarkers(toks); ok {
		source = Format(slices.Values(dropped), cfg)
		toks = lex(source)
	}
	formatted := Format(slices.Values(migrateNames(toks)), cfg)
	if !style {
		return formatted
	}
	// The rest reads the tree of what the first steps wrote.
	toks = lex(formatted)
	styled := migrateStyle(formatted, filename, toks)
	if same(styled, toks) {
		return formatted
	}
	out := Format(slices.Values(styled), cfg)
	if parseSource(out, filename) == nil {
		// A rewrite that the parser cannot read is a rewrite that is wrong.
		return formatted
	}
	return out
}

func same(a, b []token.Token) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Type != b[i].Type || a[i].Literal != b[i].Literal {
			return false
		}
	}
	return true
}

// Format formats a token stream into normalized source.
func Format(tokens func(func(token.Token) bool), cfg Config) string {
	if cfg.IndentWidth <= 0 {
		cfg.IndentWidth = DefaultConfig().IndentWidth
	}
	if cfg.MaxBlankLines < 0 {
		cfg.MaxBlankLines = 0
	}
	// Collect all tokens first
	var toks []token.Token
	for tok := range tokens {
		toks = append(toks, tok)
		if tok.Type == token.EOF {
			break
		}
	}

	toks = rewriteBindings(toks)

	var buf strings.Builder
	indent := 0
	blankCount := 0
	lineStart := true
	var prevMeaningful token.TokenType // prev token type ignoring NEWLINE
	afterBrace := false                // suppress newlines right after {
	afterUnaryMinus := false           // suppress space after unary minus
	firstToken := true
	// One entry per open brace, saying what that brace opened, so its closing
	// brace is treated the same way.
	var braces []braceKind
	// inside reports whether the innermost open brace is of the given kind.
	inside := func(k braceKind) bool {
		return len(braces) > 0 && braces[len(braces)-1] == k
	}

	writeIndent := func() {
		for range indent * cfg.IndentWidth {
			buf.WriteByte(' ')
		}
	}

	writeNewline := func() {
		buf.WriteByte('\n')
		lineStart = true
	}

	// Look ahead to find next non-NEWLINE, non-COMMENT token type
	nextMeaningful := func(from int) token.TokenType {
		for i := from; i < len(toks); i++ {
			if toks[i].Type != token.NEWLINE && toks[i].Type != token.COMMENT {
				return toks[i].Type
			}
		}
		return token.EOF
	}

	clauses, contractBraces := contractLayout(toks)
	tuples := tupleSpaces(toks)
	prevClause := false // the token before was a requires/ensures keyword

	for i, tok := range toks {
		if tok.Type == token.EOF {
			break
		}

		switch tok.Type {
		case token.NEWLINE:
			if firstToken || afterBrace || inside(braceInline) {
				continue
			}
			// Skip newlines between } and else
			// (but not after a branch written on one line, where the else
			// that follows on a line of its own is how a chain of them reads).
			if prevMeaningful == token.RBRACE && nextMeaningful(i+1) == token.ELSE && !closesInlineBlock(toks, i) {
				continue
			}
			if lineStart {
				blankCount++
				if blankCount > cfg.MaxBlankLines {
					continue
				}
			} else {
				blankCount = 0
			}
			writeNewline()
			continue

		case token.COMMENT:
			afterBrace = false
			if lineStart {
				writeIndent()
			} else {
				buf.WriteByte(' ')
			}
			if tok.BlockComment {
				// The lexer strips block-comment delimiters (-~ ... ~-) and stores
				// only the inner content in tok.Literal, so we re-wrap here.
				buf.WriteString(dialect.Whisker.BlockOpen)
				buf.WriteString(tok.Literal)
				buf.WriteString(dialect.Whisker.BlockClose)
			} else {
				buf.WriteString(tok.Literal)
			}
			lineStart = false
			blankCount = 0
			firstToken = false
			prevMeaningful = tok.Type
			continue
		}

		afterBrace = false

		// Handle RBRACE: decrease indent before writing
		if tok.Type == token.RBRACE {
			closing := braceBlock
			if n := len(braces); n > 0 {
				closing = braces[n-1]
				braces = braces[:n-1]
			}
			if closing == braceDict {
				// Closing a dict literal. It ends the line it sits on, or
				// takes the indent of its own line where the source spread the
				// dict out — either way it forces neither shape.
				if indent > 0 {
					indent--
				}
				if lineStart {
					writeIndent()
				}
				buf.WriteByte('}')
				lineStart = false
				firstToken = false
				prevMeaningful = tok.Type
				continue
			}
			if closing == braceInline {
				buf.WriteString(" }")
				lineStart = false
				firstToken = false
				prevMeaningful = tok.Type
				continue
			}
			if indent > 0 {
				indent--
			}
			if !lineStart {
				writeNewline()
			}
			blankCount = 0
			writeIndent()
			buf.WriteByte('}')
			lineStart = false
			firstToken = false
			prevMeaningful = tok.Type
			continue
		}

		// Handle "} else {" pattern: else after RBRACE stays on the same line
		if tok.Type == token.ELSE && prevMeaningful == token.RBRACE && !lineStart {
			buf.WriteString(" " + tok.Literal)
			lineStart = false
			blankCount = 0
			firstToken = false
			prevMeaningful = tok.Type
			continue
		}

		// A contract clause is a line of its own, one step in from the
		// signature it belongs to; the brace that opens the body of a function
		// with clauses is a line of its own too, back at the signature's level.
		if clauses[i] {
			if !lineStart {
				writeNewline()
			}
			blankCount = 0
			writeIndent()
			for range cfg.IndentWidth {
				buf.WriteByte(' ')
			}
			lineStart = false
			buf.WriteString(tok.Literal)
			afterUnaryMinus = false
			firstToken = false
			prevMeaningful = tok.Type
			prevClause = true
			continue
		}
		if contractBraces[i] && !lineStart {
			writeNewline()
		}

		// Start of a new logical line: write indent
		if lineStart {
			blankCount = 0
			writeIndent()
			if tok.Type == token.PIPE {
				// A line that opens with |=| carries on the line above it rather
				// than starting a statement of its own, and is written one step
				// in to say so. Given back at the margin, a chain read as a
				// column of separate statements.
				for range cfg.IndentWidth {
					buf.WriteByte(' ')
				}
			}
			lineStart = false
		} else {
			if afterUnaryMinus {
				// No space after unary minus
			} else if tuples[i] || needsSpaceBefore(toks, i, prevMeaningful) {
				buf.WriteByte(' ')
			}
		}

		// Write the token literal
		switch tok.Type {
		case token.STRING:
			buf.WriteByte('"')
			buf.WriteString(tok.Literal)
			buf.WriteByte('"')
		case token.CHAR:
			// A rune is spelled one way: itself if printable, else an escape.
			if r, err := token.UnquoteRune(tok.Literal); err == nil {
				buf.WriteString(token.QuoteRune(r))
			} else {
				buf.WriteString("'" + tok.Literal + "'")
			}
		default:
			buf.WriteString(tok.Literal)
		}

		// Handle LBRACE: increase indent after writing
		if tok.Type == token.LBRACE {
			switch {
			case contractBraces[i]:
				braces = append(braces, braceBlock)
				writeNewline()
				indent++
				afterBrace = true
			case opensADict(prevMeaningful):
				// A dict keeps whatever shape it was written in: no newline
				// is forced after the brace, but the indent is there for one
				// the source put in itself.
				braces = append(braces, braceDict)
				indent++
			case canInlineBlock(toks, i):
				// A body written on one line stays on one line. Only a fn was
				// allowed to, so `if n > 0 { 1 }` was opened out into
				// three lines — a house style nobody had asked for, applied to
				// something already perfectly readable.
				braces = append(braces, braceInline)
			default:
				braces = append(braces, braceBlock)
				writeNewline()
				indent++
				afterBrace = true
			}
		}

		// Track unary minus: MINUS is unary when previous non-trivia token
		// is not an expression-completing token.
		prevForUnary := prevMeaningful
		if prevForUnary == token.COMMENT {
			prevForUnary = previousNonTriviaType(toks, i-1)
		}
		if tok.Type == token.MINUS && (prevClause || !isExpressionEnd(prevForUnary)) {
			afterUnaryMinus = true
		} else {
			afterUnaryMinus = false
		}

		firstToken = false
		prevMeaningful = tok.Type
		prevClause = false
	}

	result := buf.String()
	result = strings.TrimRight(result, "\n")
	if result != "" {
		result += "\n"
	}
	return result
}

// braceKind says what an open brace opened, so that its closing brace can be
// given back the same way.
type braceKind int

const (
	braceBlock  braceKind = iota // a body, opened out over lines
	braceInline                  // a body the source kept on one line
	braceDict                    // a Dict literal
)

// canInlineBlock reports whether the brace block at toks[idx] (LBRACE) was
// written on one line, and so can be given back on one.
//
// What decides it is a newline or a comment before the matching brace — those
// are the things a single line cannot hold. A block inside it is no obstacle:
// `fn(n) { if c { 1 } else { 2 } }` is one line, and
// counting braces rather than newlines opened it out into five.
func canInlineBlock(toks []token.Token, idx int) bool {
	depth := 0
	for i := idx; i < len(toks); i++ {
		switch toks[i].Type {
		case token.LBRACE:
			depth++
		case token.RBRACE:
			depth--
			if depth == 0 {
				return true
			}
		case token.NEWLINE, token.COMMENT:
			return false
		}
	}
	return false
}

// closesInlineBlock reports whether the brace before toks[idx] closed a block
// that was written on one line, and the source went to a new line after it. An
// else then stays on its own line, so a chain of one-line branches keeps its
// shape instead of running together.
func closesInlineBlock(toks []token.Token, idx int) bool {
	j := idx - 1
	for j >= 0 && (toks[j].Type == token.NEWLINE || toks[j].Type == token.COMMENT) {
		j--
	}
	if j < 0 || toks[j].Type != token.RBRACE {
		return false
	}
	depth := 0
	for k := j; k >= 0; k-- {
		switch toks[k].Type {
		case token.RBRACE:
			depth++
		case token.LBRACE:
			depth--
			if depth == 0 {
				return canInlineBlock(toks, k)
			}
		}
	}
	return false
}

func previousNonTriviaType(toks []token.Token, idx int) token.TokenType {
	for i := idx; i >= 0; i-- {
		if toks[i].Type != token.NEWLINE && toks[i].Type != token.COMMENT {
			return toks[i].Type
		}
	}
	return token.EOF
}

func isExpressionEnd(t token.TokenType) bool {
	switch t {
	case token.IDENT, token.INT, token.UINT, token.FLOAT, token.STRING, token.CHAR,
		token.RPAREN, token.RBRACKET, token.RBRACE, token.QUESTION,
		token.TRUE, token.FALSE, token.NONE:
		return true
	}
	return false
}

func isBinaryOp(t token.TokenType) bool {
	switch t {
	case token.PLUS, token.MINUS, token.STAR, token.SLASH, token.PERCENT,
		token.ASSIGN, token.DEFINE, token.EQ, token.NEQ,
		token.LT, token.GT, token.LTE, token.GTE,
		token.AND, token.OR,
		token.PIPE, token.COMPOSE_R, token.COMPOSE_L, token.TILDEARROW,
		token.ARROW:
		return true
	}
	return false
}

// opensADict reports whether a brace following prev opens a dict literal
// rather than a block.
//
// A block's brace closes a header — `fn f() {`, `if c {`, `type Cat struct {`
// — so it follows a `)`, a name or a type. A dict's brace stands where a
// value does: after `=`, an open bracket, a comma, a colon, a `return`, an
// operator. Treated alike, `{"body": "hi"}` was broken open across three lines
// as though it were a body, and `{}` across two.
func opensADict(prev token.TokenType) bool {
	switch prev {
	case token.LPAREN, token.LBRACKET, token.LBRACE,
		token.COMMA, token.COLON, token.RETURN, token.NOT:
		return true
	}
	return isBinaryOp(prev)
}

// isBlockKeyword returns true for keywords that take a paren-delimited condition/params
// and where a space before ( is desired.
func isBlockKeyword(t token.TokenType) bool {
	return t == token.IF
}

// opensTryMap reports whether a token that follows a ? starts the f of the
// infix `x ? f`: a name or a lambda.
func opensTryMap(t token.TokenType) bool {
	switch t {
	case token.IDENT, token.LAMBDA, token.FUNC, token.EFFECT:
		return true
	}
	return false
}

// needsSpaceBefore reports whether toks[idx] wants a space in front of it,
// given the meaningful token before it.
//
// A few rules need to see further back than one token, so the whole stream is
// passed rather than the two types alone.
func needsSpaceBefore(toks []token.Token, idx int, prev token.TokenType) bool {
	cur := toks[idx].Type
	// Never space after open delimiters
	if prev == token.LPAREN || prev == token.LBRACKET {
		return false
	}
	// Never space before close delimiters
	if cur == token.RPAREN || cur == token.RBRACKET {
		return false
	}
	// Never space before comma
	if cur == token.COMMA {
		return false
	}
	// A ? sits against what it follows: `parse(s)?`. The infix one, which a
	// name or a lambda follows on the same line, is spaced: `parse(s) ? Wrap`.
	if cur == token.QUESTION {
		return idx+1 < len(toks) && opensTryMap(toks[idx+1].Type)
	}
	// Space after comma
	if prev == token.COMMA {
		return true
	}
	// Space after colon
	if prev == token.COLON {
		return true
	}
	// Never space before colon
	if cur == token.COLON {
		return false
	}
	// DOT: no space before or after
	if cur == token.DOT || prev == token.DOT {
		return false
	}
	// DOTDOT: a range is one thing, written `1..5`. Spaced out as an operator it
	// came back as `1 .. 5`, which is in no document and in no source file here.
	if cur == token.DOTDOT || prev == token.DOTDOT {
		return false
	}
	// Space around binary operators
	if isBinaryOp(cur) || isBinaryOp(prev) {
		return true
	}
	// Space before LBRACE
	if cur == token.LBRACE {
		return true
	}
	// A Dict literal packs its contents against its braces — `{"a": 1}`, the
	// way every source file here writes one. A block's brace is followed by a
	// newline, so this only ever decides the literal case.
	if prev == token.LBRACE {
		brace := idx - 1
		for brace >= 0 && (toks[brace].Type == token.NEWLINE || toks[brace].Type == token.COMMENT) {
			brace--
		}
		return !opensADict(previousNonTriviaType(toks, brace-1))
	}
	// LPAREN: part of an opening rather than a call — `if (c)` — or the
	// start of an expression after `return`, which is never called. Pulled tight
	// against return, `return (make()).name` read as a call of return whose
	// result had a member taken.
	if cur == token.LPAREN {
		// A tuple opens where an expression does, after `let` or `match`; a
		// call's ( is written tight.
		return isBlockKeyword(prev) || prev == token.RETURN || prev == token.LET ||
			(prev == token.MATCH && precededBy(toks, idx, "match"))
	}
	// LBRACKET: an index reaches back into whatever it follows, so it sits
	// tight against it — `resp["body"]`, not `resp ["body"]`. A bracket that
	// opens a List is a value like any other and takes the spacing of what came before.
	// After List or Dict it opens the type argument, `List[Int]`, which
	// is as tight as the one after a name.
	if cur == token.LBRACKET {
		return !isExpressionEnd(prev)
	}
	// NOT operator: no space after
	if prev == token.NOT {
		return false
	}
	// Space after keywords (before identifiers, literals, etc.)
	if prev.IsKeyword() {
		return true
	}
	// Default: space between tokens
	return true
}

// precededBy reports whether the token before toks[idx], past line breaks and
// comments, is the word.
func precededBy(toks []token.Token, idx int, word string) bool {
	for i := idx - 1; i >= 0; i-- {
		if toks[i].Type != token.NEWLINE && toks[i].Type != token.COMMENT {
			return toks[i].Literal == word
		}
	}
	return false
}

// isClauseWord reports whether a token is the word that opens a contract
// clause: requires and ensures are ordinary names that mean this only in a
// signature.
func isClauseWord(t token.Token) bool {
	switch t.Type {
	case token.REQUIRES, token.ENSURES:
		return true
	case token.IDENT:
		return t.Literal == "requires" || t.Literal == "ensures"
	}
	return false
}

// startsAClause reports whether the clause word at toks[k] opens a clause, and
// is not a name inside the expression of the one before it. What comes before a
// clause is the end of a type or of an expression; before a name in an
// expression it is an operator, a comma, an opening bracket, or another clause
// word that is still waiting for its expression.
func startsAClause(toks []token.Token, k int) bool {
	for i := k - 1; i >= 0; i-- {
		switch toks[i].Type {
		case token.NEWLINE, token.COMMENT:
			continue
		case token.COMMA, token.LPAREN, token.LBRACKET, token.NOT, token.DOT, token.COLON:
			return false
		}
		if isBinaryOp(toks[i].Type) || isClauseWord(toks[i]) {
			return false
		}
		return true
	}
	return true
}

// contractLayout finds, in each function signature that has contract
// clauses, the clause keywords and the brace that opens the body. The header
// runs from `fn`/`fn` and the name to the first brace outside parentheses.
// A function with no clause is not touched, so a name that happens to be
// requires or ensures elsewhere is not mistaken for one.
func contractLayout(toks []token.Token) (clauses, braces map[int]bool) {
	clauses, braces = map[int]bool{}, map[int]bool{}
	for i, tok := range toks {
		if tok.Type != token.FUNC {
			continue
		}
		// A lambda's `fn(` has no name; a function's `fn name(` does.
		j := i + 1
		for j < len(toks) && (toks[j].Type == token.NEWLINE || toks[j].Type == token.COMMENT) {
			j++
		}
		if j >= len(toks) {
			continue
		}
		if toks[j].Type == token.LPAREN {
			continue
		}
		// Clauses can start only once the parameters are closed: before that a
		// word like requires is the function's name or a parameter's.
		depth, closed := 0, 0
		var found []int
		brace := -1
		for k := j; k < len(toks) && brace < 0; k++ {
			switch toks[k].Type {
			case token.LPAREN, token.LBRACKET:
				depth++
			case token.RPAREN, token.RBRACKET:
				depth--
				if depth == 0 && toks[k].Type == token.RPAREN {
					closed++
				}
			case token.LBRACE:
				if depth == 0 {
					brace = k
				}
			case token.RBRACE, token.EOF:
				k = len(toks) // no body: not a header after all
			default:
				if depth == 0 && closed >= 1 && isClauseWord(toks[k]) && startsAClause(toks, k) {
					found = append(found, k)
				}
			}
		}
		if brace < 0 || len(found) == 0 {
			continue
		}
		for _, k := range found {
			clauses[k] = true
		}
		braces[brace] = true
	}
	return clauses, braces
}
