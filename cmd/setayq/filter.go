package main

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// ---- Evaluation context ----

// evalContext holds per-invocation state for filter evaluation,
// including variables bound via --arg / --argjson.
type evalContext struct {
	args map[string]*Value // $name -> bound value
}

// ---- Filter AST ----

type filterKind int

const (
	fIdentity filterKind = iota
	fField                // .foo
	fIndex                // .[n]
	fIter                 // .[]
	fPipe                 // a | b
	fComma                // a , b
	fOptional             // f?
	fBuiltin              // keys, length, type, select, map, not, tostring, tonumber, ascii_downcase, ascii_upcase, ltrimstr, rtrimstr, startswith, endswith, split, join, first, last, values, has, in, contains, recurse, env, path, leaf_paths, add, any, all, flatten, reverse, unique, group_by, min_by, max_by, sort_by
	fLiteral              // literal value (null, true, false, string, number)
	fArray                // [filter]
	fObject               // {key: filter, ...}
	fTry                  // try-catch
	fIf                   // if-then-else
	fBinOp                // a == b, a + b, etc.
	fVar                  // $name (bound via --arg/--argjson)
)

type filter struct {
	kind filterKind

	// fField
	fieldName string
	optional  bool

	// fIndex
	indexVal int

	// fPipe, fComma, fBinOp
	left  *filter
	right *filter

	// fBuiltin
	builtinName string
	builtinArgs []*filter

	// fLiteral
	literal *Value

	// fIf
	cond    *filter
	thenF   *filter
	elseF   *filter

	// fArray
	inner *filter

	// fObject
	objFields []objField

	// fBinOp
	op string
}

type objField struct {
	key      string      // static key
	keyExpr  *filter     // dynamic key (.foo)
	valueExp *filter
}

// ---- Parser ----

type tokenKind int

const (
	tokDot tokenKind = iota
	tokDotDot      // ..
	tokIdent       // foo
	tokDollarIdent // $foo (bound variable)
	tokString      // "..." or 'foo-bar'
	tokNumber      // 123
	tokPipe        // |
	tokComma    // ,
	tokLBracket // [
	tokRBracket // ]
	tokLBrace   // {
	tokRBrace   // }
	tokLParen   // (
	tokRParen   // )
	tokQuestion // ?
	tokColon    // :
	tokSemicolon // ;
	tokEq       // ==
	tokNeq      // !=
	tokLt       // <
	tokGt       // >
	tokLte      // <=
	tokGte      // >=
	tokPlus     // +
	tokMinus    // -
	tokStar     // *
	tokSlash    // /
	tokPercent  // %
	tokAnd      // and
	tokOr       // or
	tokNot      // not (as keyword)
	tokNull     // null
	tokTrue     // true
	tokFalse    // false
	tokEOF
)

type token struct {
	kind tokenKind
	text string
	pos  int
}

type lexer struct {
	input []rune
	pos   int
	err   error // the first text that is no token
}

func (l *lexer) fail(pos int, format string, args ...interface{}) {
	if l.err == nil {
		l.err = fmt.Errorf("%s at position %d", fmt.Sprintf(format, args...), pos)
	}
}

func lex(input string) ([]token, error) {
	l := &lexer{input: []rune(input)}
	var tokens []token
	for {
		l.skipWS()
		if l.pos >= len(l.input) {
			tokens = append(tokens, token{kind: tokEOF, pos: l.pos})
			break
		}
		tok := l.next()
		tokens = append(tokens, tok)
	}
	return tokens, l.err
}

func (l *lexer) skipWS() {
	for l.pos < len(l.input) && unicode.IsSpace(l.input[l.pos]) {
		l.pos++
	}
}

func (l *lexer) next() token {
	start := l.pos
	r := l.input[l.pos]

	switch {
	case r == '.':
		l.pos++
		if l.pos < len(l.input) && l.input[l.pos] == '.' {
			l.pos++
			return token{kind: tokDotDot, text: "..", pos: start}
		}
		return token{kind: tokDot, text: ".", pos: start}
	case r == '|':
		l.pos++
		return token{kind: tokPipe, text: "|", pos: start}
	case r == ',':
		l.pos++
		return token{kind: tokComma, text: ",", pos: start}
	case r == '[':
		l.pos++
		return token{kind: tokLBracket, text: "[", pos: start}
	case r == ']':
		l.pos++
		return token{kind: tokRBracket, text: "]", pos: start}
	case r == '{':
		l.pos++
		return token{kind: tokLBrace, text: "{", pos: start}
	case r == '}':
		l.pos++
		return token{kind: tokRBrace, text: "}", pos: start}
	case r == '(':
		l.pos++
		return token{kind: tokLParen, text: "(", pos: start}
	case r == ')':
		l.pos++
		return token{kind: tokRParen, text: ")", pos: start}
	case r == '?':
		l.pos++
		return token{kind: tokQuestion, text: "?", pos: start}
	case r == ':':
		l.pos++
		return token{kind: tokColon, text: ":", pos: start}
	case r == ';':
		l.pos++
		return token{kind: tokSemicolon, text: ";", pos: start}
	case r == '+':
		l.pos++
		return token{kind: tokPlus, text: "+", pos: start}
	case r == '-':
		l.pos++
		return token{kind: tokMinus, text: "-", pos: start}
	case r == '*':
		l.pos++
		return token{kind: tokStar, text: "*", pos: start}
	case r == '/':
		l.pos++
		return token{kind: tokSlash, text: "/", pos: start}
	case r == '%':
		l.pos++
		return token{kind: tokPercent, text: "%", pos: start}
	case r == '<':
		l.pos++
		if l.pos < len(l.input) && l.input[l.pos] == '=' {
			l.pos++
			return token{kind: tokLte, text: "<=", pos: start}
		}
		return token{kind: tokLt, text: "<", pos: start}
	case r == '>':
		l.pos++
		if l.pos < len(l.input) && l.input[l.pos] == '=' {
			l.pos++
			return token{kind: tokGte, text: ">=", pos: start}
		}
		return token{kind: tokGt, text: ">", pos: start}
	case r == '!':
		l.pos++
		if l.pos < len(l.input) && l.input[l.pos] == '=' {
			l.pos++
			return token{kind: tokNeq, text: "!=", pos: start}
		}
		l.fail(start, "unexpected %q", "!")
		return token{kind: tokIdent, text: "!", pos: start}
	case r == '=':
		l.pos++
		if l.pos < len(l.input) && l.input[l.pos] == '=' {
			l.pos++
			return token{kind: tokEq, text: "==", pos: start}
		}
		l.fail(start, "unexpected %q (assignment is not supported; equality is ==)", "=")
		return token{kind: tokIdent, text: "=", pos: start}
	case r == '$':
		l.pos++
		return l.lexDollarIdent(start)
	case r == '"':
		return l.lexDqString(start)
	case r == '\'':
		return l.lexSqString(start)
	case unicode.IsDigit(r):
		return l.lexNumber(start)
	case r == '_' || unicode.IsLetter(r):
		return l.lexIdent(start)
	default:
		l.pos++
		l.fail(start, "unexpected %q", string(r))
		return token{kind: tokIdent, text: string(r), pos: start}
	}
}

func (l *lexer) lexDqString(start int) token {
	l.pos++ // skip opening "
	var sb strings.Builder
	for {
		if l.pos >= len(l.input) {
			l.fail(start, "unterminated string")
			break
		}
		r := l.input[l.pos]
		if r == '"' {
			l.pos++
			break
		}
		if r != '\\' {
			sb.WriteRune(r)
			l.pos++
			continue
		}
		at := l.pos
		esc := l.escape()
		if r, ok := surrogatePair(esc, l.peekEscape()); ok {
			l.escape()
			sb.WriteRune(r)
			continue
		}
		switch esc {
		case `\b`:
			sb.WriteByte('\b')
		case `\f`:
			sb.WriteByte('\f')
		case `\(`:
			l.fail(at, "string interpolation is not supported")
		default:
			s, ok := decodeFilterEscape(esc)
			if !ok {
				l.fail(at, "invalid escape %s", esc)
			}
			sb.WriteString(s)
		}
	}
	return token{kind: tokString, text: sb.String(), pos: start}
}

// escape reads one escape sequence, which starts at the current position.
func (l *lexer) escape() string {
	start := l.pos
	l.pos += 2
	if start+1 < len(l.input) {
		l.pos += map[rune]int{'x': 2, 'u': 4, 'U': 8}[l.input[start+1]]
	}
	if l.pos > len(l.input) {
		l.pos = len(l.input)
	}
	return string(l.input[start:l.pos])
}

func (l *lexer) peekEscape() string {
	if l.pos >= len(l.input) || l.input[l.pos] != '\\' {
		return ""
	}
	start := l.pos
	esc := l.escape()
	l.pos = start
	return esc
}

// decodeFilterEscape decodes an escape as setay does. The grammar has not looked
// at this one, so it may also be none at all.
func decodeFilterEscape(esc string) (string, bool) {
	if len(esc) < 2 {
		return "", false
	}
	c := esc[1]
	letter := c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
	if c <= ' ' || c >= 0x7F || letter && !strings.ContainsRune("0nrtxuU", rune(c)) {
		return "", false
	}
	if n, isHex := map[byte]int{'x': 4, 'u': 6, 'U': 10}[c]; isHex && len(esc) != n {
		return "", false
	}
	return decodeEscape(esc)
}

func (l *lexer) lexSqString(start int) token {
	l.pos++ // skip opening '
	var sb strings.Builder
	for l.pos < len(l.input) {
		r := l.input[l.pos]
		if r == '\'' {
			l.pos++
			break
		}
		sb.WriteRune(r)
		l.pos++
	}
	if l.pos == start+1 || l.input[l.pos-1] != '\'' {
		l.fail(start, "unterminated string")
	}
	return token{kind: tokString, text: sb.String(), pos: start}
}

func (l *lexer) lexNumber(start int) token {
	for l.pos < len(l.input) && unicode.IsDigit(l.input[l.pos]) {
		l.pos++
	}
	if l.pos < len(l.input) && l.input[l.pos] == '.' {
		l.pos++
		for l.pos < len(l.input) && unicode.IsDigit(l.input[l.pos]) {
			l.pos++
		}
	}
	if l.pos < len(l.input) && (l.input[l.pos] == 'e' || l.input[l.pos] == 'E') {
		end := l.pos + 1
		if end < len(l.input) && (l.input[end] == '+' || l.input[end] == '-') {
			end++
		}
		if end < len(l.input) && unicode.IsDigit(l.input[end]) {
			for end < len(l.input) && unicode.IsDigit(l.input[end]) {
				end++
			}
			l.pos = end
		}
	}
	return token{kind: tokNumber, text: string(l.input[start:l.pos]), pos: start}
}

// lexDollarIdent scans the identifier name after '$'.
func (l *lexer) lexDollarIdent(start int) token {
	nameStart := l.pos
	for l.pos < len(l.input) && (l.input[l.pos] == '_' || unicode.IsLetter(l.input[l.pos]) || unicode.IsDigit(l.input[l.pos])) {
		l.pos++
	}
	if l.pos == nameStart {
		// bare '$' with no following ident
		l.fail(start, "expected a name after %q", "$")
		return token{kind: tokIdent, text: "$", pos: start}
	}
	name := string(l.input[nameStart:l.pos])
	return token{kind: tokDollarIdent, text: name, pos: start}
}

func (l *lexer) lexIdent(start int) token {
	for l.pos < len(l.input) && (l.input[l.pos] == '_' || unicode.IsLetter(l.input[l.pos]) || unicode.IsDigit(l.input[l.pos]) || l.input[l.pos] == '-') {
		l.pos++
	}
	text := string(l.input[start:l.pos])
	switch text {
	case "and":
		return token{kind: tokAnd, text: text, pos: start}
	case "or":
		return token{kind: tokOr, text: text, pos: start}
	case "not":
		return token{kind: tokNot, text: text, pos: start}
	case "null":
		return token{kind: tokNull, text: text, pos: start}
	case "true":
		return token{kind: tokTrue, text: text, pos: start}
	case "false":
		return token{kind: tokFalse, text: text, pos: start}
	}
	return token{kind: tokIdent, text: text, pos: start}
}

// ---- Recursive-descent parser ----

type parser struct {
	tokens []token
	pos    int
}

func parseFilter(expr string) (*filter, error) {
	tokens, err := lex(expr)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: tokens}
	f, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokEOF {
		return nil, fmt.Errorf("unexpected token %q at position %d", p.peek().text, p.peek().pos)
	}
	return f, nil
}

func (p *parser) peek() token {
	if p.pos >= len(p.tokens) {
		return token{kind: tokEOF}
	}
	return p.tokens[p.pos]
}

func (p *parser) consume() token {
	t := p.peek()
	p.pos++
	return t
}

func (p *parser) expect(k tokenKind) (token, error) {
	t := p.peek()
	if t.kind != k {
		return t, fmt.Errorf("expected token kind %d, got %q", k, t.text)
	}
	p.pos++
	return t, nil
}

// parseExpr: comma-separated list (lowest precedence).
func (p *parser) parseExpr() (*filter, error) {
	left, err := p.parsePipe()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokComma {
		p.consume()
		right, err := p.parsePipe()
		if err != nil {
			return nil, err
		}
		left = &filter{kind: fComma, left: left, right: right}
	}
	return left, nil
}

// parsePipe: pipe operator.
func (p *parser) parsePipe() (*filter, error) {
	left, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokPipe {
		p.consume()
		right, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		left = &filter{kind: fPipe, left: left, right: right}
	}
	return left, nil
}

// parseOr / parseAnd / parseCmp / parseAdd: standard binary precedence levels.
func (p *parser) parseOr() (*filter, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokOr {
		p.consume()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &filter{kind: fBinOp, op: "or", left: left, right: right}
	}
	return left, nil
}

func (p *parser) parseAnd() (*filter, error) {
	left, err := p.parseCmp()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokAnd {
		p.consume()
		right, err := p.parseCmp()
		if err != nil {
			return nil, err
		}
		left = &filter{kind: fBinOp, op: "and", left: left, right: right}
	}
	return left, nil
}

func (p *parser) parseCmp() (*filter, error) {
	left, err := p.parseAdd()
	if err != nil {
		return nil, err
	}
	for {
		switch p.peek().kind {
		case tokEq, tokNeq, tokLt, tokGt, tokLte, tokGte:
			op := p.consume().text
			right, err := p.parseAdd()
			if err != nil {
				return nil, err
			}
			left = &filter{kind: fBinOp, op: op, left: left, right: right}
		default:
			return left, nil
		}
	}
}

func (p *parser) parseAdd() (*filter, error) {
	left, err := p.parseMul()
	if err != nil {
		return nil, err
	}
	for {
		switch p.peek().kind {
		case tokPlus, tokMinus:
			op := p.consume().text
			right, err := p.parseMul()
			if err != nil {
				return nil, err
			}
			left = &filter{kind: fBinOp, op: op, left: left, right: right}
		default:
			return left, nil
		}
	}
}

func (p *parser) parseMul() (*filter, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		switch p.peek().kind {
		case tokStar, tokSlash, tokPercent:
			op := p.consume().text
			right, err := p.parseUnary()
			if err != nil {
				return nil, err
			}
			left = &filter{kind: fBinOp, op: op, left: left, right: right}
		default:
			return left, nil
		}
	}
}

func (p *parser) parseUnary() (*filter, error) {
	switch p.peek().kind {
	case tokNot:
		// "not x", or the builtin on its own as in ".x | not".
		p.consume()
		if !p.atOperand() {
			return &filter{kind: fBuiltin, builtinName: "not"}, nil
		}
		inner, err := p.parsePostfix()
		if err != nil {
			return nil, err
		}
		return &filter{kind: fBuiltin, builtinName: "not", builtinArgs: []*filter{inner}}, nil
	case tokMinus:
		p.consume()
		inner, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		zero := &filter{kind: fLiteral, literal: intValue(new(big.Int))}
		return &filter{kind: fBinOp, op: "-", left: zero, right: inner}, nil
	}
	return p.parsePostfix()
}

// atOperand reports whether an expression starts here.
func (p *parser) atOperand() bool {
	switch tok := p.peek(); tok.kind {
	case tokDot, tokDotDot, tokLBracket, tokLBrace, tokLParen, tokNull, tokTrue, tokFalse,
		tokNumber, tokString, tokDollarIdent:
		return true
	case tokIdent:
		return tok.text != "then" && tok.text != "else" && tok.text != "end" && tok.text != "catch"
	}
	return false
}

// atFieldName reports whether a field name follows directly after dot. After a
// space, as in "if . then", it is not a field name.
func (p *parser) atFieldName(dot token) bool {
	return p.peek().pos == dot.pos+1 && (isName(p.peek()) || p.peek().kind == tokString)
}

// isName reports whether tok is a name; the keywords are names too where one is expected.
func isName(tok token) bool {
	switch tok.kind {
	case tokIdent, tokAnd, tokOr, tokNot, tokNull, tokTrue, tokFalse:
		return true
	}
	return false
}

// parsePostfix: handles ? optional suffix and chained field/index access.
func (p *parser) parsePostfix() (*filter, error) {
	f, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for {
		switch p.peek().kind {
		case tokQuestion:
			p.consume()
			f = &filter{kind: fOptional, inner: f}
		case tokDot:
			// Chained: .foo.bar or .[0]
			inner, err := p.parseDotSuffix()
			if err != nil {
				return nil, err
			}
			f = &filter{kind: fPipe, left: f, right: inner}
		case tokLBracket:
			// Could be .[n] or .[] chained
			inner, err := p.parseBracketSuffix()
			if err != nil {
				return nil, err
			}
			f = &filter{kind: fPipe, left: f, right: inner}
		default:
			return f, nil
		}
	}
}

// parsePrimary: atomic expressions.
func (p *parser) parsePrimary() (*filter, error) {
	tok := p.peek()

	switch tok.kind {
	case tokDot:
		return p.parseDotExpr()
	case tokLBracket:
		return p.parseArrayConstruct()
	case tokLBrace:
		return p.parseObjectConstruct()
	case tokLParen:
		p.consume()
		inner, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if _, err := p.expect(tokRParen); err != nil {
			return nil, err
		}
		return inner, nil
	case tokNull:
		p.consume()
		return &filter{kind: fLiteral, literal: &Value{kind: kindNull}}, nil
	case tokTrue:
		p.consume()
		return &filter{kind: fLiteral, literal: &Value{kind: kindBool, boolVal: true}}, nil
	case tokFalse:
		p.consume()
		return &filter{kind: fLiteral, literal: &Value{kind: kindBool, boolVal: false}}, nil
	case tokNumber:
		p.consume()
		num, err := decimalValue(tok.text)
		if err != nil {
			return nil, fmt.Errorf("invalid number: %q", tok.text)
		}
		return &filter{kind: fLiteral, literal: num}, nil
	case tokString:
		p.consume()
		return &filter{kind: fLiteral, literal: &Value{kind: kindString, strVal: tok.text}}, nil
	case tokDollarIdent:
		// $name — bound variable reference
		p.consume()
		return &filter{kind: fVar, fieldName: tok.text}, nil
	case tokIdent:
		return p.parseBuiltinOrIdent()
	case tokDotDot:
		p.consume()
		return &filter{kind: fBuiltin, builtinName: "recurse"}, nil
	case tokEOF:
		return nil, errors.New("unexpected end of the filter")
	}

	return nil, fmt.Errorf("unexpected token %q at position %d", tok.text, tok.pos)
}

func (p *parser) parseDotExpr() (*filter, error) {
	dot := p.consume() // consume '.'

	// Check for .[..] or .[]
	if p.peek().kind == tokLBracket {
		return p.parseBracketSuffix()
	}

	// .foo or . (identity)
	if p.atFieldName(dot) {
		tok := p.consume()
		opt := false
		if p.peek().kind == tokQuestion {
			p.consume()
			opt = true
		}
		return &filter{kind: fField, fieldName: tok.text, optional: opt}, nil
	}

	// bare dot = identity
	return &filter{kind: fIdentity}, nil
}

// parseDotSuffix parses a chained .foo or .[n] after an existing expression.
func (p *parser) parseDotSuffix() (*filter, error) {
	dot := p.consume() // consume '.'

	if p.peek().kind == tokLBracket {
		return p.parseBracketSuffix()
	}

	if p.atFieldName(dot) {
		tok := p.consume()
		opt := false
		if p.peek().kind == tokQuestion {
			p.consume()
			opt = true
		}
		return &filter{kind: fField, fieldName: tok.text, optional: opt}, nil
	}

	// Bare dot after something = pipeable identity
	return &filter{kind: fIdentity}, nil
}

func (p *parser) parseBracketSuffix() (*filter, error) {
	p.consume() // consume '['

	// .[] — iterator
	if p.peek().kind == tokRBracket {
		p.consume()
		return &filter{kind: fIter}, nil
	}

	// .[n] — index
	tok := p.peek()
	if tok.kind == tokNumber {
		p.consume()
		n, err := strconv.Atoi(tok.text)
		if err != nil {
			return nil, fmt.Errorf("invalid index %s", tok.text)
		}
		if _, err := p.expect(tokRBracket); err != nil {
			return nil, err
		}
		return &filter{kind: fIndex, indexVal: n}, nil
	}

	// .["-n"] — negative index as string? Handle minus.
	if tok.kind == tokMinus {
		p.consume()
		numTok, err := p.expect(tokNumber)
		if err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(numTok.text)
		if err != nil {
			return nil, fmt.Errorf("invalid index -%s", numTok.text)
		}
		if _, err := p.expect(tokRBracket); err != nil {
			return nil, err
		}
		return &filter{kind: fIndex, indexVal: -n}, nil
	}

	// .["key"] — field access via string
	if tok.kind == tokString {
		p.consume()
		if _, err := p.expect(tokRBracket); err != nil {
			return nil, err
		}
		return &filter{kind: fField, fieldName: tok.text}, nil
	}

	return nil, fmt.Errorf("unexpected token %q in [ ]", tok.text)
}


func (p *parser) parseBuiltinOrIdent() (*filter, error) {
	tok := p.consume()
	name := tok.text

	// if-then-else
	if name == "if" {
		return p.parseIf()
	}
	// try-catch
	if name == "try" {
		return p.parseTry()
	}

	// Check for args in parens
	var args []*filter
	if p.peek().kind == tokLParen {
		p.consume()
		// parse semicolon-separated argument list
		if p.peek().kind != tokRParen {
			arg, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			args = append(args, arg)
			for p.peek().kind == tokSemicolon {
				p.consume()
				arg, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				args = append(args, arg)
			}
		}
		if _, err := p.expect(tokRParen); err != nil {
			return nil, err
		}
	}

	if err := checkBuiltin(name, len(args)); err != nil {
		return nil, err
	}
	return &filter{kind: fBuiltin, builtinName: name, builtinArgs: args}, nil
}

func (p *parser) parseIf() (*filter, error) {
	cond, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	// expect "then"
	if p.peek().kind != tokIdent || p.peek().text != "then" {
		return nil, fmt.Errorf("expected 'then' after if condition")
	}
	p.consume()
	thenF, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	var elseF *filter
	if p.peek().kind == tokIdent && p.peek().text == "else" {
		p.consume()
		elseF, err = p.parseExpr()
		if err != nil {
			return nil, err
		}
	}
	// expect "end"
	if p.peek().kind == tokIdent && p.peek().text == "end" {
		p.consume()
	}
	return &filter{kind: fIf, cond: cond, thenF: thenF, elseF: elseF}, nil
}

func (p *parser) parseTry() (*filter, error) {
	body, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	var catch *filter
	if p.peek().kind == tokIdent && p.peek().text == "catch" {
		p.consume()
		catch, err = p.parseExpr()
		if err != nil {
			return nil, err
		}
	}
	return &filter{kind: fTry, left: body, right: catch}, nil
}

func (p *parser) parseArrayConstruct() (*filter, error) {
	p.consume() // [
	if p.peek().kind == tokRBracket {
		p.consume()
		return &filter{kind: fArray, inner: &filter{kind: fBuiltin, builtinName: "empty"}}, nil
	}
	inner, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(tokRBracket); err != nil {
		return nil, err
	}
	return &filter{kind: fArray, inner: inner}, nil
}

func (p *parser) parseObjectConstruct() (*filter, error) {
	p.consume() // {
	var fields []objField
	for p.peek().kind != tokRBrace && p.peek().kind != tokEOF {
		var of objField
		tok := p.peek()
		if tok.kind == tokString || isName(tok) {
			p.consume()
			of.key = tok.text
		} else if tok.kind == tokLParen {
			p.consume()
			expr, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if _, err := p.expect(tokRParen); err != nil {
				return nil, err
			}
			of.keyExpr = expr
		} else {
			return nil, fmt.Errorf("expected key in object constructor, got %q", tok.text)
		}
		if p.peek().kind == tokColon {
			p.consume()
			valF, err := p.parsePipe()
			if err != nil {
				return nil, err
			}
			of.valueExp = valF
		} else if of.keyExpr != nil {
			return nil, errors.New("expected ':' after a computed object key")
		} else {
			// shorthand: {foo} = {foo: .foo}
			of.valueExp = &filter{kind: fField, fieldName: of.key}
		}
		fields = append(fields, of)
		if p.peek().kind == tokComma {
			p.consume()
		}
	}
	if _, err := p.expect(tokRBrace); err != nil {
		return nil, err
	}
	return &filter{kind: fObject, objFields: fields}, nil
}

// ---- Evaluator ----

// evalFilter evaluates a filter against an input value, returning a stream of output values.
func evalFilter(f *filter, input *Value, ctx evalContext) ([]*Value, error) {
	switch f.kind {
	case fIdentity:
		return []*Value{input}, nil

	case fField:
		result, err := input.getField(f.fieldName)
		if err != nil {
			if f.optional {
				return nil, nil
			}
			return nil, err
		}
		return []*Value{result}, nil

	case fIndex:
		result, err := input.getIndex(f.indexVal)
		if err != nil {
			return nil, err
		}
		return []*Value{result}, nil

	case fIter:
		items, err := input.iterate()
		if err != nil {
			return nil, err
		}
		return items, nil

	case fVar:
		// $name — look up in ctx.args
		if ctx.args != nil {
			if v, ok := ctx.args[f.fieldName]; ok {
				return []*Value{v}, nil
			}
		}
		return nil, fmt.Errorf("$%s is not defined (see --arg and --argjson)", f.fieldName)

	case fPipe:
		lefts, err := evalFilter(f.left, input, ctx)
		if err != nil {
			return nil, err
		}
		var results []*Value
		for _, l := range lefts {
			rs, err := evalFilter(f.right, l, ctx)
			if err != nil {
				return nil, err
			}
			results = append(results, rs...)
		}
		return results, nil

	case fComma:
		lefts, err := evalFilter(f.left, input, ctx)
		if err != nil {
			return nil, err
		}
		rights, err := evalFilter(f.right, input, ctx)
		if err != nil {
			return nil, err
		}
		// lefts may be the items of a list itself; appending to it would write there.
		both := make([]*Value, 0, len(lefts)+len(rights))
		return append(append(both, lefts...), rights...), nil

	case fOptional:
		results, _ := evalFilter(f.inner, input, ctx)
		return results, nil

	case fLiteral:
		return []*Value{f.literal}, nil

	case fBuiltin:
		return evalBuiltin(f, input, ctx)

	case fArray:
		results, err := evalFilter(f.inner, input, ctx)
		if err != nil {
			return nil, err
		}
		// filter out nil results from empty-producers
		var cleaned []*Value
		for _, r := range results {
			if r != nil {
				cleaned = append(cleaned, r)
			}
		}
		return []*Value{{kind: kindArray, arrVal: cleaned}}, nil

	case fObject:
		return evalObjectConstruct(f, input, ctx)

	case fBinOp:
		return evalBinOp(f, input, ctx)

	case fIf:
		conds, err := evalFilter(f.cond, input, ctx)
		if err != nil {
			return nil, err
		}
		var results []*Value
		for _, c := range conds {
			var branch *filter
			if c.truthy() {
				branch = f.thenF
			} else if f.elseF != nil {
				branch = f.elseF
			} else {
				continue
			}
			rs, err := evalFilter(branch, input, ctx)
			if err != nil {
				return nil, err
			}
			results = append(results, rs...)
		}
		return results, nil

	case fTry:
		results, err := evalFilter(f.left, input, ctx)
		if err != nil {
			if f.right != nil {
				errVal := &Value{kind: kindString, strVal: err.Error()}
				return evalFilter(f.right, errVal, ctx)
			}
			return nil, nil
		}
		return results, nil
	}

	return nil, fmt.Errorf("unhandled filter kind %d", f.kind)
}

func evalBuiltin(f *filter, input *Value, ctx evalContext) ([]*Value, error) {
	switch f.builtinName {
	case "keys":
		v, err := input.keys(true)
		if err != nil {
			return nil, err
		}
		return []*Value{v}, nil

	case "keys_unsorted":
		v, err := input.keys(false)
		if err != nil {
			return nil, err
		}
		return []*Value{v}, nil

	case "values":
		switch input.kind {
		case kindDict:
			vals := make([]*Value, len(input.dictKeys))
			for i, k := range input.dictKeys {
				vals[i] = input.dictVals[k]
			}
			return []*Value{{kind: kindArray, arrVal: vals}}, nil
		case kindArray:
			return []*Value{{kind: kindArray, arrVal: input.arrVal}}, nil
		default:
			return nil, fmt.Errorf("values requires object or array, got %s", input.typeName())
		}

	case "length":
		n, err := input.length()
		if err != nil {
			return nil, err
		}
		return []*Value{intValue(big.NewInt(int64(n)))}, nil

	case "type":
		return []*Value{{kind: kindString, strVal: input.typeName()}}, nil

	case "not":
		if len(f.builtinArgs) > 0 {
			results, err := evalFilter(f.builtinArgs[0], input, ctx)
			if err != nil {
				return nil, err
			}
			var out []*Value
			for _, r := range results {
				out = append(out, &Value{kind: kindBool, boolVal: !r.truthy()})
			}
			return out, nil
		}
		return []*Value{{kind: kindBool, boolVal: !input.truthy()}}, nil

	case "select":
		if len(f.builtinArgs) == 0 {
			return nil, fmt.Errorf("select requires an argument")
		}
		results, err := evalFilter(f.builtinArgs[0], input, ctx)
		if err != nil {
			return nil, nil // select silently drops errors
		}
		for _, r := range results {
			if r.truthy() {
				return []*Value{input}, nil
			}
		}
		return nil, nil

	case "map":
		if len(f.builtinArgs) == 0 {
			return nil, fmt.Errorf("map requires an argument")
		}
		items, err := input.iterate()
		if err != nil {
			return nil, err
		}
		var out []*Value
		for _, item := range items {
			rs, err := evalFilter(f.builtinArgs[0], item, ctx)
			if err != nil {
				return nil, err
			}
			out = append(out, rs...)
		}
		return []*Value{{kind: kindArray, arrVal: out}}, nil

	case "tostring":
		if input.kind == kindString {
			return []*Value{input}, nil
		}
		s := valueToSetayString(input)
		return []*Value{{kind: kindString, strVal: s}}, nil

	case "tonumber":
		if input.kind == kindNumber {
			return []*Value{input}, nil
		}
		if input.kind == kindString {
			num, err := decimalValue(input.strVal)
			if err != nil {
				return nil, fmt.Errorf("invalid number: %q", input.strVal)
			}
			return []*Value{num}, nil
		}
		return nil, fmt.Errorf("cannot convert %s to number", input.typeName())

	case "ascii_downcase":
		if input.kind != kindString {
			return nil, fmt.Errorf("ascii_downcase requires string, got %s", input.typeName())
		}
		return []*Value{{kind: kindString, strVal: mapASCII(input.strVal, 'A', 'Z', 'a'-'A')}}, nil

	case "ascii_upcase":
		if input.kind != kindString {
			return nil, fmt.Errorf("ascii_upcase requires string, got %s", input.typeName())
		}
		return []*Value{{kind: kindString, strVal: mapASCII(input.strVal, 'a', 'z', 'A'-'a')}}, nil

	case "ltrimstr":
		if len(f.builtinArgs) == 0 {
			return nil, fmt.Errorf("ltrimstr requires an argument")
		}
		args, err := evalFilter(f.builtinArgs[0], input, ctx)
		if err != nil {
			return nil, err
		}
		if len(args) == 0 || args[0].kind != kindString {
			return []*Value{input}, nil
		}
		prefix := args[0].strVal
		if input.kind == kindString {
			return []*Value{{kind: kindString, strVal: strings.TrimPrefix(input.strVal, prefix)}}, nil
		}
		return []*Value{input}, nil

	case "rtrimstr":
		if len(f.builtinArgs) == 0 {
			return nil, fmt.Errorf("rtrimstr requires an argument")
		}
		args, err := evalFilter(f.builtinArgs[0], input, ctx)
		if err != nil {
			return nil, err
		}
		if len(args) == 0 || args[0].kind != kindString {
			return []*Value{input}, nil
		}
		suffix := args[0].strVal
		if input.kind == kindString {
			return []*Value{{kind: kindString, strVal: strings.TrimSuffix(input.strVal, suffix)}}, nil
		}
		return []*Value{input}, nil

	case "startswith":
		if len(f.builtinArgs) == 0 {
			return nil, fmt.Errorf("startswith requires an argument")
		}
		arg, ok, err := stringArg(f, input, ctx)
		if err != nil || !ok {
			return nil, err
		}
		ok = input.kind == kindString && strings.HasPrefix(input.strVal, arg)
		return []*Value{{kind: kindBool, boolVal: ok}}, nil

	case "endswith":
		if len(f.builtinArgs) == 0 {
			return nil, fmt.Errorf("endswith requires an argument")
		}
		arg, ok, err := stringArg(f, input, ctx)
		if err != nil || !ok {
			return nil, err
		}
		ok = input.kind == kindString && strings.HasSuffix(input.strVal, arg)
		return []*Value{{kind: kindBool, boolVal: ok}}, nil

	case "split":
		if len(f.builtinArgs) == 0 {
			return nil, fmt.Errorf("split requires an argument")
		}
		arg, ok, err := stringArg(f, input, ctx)
		if err != nil || !ok {
			return nil, err
		}
		if input.kind != kindString {
			return nil, fmt.Errorf("split requires string input")
		}
		parts := strings.Split(input.strVal, arg)
		arr := make([]*Value, len(parts))
		for i, p := range parts {
			arr[i] = &Value{kind: kindString, strVal: p}
		}
		return []*Value{{kind: kindArray, arrVal: arr}}, nil

	case "join":
		if len(f.builtinArgs) == 0 {
			return nil, fmt.Errorf("join requires an argument")
		}
		arg, ok, err := stringArg(f, input, ctx)
		if err != nil || !ok {
			return nil, err
		}
		sep := arg
		if input.kind != kindArray {
			return nil, fmt.Errorf("join requires array input")
		}
		var parts []string
		for _, item := range input.arrVal {
			text := ""
			if item.kind != kindNull {
				if text, err = scalarText(item); err != nil {
					return nil, fmt.Errorf("join: %w", err)
				}
			}
			parts = append(parts, text)
		}
		return []*Value{{kind: kindString, strVal: strings.Join(parts, sep)}}, nil

	case "has":
		if len(f.builtinArgs) == 0 {
			return nil, fmt.Errorf("has requires an argument")
		}
		args, err := evalFilter(f.builtinArgs[0], &Value{kind: kindNull}, ctx)
		if err != nil || len(args) == 0 {
			return nil, err
		}
		switch input.kind {
		case kindDict:
			if args[0].kind != kindString {
				return nil, fmt.Errorf("has requires a string for an object, got %s", args[0].typeName())
			}
			_, ok := input.dictVals[args[0].strVal]
			return []*Value{{kind: kindBool, boolVal: ok}}, nil
		case kindSet:
			for _, k := range input.setKeys {
				if setKeyText(k) == setKeyText(args[0]) {
					return []*Value{{kind: kindBool, boolVal: true}}, nil
				}
			}
			return []*Value{{kind: kindBool, boolVal: false}}, nil
		default:
			return nil, fmt.Errorf("has requires object or set, got %s", input.typeName())
		}

	case "reverse":
		if input.kind != kindArray {
			return nil, fmt.Errorf("reverse requires array, got %s", input.typeName())
		}
		n := len(input.arrVal)
		rev := make([]*Value, n)
		for i, v := range input.arrVal {
			rev[n-1-i] = v
		}
		return []*Value{{kind: kindArray, arrVal: rev}}, nil

	case "flatten":
		if input.kind != kindArray {
			return nil, fmt.Errorf("flatten requires array, got %s", input.typeName())
		}
		depth := -1 // all the way
		if len(f.builtinArgs) > 0 {
			args, err := evalFilter(f.builtinArgs[0], input, ctx)
			if err != nil || len(args) == 0 {
				return nil, err
			}
			if args[0].kind != kindNumber || args[0].numFloat < 0 {
				return nil, errors.New("flatten requires a depth of 0 or more")
			}
			depth = int(math.Min(args[0].numFloat, math.MaxInt32))
		}
		flat := flattenArray(input.arrVal, depth)
		return []*Value{{kind: kindArray, arrVal: flat}}, nil

	case "first":
		if len(f.builtinArgs) > 0 {
			results, err := evalFilter(f.builtinArgs[0], input, ctx)
			if err != nil {
				return nil, err
			}
			if len(results) == 0 {
				return []*Value{{kind: kindNull}}, nil
			}
			return []*Value{results[0]}, nil
		}
		if input.kind != kindArray || len(input.arrVal) == 0 {
			return []*Value{{kind: kindNull}}, nil
		}
		return []*Value{input.arrVal[0]}, nil

	case "last":
		if len(f.builtinArgs) > 0 {
			results, err := evalFilter(f.builtinArgs[0], input, ctx)
			if err != nil {
				return nil, err
			}
			if len(results) == 0 {
				return []*Value{{kind: kindNull}}, nil
			}
			return []*Value{results[len(results)-1]}, nil
		}
		if input.kind != kindArray || len(input.arrVal) == 0 {
			return []*Value{{kind: kindNull}}, nil
		}
		return []*Value{input.arrVal[len(input.arrVal)-1]}, nil

	case "empty":
		return nil, nil

	case "add":
		if input.kind == kindNull {
			return []*Value{input}, nil
		}
		items, err := input.iterate()
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			return []*Value{{kind: kindNull}}, nil
		}
		acc := items[0]
		for _, v := range items[1:] {
			var err error
			acc, err = addValues(acc, v)
			if err != nil {
				return nil, err
			}
		}
		return []*Value{acc}, nil

	case "unique":
		if input.kind != kindArray {
			return nil, fmt.Errorf("unique requires array")
		}
		seen := map[string]bool{}
		var out []*Value
		for _, v := range input.arrVal {
			key := comparisonText(v)
			if !seen[key] {
				seen[key] = true
				out = append(out, v)
			}
		}
		return []*Value{{kind: kindArray, arrVal: out}}, nil

	case "env":
		// Return environment as a dict
		v := &Value{kind: kindDict, dictVals: make(map[string]*Value)}
		for _, e := range os.Environ() {
			parts := strings.SplitN(e, "=", 2)
			// Windows has names such as "=C:", which come out empty here.
			if len(parts) == 2 && parts[0] != "" && v.dictVals[parts[0]] == nil {
				v.dictKeys = append(v.dictKeys, parts[0])
				v.dictVals[parts[0]] = &Value{kind: kindString, strVal: parts[1]}
			}
		}
		return []*Value{v}, nil

	case "to_entries":
		if input.kind != kindDict {
			return nil, fmt.Errorf("to_entries requires object, got %s", input.typeName())
		}
		var arr []*Value
		for _, k := range input.dictKeys {
			entry := &Value{
				kind:     kindDict,
				dictKeys: []string{"name", "value"},
				dictVals: map[string]*Value{
					"name":  {kind: kindString, strVal: k, written: input.keysWritten[k]},
					"value": input.dictVals[k],
				},
			}
			arr = append(arr, entry)
		}
		return []*Value{{kind: kindArray, arrVal: arr}}, nil

	case "from_entries":
		if input.kind != kindArray {
			return nil, fmt.Errorf("from_entries requires array, got %s", input.typeName())
		}
		result := &Value{kind: kindDict, dictVals: make(map[string]*Value)}
		for _, entry := range input.arrVal {
			if entry.kind != kindDict {
				return nil, fmt.Errorf("from_entries requires objects with a name and a value, got %s", entry.typeName())
			}
			// Accept "name"/"key" and "value"
			name, ok := entry.dictVals["name"]
			if !ok {
				name, ok = entry.dictVals["key"]
			}
			if !ok {
				return nil, errors.New("from_entries: an entry has no name")
			}
			key, err := scalarText(name)
			if err != nil {
				return nil, fmt.Errorf("from_entries: %w", err)
			}
			val := entry.dictVals["value"]
			if val == nil {
				val = &Value{kind: kindNull}
			}
			result.setEntry(key, name.written, val)
		}
		return []*Value{result}, nil

	case "with_entries":
		if len(f.builtinArgs) == 0 {
			return nil, fmt.Errorf("with_entries requires an argument")
		}
		// to_entries | map(f) | from_entries
		entries, err := evalBuiltin(&filter{kind: fBuiltin, builtinName: "to_entries"}, input, ctx)
		if err != nil {
			return nil, err
		}
		mapFilter := &filter{kind: fBuiltin, builtinName: "map", builtinArgs: f.builtinArgs}
		mapped, err := evalBuiltin(mapFilter, entries[0], ctx)
		if err != nil {
			return nil, err
		}
		return evalBuiltin(&filter{kind: fBuiltin, builtinName: "from_entries"}, mapped[0], ctx)

	case "sort":
		if input.kind != kindArray {
			return nil, fmt.Errorf("sort requires array, got %s", input.typeName())
		}
		return []*Value{{kind: kindArray, arrVal: sortedByKeys(input.arrVal, input.arrVal)}}, nil

	case "sort_by":
		if len(f.builtinArgs) == 0 || input.kind != kindArray {
			return nil, fmt.Errorf("sort_by requires an argument and array input")
		}
		keys, err := sortKeys(f.builtinArgs[0], input.arrVal, ctx)
		if err != nil {
			return nil, err
		}
		return []*Value{{kind: kindArray, arrVal: sortedByKeys(input.arrVal, keys)}}, nil

	case "group_by":
		if len(f.builtinArgs) == 0 || input.kind != kindArray {
			return nil, fmt.Errorf("group_by requires an argument and array input")
		}
		keys, err := sortKeys(f.builtinArgs[0], input.arrVal, ctx)
		if err != nil {
			return nil, err
		}
		var groups []*Value
		byKey := map[string]*Value{}
		for i, item := range input.arrVal {
			key := comparisonText(keys[i])
			group := byKey[key]
			if group == nil {
				group = &Value{kind: kindArray}
				byKey[key] = group
				groups = append(groups, group)
			}
			group.arrVal = append(group.arrVal, item)
		}
		return []*Value{{kind: kindArray, arrVal: groups}}, nil

	case "min_by", "max_by":
		if len(f.builtinArgs) == 0 || input.kind != kindArray {
			return nil, fmt.Errorf("%s requires an argument and array input", f.builtinName)
		}
		if len(input.arrVal) == 0 {
			return []*Value{{kind: kindNull}}, nil
		}
		isMin := f.builtinName == "min_by"
		keys, err := sortKeys(f.builtinArgs[0], input.arrVal, ctx)
		if err != nil {
			return nil, err
		}
		best, bestKey := input.arrVal[0], keys[0]
		for i, item := range input.arrVal {
			cmp := compareValues(keys[i], bestKey)
			if (isMin && cmp < 0) || (!isMin && cmp > 0) {
				best, bestKey = item, keys[i]
			}
		}
		return []*Value{best}, nil

	case "min", "max":
		if input.kind != kindArray || len(input.arrVal) == 0 {
			return []*Value{{kind: kindNull}}, nil
		}
		best := input.arrVal[0]
		isMin := f.builtinName == "min"
		for _, v := range input.arrVal[1:] {
			cmp := compareValues(v, best)
			if (isMin && cmp < 0) || (!isMin && cmp > 0) {
				best = v
			}
		}
		return []*Value{best}, nil

	case "error":
		msg := "error"
		if len(f.builtinArgs) > 0 {
			rs, err := evalFilter(f.builtinArgs[0], input, ctx)
			if err != nil {
				return nil, err
			}
			if len(rs) > 0 {
				msg = setKeyText(rs[0])
			}
		} else if input.kind == kindString {
			msg = input.strVal
		}
		return nil, fmt.Errorf("%s", msg)

	case "debug":
		// Print to stderr and pass through
		fmt.Fprintf(os.Stderr, "[debug] %s\n", valueToSetayString(input))
		return []*Value{input}, nil

	case "tojson":
		opts := outputOptions{toJSON: true, indent: "  "}
		b, err := valueToJSONBytes(input, opts)
		if err != nil {
			return nil, err
		}
		return []*Value{{kind: kindString, strVal: string(b)}}, nil

	case "fromjson":
		if input.kind != kindString {
			return nil, fmt.Errorf("fromjson requires string, got %s", input.typeName())
		}
		v, err := jsonToValue(input.strVal)
		if err != nil {
			return nil, err
		}
		return []*Value{v}, nil

	case "recurse":
		if len(f.builtinArgs) > 0 {
			// recurse until error or empty
			var results []*Value
			var walk func(v *Value) error
			walk = func(v *Value) error {
				results = append(results, v)
				rs, err := evalFilter(f.builtinArgs[0], v, ctx)
				if err != nil {
					return nil
				}
				for _, r := range rs {
					if err := walk(r); err != nil {
						return err
					}
				}
				return nil
			}
			_ = walk(input)
			return results, nil
		}
		// Default: recurse into all nested values
		var results []*Value
		var walk func(v *Value)
		walk = func(v *Value) {
			results = append(results, v)
			switch v.kind {
			case kindArray:
				for _, item := range v.arrVal {
					walk(item)
				}
			case kindDict:
				for _, k := range v.dictKeys {
					walk(v.dictVals[k])
				}
			}
		}
		walk(input)
		return results, nil

	case "any":
		items, err := input.iterate()
		if err != nil {
			return nil, err
		}
		if len(f.builtinArgs) > 0 {
			for _, item := range items {
				rs, err := evalFilter(f.builtinArgs[0], item, ctx)
				if err != nil {
					continue
				}
				for _, r := range rs {
					if r.truthy() {
						return []*Value{{kind: kindBool, boolVal: true}}, nil
					}
				}
			}
		} else {
			for _, item := range items {
				if item.truthy() {
					return []*Value{{kind: kindBool, boolVal: true}}, nil
				}
			}
		}
		return []*Value{{kind: kindBool, boolVal: false}}, nil

	case "all":
		items, err := input.iterate()
		if err != nil {
			return nil, err
		}
		if len(f.builtinArgs) > 0 {
			for _, item := range items {
				rs, err := evalFilter(f.builtinArgs[0], item, ctx)
				if err != nil {
					return []*Value{{kind: kindBool, boolVal: false}}, nil
				}
				for _, r := range rs {
					if !r.truthy() {
						return []*Value{{kind: kindBool, boolVal: false}}, nil
					}
				}
			}
		} else {
			for _, item := range items {
				if !item.truthy() {
					return []*Value{{kind: kindBool, boolVal: false}}, nil
				}
			}
		}
		return []*Value{{kind: kindBool, boolVal: true}}, nil

	case "range":
		return evalRange(f, input, ctx)
	}

	return nil, fmt.Errorf("unknown function %q", f.builtinName)
}

func evalBinOp(f *filter, input *Value, ctx evalContext) ([]*Value, error) {
	lefts, err := evalFilter(f.left, input, ctx)
	if err != nil {
		return nil, err
	}
	rights, err := evalFilter(f.right, input, ctx)
	if err != nil {
		return nil, err
	}
	// Each output of one side meets each of the other.
	var results []*Value
	for _, r := range rights {
		for _, l := range lefts {
			rs, err := applyBinOp(f, l, r)
			if err != nil {
				return nil, err
			}
			results = append(results, rs...)
		}
	}
	return results, nil
}

func applyBinOp(f *filter, l, r *Value) ([]*Value, error) {
	switch f.op {
	case "==":
		return []*Value{{kind: kindBool, boolVal: valuesEqual(l, r)}}, nil
	case "!=":
		return []*Value{{kind: kindBool, boolVal: !valuesEqual(l, r)}}, nil
	case "<":
		return []*Value{{kind: kindBool, boolVal: compareValues(l, r) < 0}}, nil
	case ">":
		return []*Value{{kind: kindBool, boolVal: compareValues(l, r) > 0}}, nil
	case "<=":
		return []*Value{{kind: kindBool, boolVal: compareValues(l, r) <= 0}}, nil
	case ">=":
		return []*Value{{kind: kindBool, boolVal: compareValues(l, r) >= 0}}, nil
	case "and":
		return []*Value{{kind: kindBool, boolVal: l.truthy() && r.truthy()}}, nil
	case "or":
		return []*Value{{kind: kindBool, boolVal: l.truthy() || r.truthy()}}, nil
	case "+":
		v, err := addValues(l, r)
		if err != nil {
			return nil, err
		}
		return []*Value{v}, nil
	case "-", "*", "/", "%":
		if l.kind != kindNumber || r.kind != kindNumber {
			switch f.op {
			case "-":
				return nil, fmt.Errorf("cannot subtract %s from %s", r.typeName(), l.typeName())
			case "*":
				return nil, fmt.Errorf("cannot multiply %s by %s", l.typeName(), r.typeName())
			case "/":
				return nil, fmt.Errorf("cannot divide %s by %s", l.typeName(), r.typeName())
			}
			return nil, fmt.Errorf("cannot modulo %s by %s", l.typeName(), r.typeName())
		}
		v, err := arithmetic(f.op, l, r)
		if err != nil {
			return nil, err
		}
		return []*Value{v}, nil
	}
	return nil, fmt.Errorf("unknown operator: %s", f.op)
}

// insideDq writes a string value as the inside of a double-quoted string.
func insideDq(v *Value) string {
	if v.written != "" {
		return v.written[1 : len(v.written)-1]
	}
	return escapeDq(v.strVal)
}

func addValues(l, r *Value) (*Value, error) {
	switch {
	case l.kind == kindNull:
		return r, nil
	case r.kind == kindNull:
		return l, nil
	case l.kind == kindNumber && r.kind == kindNumber:
		return arithmetic("+", l, r)
	case l.kind == kindString && r.kind == kindString:
		sum := &Value{kind: kindString, strVal: l.strVal + r.strVal}
		if l.written != "" || r.written != "" {
			sum.written = `"` + insideDq(l) + insideDq(r) + `"`
		}
		return sum, nil
	case l.kind == kindArray && r.kind == kindArray:
		arr := make([]*Value, len(l.arrVal)+len(r.arrVal))
		copy(arr, l.arrVal)
		copy(arr[len(l.arrVal):], r.arrVal)
		return &Value{kind: kindArray, arrVal: arr}, nil
	case l.kind == kindDict && r.kind == kindDict:
		result := &Value{kind: kindDict, dictVals: make(map[string]*Value)}
		for _, k := range l.dictKeys {
			result.setEntry(k, l.keysWritten[k], l.dictVals[k])
		}
		for _, k := range r.dictKeys {
			result.setEntry(k, r.keysWritten[k], r.dictVals[k])
		}
		return result, nil
	}
	return nil, fmt.Errorf("cannot add %s and %s", l.typeName(), r.typeName())
}

func valuesEqual(l, r *Value) bool {
	if l.kind != r.kind {
		return false
	}
	switch l.kind {
	case kindNull:
		return true
	case kindBool:
		return l.boolVal == r.boolVal
	case kindNumber:
		return compareNumbers(l, r) == 0
	case kindString:
		return l.strVal == r.strVal
	case kindArray:
		if len(l.arrVal) != len(r.arrVal) {
			return false
		}
		for i := range l.arrVal {
			if !valuesEqual(l.arrVal[i], r.arrVal[i]) {
				return false
			}
		}
		return true
	case kindDict:
		if len(l.dictKeys) != len(r.dictKeys) {
			return false
		}
		for _, k := range l.dictKeys {
			rv, ok := r.dictVals[k]
			if !ok || !valuesEqual(l.dictVals[k], rv) {
				return false
			}
		}
		return true
	case kindSet, kindTimestamp, kindVarRef:
		return comparisonText(l) == comparisonText(r)
	}
	return false
}

// comparisonText is the text values are ordered and grouped by. It resembles the
// setay notation, but quotes every string alike: the quotes that valueToSetayString
// picks for the sake of reading the output back would affect the order. Likewise a
// set's elements are in a fixed order here, and a timestamp is in UTC.
func comparisonText(v *Value) string {
	quote := func(s string) string { return `"` + escapeWith(s, `"\`) + `"` }
	quoteKey := func(k string) string {
		if isUnquotedKey(k) {
			return k
		}
		return quote(k)
	}
	var parts []string
	switch v.kind {
	case kindNumber:
		return numberKey(v)
	case kindString:
		return quote(v.strVal)
	case kindArray:
		for _, item := range v.arrVal {
			parts = append(parts, comparisonText(item))
		}
		return "[ " + strings.Join(parts, ", ") + " ]"
	case kindDict:
		for _, k := range v.dictKeys {
			parts = append(parts, quoteKey(k)+" = "+comparisonText(v.dictVals[k]))
		}
		return "{ " + strings.Join(parts, "; ") + " }"
	case kindSet:
		for _, k := range v.setKeys {
			parts = append(parts, comparisonText(k)+"=")
		}
		sort.Strings(parts)
		unique := parts[:0]
		for i, p := range parts {
			if i == 0 || p != parts[i-1] {
				unique = append(unique, p)
			}
		}
		return "{ " + strings.Join(unique, "; ") + " }"
	case kindTimestamp:
		if v.written == "" {
			return `UtcTs("` + v.tsVal.UTC().Format("2006-01-02T15:04:05.000000000Z") + `")`
		}
	}
	return valueToSetayString(v)
}

func compareValues(l, r *Value) int {
	if l.kind == kindNumber && r.kind == kindNumber {
		return compareNumbers(l, r)
	}
	if l.kind == kindString && r.kind == kindString {
		return strings.Compare(l.strVal, r.strVal)
	}
	if l.kind == kindArray && r.kind == kindArray {
		for i := 0; i < len(l.arrVal) && i < len(r.arrVal); i++ {
			if cmp := compareValues(l.arrVal[i], r.arrVal[i]); cmp != 0 {
				return cmp
			}
		}
		return len(l.arrVal) - len(r.arrVal)
	}
	ls := comparisonText(l)
	rs := comparisonText(r)
	if ls < rs {
		return -1
	}
	if ls > rs {
		return 1
	}
	return 0
}

// mapASCII shifts the characters from first to last by delta.
func mapASCII(s string, first, last, delta rune) string {
	return strings.Map(func(r rune) rune {
		if r >= first && r <= last {
			return r + delta
		}
		return r
	}, s)
}

// flattenArray flattens up to depth levels of nesting, or all if depth is negative.
func flattenArray(arr []*Value, depth int) []*Value {
	var result []*Value
	for _, v := range arr {
		if v.kind == kindArray && depth != 0 {
			result = append(result, flattenArray(v.arrVal, depth-1)...)
		} else {
			result = append(result, v)
		}
	}
	return result
}
