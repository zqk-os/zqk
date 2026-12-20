package traversal

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/zqk-os/zqk/pkg/strutil"
)

// Standard error codes conforming to SPEC-ZPARQL-GRAPH-TRAVERSAL-GRAMMAR.
const (
	ErrCodeZPARQLSyntaxError          = "ERR_ZPARQL_SYNTAX_ERROR"
	ErrCodeZPARQLDisconnectedVariable = "ERR_ZPARQL_DISCONNECTED_VARIABLE"
	ErrCodeZPARQLInvalidEdgeType      = "ERR_ZPARQL_INVALID_EDGE_TYPE"
	ErrCodeZPARQLInvalidDepthRange    = "ERR_ZPARQL_INVALID_DEPTH_RANGE"
	ErrCodeZPARQLUndefinedProjection  = "ERR_ZPARQL_UNDEFINED_PROJECTION"
)

const (
	keywordStarts   = "STARTS"
	keywordEnds     = "ENDS"
	keywordIs       = "IS"
	keywordEmpty    = "EMPTY"
	keywordWith     = "WITH"
	keywordCase     = "CASE"
	keywordWhen     = "WHEN"
	keywordThen     = "THEN"
	keywordElse     = "ELSE"
	keywordEnd      = "END"
	keywordCoalesce = "COALESCE"
)

// TokenType represents lexical token types for ZPARQL.
type TokenType int

const (
	TokenEOF TokenType = iota
	TokenIdent
	TokenString
	TokenNumber
	TokenBool
	TokenNull
	TokenLParen    // (
	TokenRParen    // )
	TokenLBracket  // [
	TokenRBracket  // ]
	TokenLBrace    // {
	TokenRBrace    // }
	TokenColon     // :
	TokenComma     // ,
	TokenDot       // .
	TokenSemicolon // ;
	TokenMinus     // -
	TokenArrowR    // ->
	TokenArrowL    // <-
	TokenStar      // *
	TokenDotDot    // ..
	TokenEq        // = or ==
	TokenNotEq     // !=
	TokenLt        // <
	TokenLte       // <=
	TokenGt        // >
	TokenGte       // >=
	TokenRegex     // =~

	// Keywords
	TokenMatch
	TokenOptional
	TokenWhere
	TokenReturn
	TokenWith
	TokenDistinct
	TokenOrderBy
	TokenAsc
	TokenDesc
	TokenLimit
	TokenOffset
	TokenSkip
	TokenUnion
	TokenUnwind
	TokenAnd
	TokenOr
	TokenXor
	TokenNot
	TokenContains
	TokenIn
	TokenExists
	TokenCount
	TokenCollect
	TokenMin
	TokenMax
	TokenAs
	TokenCase
	TokenWhen
	TokenThen
	TokenElse
	TokenEnd
	TokenCoalesce
)

// Token represents a lexical token with source position.
type Token struct {
	Type   TokenType
	Value  string
	Line   int
	Column int
}

// Lexer tokenizes ZPARQL input text.
type Lexer struct {
	input []rune
	pos   int
	line  int
	col   int
}

// NewLexer creates a new ZPARQL lexer.
func NewLexer(input string) *Lexer {
	return &Lexer{
		input: []rune(input),
		pos:   0,
		line:  1,
		col:   1,
	}
}

func (l *Lexer) current() rune {
	if l.pos >= len(l.input) {
		return 0
	}
	return l.input[l.pos]
}

func (l *Lexer) peek(n int) rune {
	if l.pos+n >= len(l.input) {
		return 0
	}
	return l.input[l.pos+n]
}

func (l *Lexer) advance() rune {
	ch := l.current()
	l.pos++
	if ch == '\n' {
		l.line++
		l.col = 1
	} else {
		l.col++
	}
	return ch
}

func (l *Lexer) lineCol() (int, int) {
	return l.line, l.col
}

func (l *Lexer) skipWhitespaceAndComments() {
	for l.pos < len(l.input) {
		ch := l.current()
		if unicode.IsSpace(ch) {
			l.advance()
			continue
		}
		// Single-line comment // or --
		if (ch == '/' && l.peek(1) == '/') || (ch == '-' && l.peek(1) == '-') {
			for l.pos < len(l.input) && l.current() != '\n' {
				l.advance()
			}
			continue
		}
		// Multi-line comment /* */
		if ch == '/' && l.peek(1) == '*' {
			l.advance()
			l.advance()
			for l.pos < len(l.input) {
				if l.current() == '*' && l.peek(1) == '/' {
					l.advance()
					l.advance()
					break
				}
				l.advance()
			}
			continue
		}
		break
	}
}

// NextToken scans the next token.
func (l *Lexer) NextToken() (Token, error) {
	l.skipWhitespaceAndComments()

	if l.pos >= len(l.input) {
		return Token{Type: TokenEOF, Line: l.line, Column: l.col}, nil
	}

	startLine, startCol := l.lineCol()
	ch := l.current()

	// Handle arrows and punctuation
	if ch == '<' {
		if l.peek(1) == '-' {
			l.advance()
			l.advance()
			return Token{Type: TokenArrowL, Value: "<-", Line: startLine, Column: startCol}, nil
		}
		if l.peek(1) == '=' {
			l.advance()
			l.advance()
			return Token{Type: TokenLte, Value: "<=", Line: startLine, Column: startCol}, nil
		}
		l.advance()
		return Token{Type: TokenLt, Value: "<", Line: startLine, Column: startCol}, nil
	}

	if ch == '-' {
		if l.peek(1) == '>' {
			l.advance()
			l.advance()
			return Token{Type: TokenArrowR, Value: "->", Line: startLine, Column: startCol}, nil
		}
		// Check if it's a negative number
		if unicode.IsDigit(l.peek(1)) {
			return l.scanNumber()
		}
		l.advance()
		return Token{Type: TokenMinus, Value: "-", Line: startLine, Column: startCol}, nil
	}

	if ch == '.' {
		if l.peek(1) == '.' {
			l.advance()
			l.advance()
			return Token{Type: TokenDotDot, Value: "..", Line: startLine, Column: startCol}, nil
		}
		l.advance()
		return Token{Type: TokenDot, Value: ".", Line: startLine, Column: startCol}, nil
	}

	if ch == '!' && l.peek(1) == '=' {
		l.advance()
		l.advance()
		return Token{Type: TokenNotEq, Value: "!=", Line: startLine, Column: startCol}, nil
	}

	if ch == '=' {
		l.advance()
		if l.current() == '~' {
			l.advance()
			return Token{Type: TokenRegex, Value: "=~", Line: startLine, Column: startCol}, nil
		}
		if l.current() == '=' {
			l.advance()
		}
		return Token{Type: TokenEq, Value: "=", Line: startLine, Column: startCol}, nil
	}

	if ch == '>' {
		if l.peek(1) == '=' {
			l.advance()
			l.advance()
			return Token{Type: TokenGte, Value: ">=", Line: startLine, Column: startCol}, nil
		}
		l.advance()
		return Token{Type: TokenGt, Value: ">", Line: startLine, Column: startCol}, nil
	}

	// Single-character delimiters
	switch ch {
	case '(':
		l.advance()
		return Token{Type: TokenLParen, Value: "(", Line: startLine, Column: startCol}, nil
	case ')':
		l.advance()
		return Token{Type: TokenRParen, Value: ")", Line: startLine, Column: startCol}, nil
	case '[':
		l.advance()
		return Token{Type: TokenLBracket, Value: "[", Line: startLine, Column: startCol}, nil
	case ']':
		l.advance()
		return Token{Type: TokenRBracket, Value: "]", Line: startLine, Column: startCol}, nil
	case '{':
		l.advance()
		return Token{Type: TokenLBrace, Value: "{", Line: startLine, Column: startCol}, nil
	case '}':
		l.advance()
		return Token{Type: TokenRBrace, Value: "}", Line: startLine, Column: startCol}, nil
	case ':':
		l.advance()
		return Token{Type: TokenColon, Value: ":", Line: startLine, Column: startCol}, nil
	case ',':
		l.advance()
		return Token{Type: TokenComma, Value: ",", Line: startLine, Column: startCol}, nil
	case ';':
		l.advance()
		return Token{Type: TokenSemicolon, Value: ";", Line: startLine, Column: startCol}, nil
	case '*':
		l.advance()
		return Token{Type: TokenStar, Value: "*", Line: startLine, Column: startCol}, nil
	case '"', '\'':
		return l.scanString(ch)
	}

	if unicode.IsDigit(ch) {
		return l.scanNumber()
	}

	if unicode.IsLetter(ch) || ch == '_' || ch == '$' {
		return l.scanIdent()
	}

	l.advance()
	return Token{}, fmt.Errorf("%s: unexpected character %q at line %d, column %d", ErrCodeZPARQLSyntaxError, ch, startLine, startCol)
}

func (l *Lexer) scanString(quote rune) (Token, error) {
	startLine, startCol := l.lineCol()
	l.advance() // skip open quote

	var sb strings.Builder
	for l.pos < len(l.input) {
		ch := l.current()
		if ch == quote {
			l.advance() // skip close quote
			return Token{Type: TokenString, Value: sb.String(), Line: startLine, Column: startCol}, nil
		}
		if ch == '\\' {
			l.advance()
			if l.pos >= len(l.input) {
				break
			}
			escaped := l.advance()
			sb.WriteRune(strutil.DecodeEscapeRune(escaped))
			continue
		}
		sb.WriteRune(ch)
		l.advance()
	}

	return Token{}, fmt.Errorf("%s: unclosed string literal starting at line %d, column %d", ErrCodeZPARQLSyntaxError, startLine, startCol)
}

func (l *Lexer) scanNumber() (Token, error) {
	startLine, startCol := l.lineCol()
	var sb strings.Builder

	if l.current() == '-' {
		sb.WriteRune(l.advance())
	}

	for l.pos < len(l.input) && (unicode.IsDigit(l.current()) || l.current() == '.') {
		if l.current() == '.' && l.peek(1) == '.' {
			// Don't consume if range quantifier ..
			break
		}
		sb.WriteRune(l.advance())
	}

	return Token{Type: TokenNumber, Value: sb.String(), Line: startLine, Column: startCol}, nil
}

func (l *Lexer) scanIdent() (Token, error) {
	startLine, startCol := l.lineCol()
	var sb strings.Builder

	for l.pos < len(l.input) {
		ch := l.current()
		if unicode.IsLetter(ch) || unicode.IsDigit(ch) || ch == '_' || ch == '-' || ch == '$' {
			sb.WriteRune(l.advance())
		} else {
			break
		}
	}

	val := sb.String()
	upper := strings.ToUpper(val)

	tokenType := TokenIdent
	switch upper {
	case "MATCH":
		tokenType = TokenMatch
	case "OPTIONAL":
		tokenType = TokenOptional
	case "WHERE":
		tokenType = TokenWhere
	case "RETURN":
		tokenType = TokenReturn
	case keywordWith:
		tokenType = TokenWith
	case "DISTINCT":
		tokenType = TokenDistinct
	case "ORDER":
		// check if next token is BY
		tokenType = TokenOrderBy
	case "ASC":
		tokenType = TokenAsc
	case "DESC":
		tokenType = TokenDesc
	case "LIMIT":
		tokenType = TokenLimit
	case "OFFSET":
		tokenType = TokenOffset
	case "SKIP":
		tokenType = TokenSkip
	case "UNION":
		tokenType = TokenUnion
	case "UNWIND":
		tokenType = TokenUnwind
	case "AND":
		tokenType = TokenAnd
	case "OR":
		tokenType = TokenOr
	case "XOR":
		tokenType = TokenXor
	case "NOT":
		tokenType = TokenNot
	case "CONTAINS":
		tokenType = TokenContains
	case "IN":
		tokenType = TokenIn
	case "EXISTS":
		tokenType = TokenExists
	case "COUNT":
		tokenType = TokenCount
	case "COLLECT":
		tokenType = TokenCollect
	case "MIN":
		tokenType = TokenMin
	case "MAX":
		tokenType = TokenMax
	case "AS":
		tokenType = TokenAs
	case keywordCase:
		tokenType = TokenCase
	case keywordWhen:
		tokenType = TokenWhen
	case keywordThen:
		tokenType = TokenThen
	case keywordElse:
		tokenType = TokenElse
	case keywordEnd:
		tokenType = TokenEnd
	case keywordCoalesce:
		tokenType = TokenCoalesce
	case "TRUE", "FALSE":
		tokenType = TokenBool
	case "NULL":
		tokenType = TokenNull
	}

	return Token{Type: tokenType, Value: val, Line: startLine, Column: startCol}, nil
}

// Parser parses ZPARQL query string into QueryAST.
type Parser struct {
	tokens    []Token
	pos       int
	boundVars map[string]bool
}

// NewParser creates a new Parser.
func NewParser(input string) (*Parser, error) {
	lexer := NewLexer(input)
	var tokens []Token
	for {
		tok, err := lexer.NextToken()
		if err != nil {
			return nil, err
		}
		tokens = append(tokens, tok)
		if tok.Type == TokenEOF {
			break
		}
	}
	return &Parser{
		tokens:    tokens,
		pos:       0,
		boundVars: make(map[string]bool),
	}, nil
}

func (p *Parser) current() Token {
	if p.pos >= len(p.tokens) {
		return Token{Type: TokenEOF}
	}
	return p.tokens[p.pos]
}

func (p *Parser) peek() Token {
	if p.pos+1 >= len(p.tokens) {
		return Token{Type: TokenEOF}
	}
	return p.tokens[p.pos+1]
}

func (p *Parser) advance() Token {
	tok := p.current()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return tok
}

func (p *Parser) expect(tt TokenType, expectedDesc string) (Token, error) {
	cur := p.current()
	if cur.Type != tt {
		return Token{}, fmt.Errorf("%s: line %d, column %d: expected %s, found %q",
			ErrCodeZPARQLSyntaxError, cur.Line, cur.Column, expectedDesc, cur.Value)
	}
	return p.advance(), nil
}

// Parse parses the entire ZPARQL query.
func (p *Parser) Parse() (*QueryAST, error) {
	var ast *QueryAST
	var err error
	if p.current().Type == TokenUnwind {
		ast, err = p.parseUnwindQuery()
	} else {
		ast, err = p.parseMatchQuery()
	}
	if err != nil {
		return nil, err
	}
	if err := p.parseOptionalUnion(ast); err != nil {
		return nil, err
	}

	// Optional trailing semicolon
	if p.current().Type == TokenSemicolon {
		p.advance()
	}

	// Reject any unexpected trailing tokens (e.g. GARBAGE, misplaced WHERE/ORDER BY/MATCH)
	if p.current().Type != TokenEOF {
		return nil, fmt.Errorf("%s: line %d, column %d: unexpected trailing token %q",
			ErrCodeZPARQLSyntaxError, p.current().Line, p.current().Column, p.current().Value)
	}

	return ast, nil
}

func (p *Parser) parseUnwindClause() (*UnwindClause, error) {
	p.advance() // consume UNWIND
	listVal, err := p.parseLiteralValue()
	if err != nil {
		return nil, err
	}
	list, ok := listVal.([]any)
	if !ok {
		cur := p.current()
		return nil, fmt.Errorf("%s: line %d, column %d: UNWIND requires a list literal",
			ErrCodeZPARQLSyntaxError, cur.Line, cur.Column)
	}
	if len(list) == 0 {
		cur := p.current()
		return nil, fmt.Errorf("%s: line %d, column %d: UNWIND requires a non-empty list literal",
			ErrCodeZPARQLSyntaxError, cur.Line, cur.Column)
	}
	if _, err := p.expect(TokenAs, "AS after UNWIND list"); err != nil {
		return nil, err
	}
	varTok, err := p.expect(TokenIdent, "variable name after AS")
	if err != nil {
		return nil, err
	}
	p.boundVars[varTok.Value] = true
	return &UnwindClause{
		List:     list,
		Variable: varTok.Value,
	}, nil
}

func (p *Parser) parseUnwindQuery() (*QueryAST, error) {
	p.boundVars = make(map[string]bool)
	clause, err := p.parseUnwindClause()
	if err != nil {
		return nil, err
	}

	ast := &QueryAST{
		Version:  "1.0.0",
		Type:     "ZPARQLQuery",
		Unwind:   clause,
		Patterns: make([]PathPattern, 0),
		Returns:  make([]ProjectionItem, 0),
	}

	if p.current().Type == TokenMatch {
		matchAST, err := p.parseMatchQuery()
		if err != nil {
			return nil, err
		}
		if matchAST.Unwind != nil {
			cur := p.current()
			return nil, fmt.Errorf("%s: line %d, column %d: UNWIND then MATCH then UNWIND is out of scope",
				ErrCodeZPARQLSyntaxError, cur.Line, cur.Column)
		}
		matchAST.Unwind = clause
		return matchAST, nil
	}

	if p.current().Type != TokenReturn {
		return nil, fmt.Errorf("%s: line %d, column %d: expected RETURN clause, found %q",
			ErrCodeZPARQLSyntaxError, p.current().Line, p.current().Column, p.current().Value)
	}
	if err := p.parseReturnClause(ast); err != nil {
		return nil, err
	}
	return ast, nil
}

func (p *Parser) parseOptionalUnion(ast *QueryAST) error {
	for p.current().Type == TokenUnion {
		p.advance()
		if strings.EqualFold(p.current().Value, "ALL") {
			cur := p.current()
			return fmt.Errorf("%s: line %d, column %d: UNION ALL is out of scope",
				ErrCodeZPARQLSyntaxError, cur.Line, cur.Column)
		}
		p.boundVars = make(map[string]bool)
		arm, err := p.parseMatchQuery()
		if err != nil {
			return err
		}
		ast.Union = append(ast.Union, arm)
	}
	return nil
}

func (p *Parser) parseMatchQuery() (*QueryAST, error) {
	preserved := p.boundVars
	p.boundVars = make(map[string]bool)
	for name, bound := range preserved {
		p.boundVars[name] = bound
	}
	if p.current().Type != TokenMatch {
		return nil, fmt.Errorf("%s: line %d, column %d: query must start with MATCH, found %q",
			ErrCodeZPARQLSyntaxError, p.current().Line, p.current().Column, p.current().Value)
	}
	p.advance() // consume MATCH

	ast := &QueryAST{
		Version:  "1.0.0",
		Type:     "ZPARQLQuery",
		Patterns: make([]PathPattern, 0),
		Returns:  make([]ProjectionItem, 0),
	}

	// Parse one or more path patterns separated by comma
	for {
		pattern, err := p.parsePathPattern()
		if err != nil {
			return nil, err
		}
		ast.Patterns = append(ast.Patterns, pattern)

		if p.current().Type == TokenComma {
			p.advance()
			continue
		}
		break
	}

	if err := p.parseOptionalWhere(ast); err != nil {
		return nil, err
	}

	if err := p.parseOptionalMatchClauses(ast); err != nil {
		return nil, err
	}

	if ast.Where == nil {
		if err := p.parseOptionalWhere(ast); err != nil {
			return nil, err
		}
	} else if p.current().Type == TokenWhere {
		cur := p.current()
		return nil, fmt.Errorf("%s: line %d, column %d: duplicate WHERE clause",
			ErrCodeZPARQLSyntaxError, cur.Line, cur.Column)
	}

	if err := p.parseOptionalWith(ast); err != nil {
		return nil, err
	}

	if p.current().Type == TokenUnwind {
		clause, err := p.parseUnwindClause()
		if err != nil {
			return nil, err
		}
		ast.Unwind = clause
	}

	if err := p.parseReturnClause(ast); err != nil {
		return nil, err
	}

	return ast, nil
}

func (p *Parser) parseReturnClause(ast *QueryAST) error {
	if p.current().Type != TokenReturn {
		return fmt.Errorf("%s: line %d, column %d: expected RETURN clause, found %q",
			ErrCodeZPARQLSyntaxError, p.current().Line, p.current().Column, p.current().Value)
	}
	p.advance()

	distinctAll := false
	if p.current().Type == TokenDistinct {
		distinctAll = true
		p.advance()
	}

	for {
		proj, err := p.parseProjectionItem()
		if err != nil {
			return err
		}
		if distinctAll {
			proj.Distinct = true
		}
		ast.Returns = append(ast.Returns, proj)

		if p.current().Type == TokenComma {
			p.advance()
			continue
		}
		break
	}

	if p.current().Type == TokenOrderBy {
		p.advance()
		if strings.ToUpper(p.current().Value) == "BY" {
			p.advance()
		}
		for {
			orderItem, err := p.parseOrderByItem()
			if err != nil {
				return err
			}
			ast.OrderBy = append(ast.OrderBy, orderItem)
			if p.current().Type == TokenComma {
				p.advance()
				continue
			}
			break
		}
	}

	if err := p.parseOptionalLimit(ast); err != nil {
		return err
	}

	if err := p.parseOptionalOffset(ast); err != nil {
		return err
	}

	if ast.Limit == 0 {
		if err := p.parseOptionalLimit(ast); err != nil {
			return err
		}
	}

	return p.validateBoundProjections(ast)
}

func (p *Parser) parseOptionalWhere(ast *QueryAST) error {
	if p.current().Type != TokenWhere {
		return nil
	}
	p.advance()
	whereExpr, err := p.parseBooleanExpr()
	if err != nil {
		return err
	}
	ast.Where = whereExpr
	return nil
}

func (p *Parser) parseOptionalMatchClauses(ast *QueryAST) error {
	for p.current().Type == TokenOptional {
		p.advance()
		if _, err := p.expect(TokenMatch, "MATCH after OPTIONAL"); err != nil {
			return err
		}
		for {
			pattern, err := p.parsePathPattern()
			if err != nil {
				return err
			}
			ast.OptionalPatterns = append(ast.OptionalPatterns, pattern)
			if p.current().Type == TokenComma {
				p.advance()
				continue
			}
			break
		}
	}
	return nil
}

func (p *Parser) parseOptionalWith(ast *QueryAST) error {
	if p.current().Type != TokenWith {
		return nil
	}
	p.advance()
	items, err := p.parseProjectionList()
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.Variable != "" && !p.boundVars[item.Variable] {
			return fmt.Errorf("%s: variable %q in WITH was never bound in MATCH",
				ErrCodeZPARQLUndefinedProjection, item.Variable)
		}
	}
	ast.With = items
	p.boundVars = reboundWithVars(items)
	return nil
}

func reboundWithVars(items []ProjectionItem) map[string]bool {
	bound := make(map[string]bool, len(items))
	for _, item := range items {
		name := item.Variable
		if item.Alias != "" {
			name = item.Alias
		}
		if name != "" {
			bound[name] = true
		}
	}
	return bound
}

func (p *Parser) parseProjectionList() ([]ProjectionItem, error) {
	items := make([]ProjectionItem, 0)
	for {
		proj, err := p.parseProjectionItem()
		if err != nil {
			return nil, err
		}
		items = append(items, proj)
		if p.current().Type == TokenComma {
			p.advance()
			continue
		}
		break
	}
	return items, nil
}

func (p *Parser) validateBoundProjections(ast *QueryAST) error {
	for _, ret := range ast.Returns {
		if ret.Case != nil {
			if err := p.validateCaseBound(ret.Case); err != nil {
				return err
			}
			continue
		}
		if ret.Coalesce != nil {
			if err := p.validateCoalesceBound(ret.Coalesce); err != nil {
				return err
			}
			continue
		}
		checkVar := ret.Variable
		if checkVar != "" && !p.boundVars[checkVar] {
			return fmt.Errorf("%s: variable %q in RETURN was never bound in MATCH",
				ErrCodeZPARQLUndefinedProjection, checkVar)
		}
	}
	return nil
}

func (p *Parser) validateCaseBound(c *CaseExpr) error {
	if c == nil || c.When == nil {
		return nil
	}
	return p.validateExprBound(c.When)
}

func (p *Parser) validateExprBound(expr Expr) error {
	switch x := expr.(type) {
	case ComparisonExpr:
		if x.Property.Variable != "" && !p.boundVars[x.Property.Variable] {
			return fmt.Errorf("%s: variable %q in RETURN was never bound in MATCH",
				ErrCodeZPARQLUndefinedProjection, x.Property.Variable)
		}
	case LogicalExpr:
		if err := p.validateExprBound(x.Left); err != nil {
			return err
		}
		return p.validateExprBound(x.Right)
	case NotExpr:
		return p.validateExprBound(x.Inner)
	}
	return nil
}

func (p *Parser) parseOptionalLimit(ast *QueryAST) error {
	if p.current().Type != TokenLimit {
		return nil
	}
	p.advance()
	numTok, err := p.expect(TokenNumber, "integer limit")
	if err != nil {
		return err
	}
	lim, convErr := strconv.Atoi(numTok.Value)
	if convErr != nil || lim <= 0 {
		return fmt.Errorf("%s: line %d, column %d: LIMIT must be a positive integer (>= 1), found %q",
			ErrCodeZPARQLSyntaxError, numTok.Line, numTok.Column, numTok.Value)
	}
	ast.Limit = lim
	return nil
}

func (p *Parser) parseOptionalOffset(ast *QueryAST) error {
	clause := p.current()
	if clause.Type != TokenOffset && clause.Type != TokenSkip {
		return nil
	}
	p.advance()
	offTok, err := p.expect(TokenNumber, "integer offset")
	if err != nil {
		return err
	}
	off, convErr := strconv.Atoi(offTok.Value)
	if convErr != nil || off < 0 {
		keyword := "OFFSET"
		if clause.Type == TokenSkip {
			keyword = "SKIP"
		}
		return fmt.Errorf("%s: line %d, column %d: %s must be a non-negative integer (>= 0), found %q",
			ErrCodeZPARQLSyntaxError, offTok.Line, offTok.Column, keyword, offTok.Value)
	}
	ast.Offset = off
	return nil
}

func (p *Parser) parsePathPattern() (PathPattern, error) {
	pattern := PathPattern{
		Nodes: make([]NodePattern, 0),
		Edges: make([]EdgePattern, 0),
	}

	// Start with node
	node, err := p.parseNodePattern()
	if err != nil {
		return pattern, err
	}
	pattern.Nodes = append(pattern.Nodes, node)

	// Chain edge and node
	for {
		if p.isEdgeStart() {
			edge, err := p.parseEdgePattern()
			if err != nil {
				return pattern, err
			}
			pattern.Edges = append(pattern.Edges, edge)

			nextNode, err := p.parseNodePattern()
			if err != nil {
				return pattern, err
			}
			pattern.Nodes = append(pattern.Nodes, nextNode)
		} else {
			break
		}
	}

	return pattern, nil
}

func (p *Parser) parseNodePattern() (NodePattern, error) {
	node := NodePattern{
		Filters: make(map[string]any),
	}

	_, err := p.expect(TokenLParen, "'(' at start of node pattern")
	if err != nil {
		return node, err
	}

	// Variable name if present
	if p.current().Type == TokenIdent {
		node.Variable = p.current().Value
		p.boundVars[node.Variable] = true
		p.advance()
	}

	// Kind name if present :kind
	if p.current().Type == TokenColon {
		p.advance()
		kindTok, err := p.expect(TokenIdent, "kind name after ':'")
		if err != nil {
			return node, err
		}
		node.Kind = kindTok.Value
	}

	// Property filters { key: val, ... }
	if p.current().Type == TokenLBrace {
		p.advance()
		for {
			if p.current().Type == TokenRBrace {
				p.advance()
				break
			}
			keyTok := p.advance()
			if keyTok.Type != TokenIdent && keyTok.Type != TokenString {
				return node, fmt.Errorf("%s: line %d, column %d: expected property key identifier, got %q",
					ErrCodeZPARQLSyntaxError, keyTok.Line, keyTok.Column, keyTok.Value)
			}
			_, err := p.expect(TokenColon, "':' after property key")
			if err != nil {
				return node, err
			}
			val, err := p.parseLiteralValue()
			if err != nil {
				return node, err
			}
			node.Filters[keyTok.Value] = val

			if p.current().Type == TokenComma {
				p.advance()
				continue
			}
			if p.current().Type == TokenRBrace {
				p.advance()
				break
			}
			return node, fmt.Errorf("%s: line %d, column %d: expected ',' or '}', got %q",
				ErrCodeZPARQLSyntaxError, p.current().Line, p.current().Column, p.current().Value)
		}
	}

	_, err = p.expect(TokenRParen, "')' at end of node pattern")
	if err != nil {
		return node, err
	}

	return node, nil
}

func (p *Parser) isEdgeStart() bool {
	cur := p.current().Type
	return cur == TokenMinus || cur == TokenArrowL
}

func (p *Parser) parseEdgePattern() (EdgePattern, error) {
	edge := EdgePattern{
		MinDepth: 1,
		MaxDepth: 1,
	}

	cur := p.current()
	if cur.Type == TokenArrowL { // <-[...]
		p.advance() // consume <-
		_, err := p.expect(TokenLBracket, "'[' after '<-'")
		if err != nil {
			return edge, err
		}
		if err := p.parseEdgeSpec(&edge); err != nil {
			return edge, err
		}
		_, err = p.expect(TokenRBracket, "']' to close edge pattern")
		if err != nil {
			return edge, err
		}
		_, err = p.expect(TokenMinus, "'-' after ']' in incoming edge")
		if err != nil {
			return edge, err
		}
		edge.Direction = DirectionIncoming
		return edge, nil
	}

	if cur.Type == TokenMinus {
		p.advance() // consume -
		_, err := p.expect(TokenLBracket, "'[' after '-' in edge pattern")
		if err != nil {
			return edge, err
		}
		if err := p.parseEdgeSpec(&edge); err != nil {
			return edge, err
		}
		_, err = p.expect(TokenRBracket, "']' to close edge pattern")
		if err != nil {
			return edge, err
		}

		if p.current().Type == TokenArrowR {
			p.advance() // consume ->
			edge.Direction = DirectionOutgoing
		} else if p.current().Type == TokenMinus {
			p.advance() // consume -
			edge.Direction = DirectionUndirected
		} else {
			return edge, fmt.Errorf("%s: line %d, column %d: expected '->' or '-' after ']', got %q",
				ErrCodeZPARQLSyntaxError, p.current().Line, p.current().Column, p.current().Value)
		}
		return edge, nil
	}

	return edge, fmt.Errorf("%s: line %d, column %d: unexpected edge start token %q",
		ErrCodeZPARQLSyntaxError, cur.Line, cur.Column, cur.Value)
}

func (p *Parser) parseEdgeSpec(edge *EdgePattern) error {
	// [var:edge_type*min..max]
	if p.current().Type == TokenIdent {
		edge.Variable = p.current().Value
		p.boundVars[edge.Variable] = true
		p.advance()
	}

	if p.current().Type == TokenColon {
		p.advance()
		typeTok, err := p.expect(TokenIdent, "edge type after ':'")
		if err != nil {
			return err
		}
		edge.EdgeType = typeTok.Value
	}

	// Quantifier: * or *1..3 or *..3 or *1..
	if p.current().Type == TokenStar {
		p.advance() // consume *
		minD := 1
		maxD := 16

		if p.current().Type == TokenNumber {
			minD, _ = strconv.Atoi(p.current().Value)
			maxD = minD
			p.advance()
		}

		if p.current().Type == TokenDotDot {
			p.advance() // consume ..
			if p.current().Type == TokenNumber {
				maxD, _ = strconv.Atoi(p.current().Value)
				p.advance()
			} else {
				maxD = 16
			}
		}

		if maxD < minD {
			return fmt.Errorf("%s: max depth (%d) cannot be less than min depth (%d)",
				ErrCodeZPARQLInvalidDepthRange, maxD, minD)
		}

		edge.MinDepth = minD
		edge.MaxDepth = maxD
	}

	return nil
}

func (p *Parser) parseBooleanExpr() (Expr, error) {
	left, err := p.parsePredicate()
	if err != nil {
		return nil, err
	}

	for p.current().Type == TokenAnd || p.current().Type == TokenOr || p.current().Type == TokenXor {
		op := strings.ToUpper(p.current().Value)
		p.advance()
		right, err := p.parsePredicate()
		if err != nil {
			return nil, err
		}
		left = LogicalExpr{
			Op:    op,
			Left:  left,
			Right: right,
		}
	}

	return left, nil
}

func (p *Parser) parsePredicate() (Expr, error) {
	if p.current().Type == TokenNot {
		p.advance()
		inner, err := p.parsePredicate()
		if err != nil {
			return nil, err
		}
		return NotExpr{Inner: inner}, nil
	}

	if p.current().Type == TokenLParen {
		p.advance()
		expr, err := p.parseBooleanExpr()
		if err != nil {
			return nil, err
		}
		_, err = p.expect(TokenRParen, "')' to close boolean expression")
		if err != nil {
			return nil, err
		}
		return expr, nil
	}

	if p.current().Type == TokenExists {
		p.advance()
		_, err := p.expect(TokenLParen, "'(' after EXISTS")
		if err != nil {
			return nil, err
		}
		pattern, err := p.parsePathPattern()
		if err != nil {
			return nil, err
		}
		_, err = p.expect(TokenRParen, "')' to close EXISTS")
		if err != nil {
			return nil, err
		}
		return ExistsExpr{Pattern: pattern}, nil
	}

	// Comparison expression: prop comparison_op literal
	prop, err := p.parsePropertyRef()
	if err != nil {
		return nil, err
	}

	if p.isNullPredicateStart() {
		return p.parseIsNullExpr(prop)
	}

	opTok := p.current()
	op, err := p.parseComparisonOp(opTok)
	if err != nil {
		return nil, err
	}

	val, err := p.parseLiteralValue()
	if err != nil {
		return nil, err
	}
	if requiresStringOperand(op) {
		if _, ok := val.(string); !ok {
			return nil, fmt.Errorf("%s: line %d, column %d: %s requires a string operand, got %T",
				ErrCodeZPARQLSyntaxError, opTok.Line, opTok.Column, op, val)
		}
	}

	return ComparisonExpr{
		Property: prop,
		Op:       op,
		Value:    val,
	}, nil
}

func (p *Parser) isNullPredicateStart() bool {
	tok := p.current()
	return tok.Type == TokenIdent && strings.EqualFold(tok.Value, keywordIs)
}

func (p *Parser) parseIsNullExpr(prop PropertyRef) (Expr, error) {
	p.advance()
	negated := false
	if p.current().Type == TokenNot {
		p.advance()
		negated = true
	}
	if p.current().Type == TokenNull {
		p.advance()
		op := OpIsNull
		if negated {
			op = OpIsNotNull
		}
		return ComparisonExpr{Property: prop, Op: op, Value: nil}, nil
	}
	if p.current().Type == TokenIdent && strings.EqualFold(p.current().Value, keywordEmpty) {
		if negated {
			return nil, fmt.Errorf("%s: line %d, column %d: expected NULL after IS NOT, found %q",
				ErrCodeZPARQLSyntaxError, p.current().Line, p.current().Column, p.current().Value)
		}
		p.advance()
		return ComparisonExpr{Property: prop, Op: OpIsEmpty, Value: nil}, nil
	}
	return nil, fmt.Errorf("%s: line %d, column %d: expected NULL or EMPTY after IS, found %q",
		ErrCodeZPARQLSyntaxError, p.current().Line, p.current().Column, p.current().Value)
}

func (p *Parser) parseComparisonOp(opTok Token) (ComparisonOp, error) {
	if withOp, handled, err := p.parseOptionalWithPredicate(opTok); handled || err != nil {
		return withOp, err
	}
	var op ComparisonOp
	switch opTok.Type {
	case TokenEq:
		op = OpEq
	case TokenNotEq:
		op = OpNotEq
	case TokenLt:
		op = OpLt
	case TokenLte:
		op = OpLte
	case TokenGt:
		op = OpGt
	case TokenGte:
		op = OpGte
	case TokenContains:
		op = OpContains
	case TokenIn:
		op = OpIn
	case TokenRegex:
		op = OpRegex
	default:
		return "", fmt.Errorf("%s: line %d, column %d: expected comparison operator, got %q",
			ErrCodeZPARQLSyntaxError, opTok.Line, opTok.Column, opTok.Value)
	}
	p.advance()
	return op, nil
}

func (p *Parser) parseOptionalWithPredicate(opTok Token) (ComparisonOp, bool, error) {
	if opTok.Type != TokenIdent {
		return "", false, nil
	}
	if strings.EqualFold(opTok.Value, keywordStarts) {
		op, err := p.parseWithPredicate(keywordStarts, OpStartsWith)
		return op, true, err
	}
	if strings.EqualFold(opTok.Value, keywordEnds) {
		op, err := p.parseWithPredicate(keywordEnds, OpEndsWith)
		return op, true, err
	}
	return "", false, nil
}

func (p *Parser) parseWithPredicate(keyword string, op ComparisonOp) (ComparisonOp, error) {
	p.advance()
	withTok := p.current()
	if withTok.Type != TokenWith {
		return "", fmt.Errorf("%s: line %d, column %d: expected %s after %s, got %q",
			ErrCodeZPARQLSyntaxError, withTok.Line, withTok.Column, keywordWith, keyword, withTok.Value)
	}
	p.advance()
	return op, nil
}

func requiresStringOperand(op ComparisonOp) bool {
	return op == OpContains || op == OpStartsWith || op == OpEndsWith || op == OpRegex
}

func (p *Parser) parsePropertyRef() (PropertyRef, error) {
	varTok, err := p.expect(TokenIdent, "variable name in property reference")
	if err != nil {
		return PropertyRef{}, err
	}
	_, err = p.expect(TokenDot, "'.' after variable name")
	if err != nil {
		return PropertyRef{}, err
	}
	fieldTok, err := p.expect(TokenIdent, "field name after '.'")
	if err != nil {
		return PropertyRef{}, err
	}

	return PropertyRef{
		Variable: varTok.Value,
		Field:    fieldTok.Value,
	}, nil
}

func (p *Parser) parseLiteralValue() (any, error) {
	tok := p.current()
	switch tok.Type {
	case TokenString:
		p.advance()
		return tok.Value, nil
	case TokenNumber:
		p.advance()
		if strings.Contains(tok.Value, ".") {
			return strconv.ParseFloat(tok.Value, 64)
		}
		return strconv.Atoi(tok.Value)
	case TokenBool:
		p.advance()
		return strings.EqualFold(tok.Value, "true"), nil
	case TokenNull:
		p.advance()
		return nil, nil
	case TokenLBracket: // list literal e.g. ["a", "b"]
		p.advance()
		items := make([]any, 0)
		for {
			if p.current().Type == TokenRBracket {
				p.advance()
				break
			}
			item, err := p.parseLiteralValue()
			if err != nil {
				return nil, err
			}
			items = append(items, item)
			if p.current().Type == TokenComma {
				p.advance()
				continue
			}
			if p.current().Type == TokenRBracket {
				p.advance()
				break
			}
			return nil, fmt.Errorf("%s: line %d, column %d: expected ',' or ']', got %q",
				ErrCodeZPARQLSyntaxError, p.current().Line, p.current().Column, p.current().Value)
		}
		return items, nil
	default:
		return nil, fmt.Errorf("%s: line %d, column %d: expected literal value, got %q",
			ErrCodeZPARQLSyntaxError, tok.Line, tok.Column, tok.Value)
	}
}

func (p *Parser) parseProjectionItem() (ProjectionItem, error) {
	item := ProjectionItem{}

	if p.current().Type == TokenCase {
		caseExpr, err := p.parseCaseExpr()
		if err != nil {
			return item, err
		}
		item.Case = caseExpr
		item.Expression = keywordCase
		if p.current().Type == TokenAs {
			p.advance()
			aliasTok, err := p.expect(TokenIdent, "alias name after AS")
			if err != nil {
				return item, err
			}
			item.Alias = aliasTok.Value
		}
		return item, nil
	}

	if p.current().Type == TokenCoalesce {
		coalesceExpr, err := p.parseCoalesceExpr()
		if err != nil {
			return item, err
		}
		item.Coalesce = coalesceExpr
		item.Expression = keywordCoalesce
		if p.current().Type == TokenAs {
			p.advance()
			aliasTok, err := p.expect(TokenIdent, "alias name after AS")
			if err != nil {
				return item, err
			}
			item.Alias = aliasTok.Value
		}
		return item, nil
	}

	// Check if aggregate function
	cur := p.current()
	if cur.Type == TokenCount || cur.Type == TokenCollect || cur.Type == TokenMin || cur.Type == TokenMax {
		item.Aggregate = strings.ToUpper(cur.Value)
		p.advance()
		_, err := p.expect(TokenLParen, "'(' after aggregate function")
		if err != nil {
			return item, err
		}

		if p.current().Type == TokenStar {
			item.Expression = "*"
			p.advance()
		} else if p.peek().Type == TokenDot {
			prop, err := p.parsePropertyRef()
			if err != nil {
				return item, err
			}
			item.Variable = prop.Variable
			item.Property = prop.Field
			item.Expression = fmt.Sprintf("%s.%s", prop.Variable, prop.Field)
		} else if p.current().Type == TokenIdent {
			item.Variable = p.current().Value
			item.Expression = item.Variable
			p.advance()
		}

		_, err = p.expect(TokenRParen, "')' to close aggregate function")
		if err != nil {
			return item, err
		}
	} else if p.peek().Type == TokenDot {
		// Property reference
		prop, err := p.parsePropertyRef()
		if err != nil {
			return item, err
		}
		item.Variable = prop.Variable
		item.Property = prop.Field
		item.Expression = fmt.Sprintf("%s.%s", prop.Variable, prop.Field)
	} else if cur.Type == TokenIdent {
		item.Variable = cur.Value
		item.Expression = cur.Value
		p.advance()
	} else {
		return item, fmt.Errorf("%s: line %d, column %d: invalid projection expression %q",
			ErrCodeZPARQLSyntaxError, cur.Line, cur.Column, cur.Value)
	}

	// Optional AS alias
	if p.current().Type == TokenAs {
		p.advance()
		aliasTok, err := p.expect(TokenIdent, "alias name after AS")
		if err != nil {
			return item, err
		}
		item.Alias = aliasTok.Value
	}

	return item, nil
}

func (p *Parser) parseCaseExpr() (*CaseExpr, error) {
	if _, err := p.expect(TokenCase, keywordCase); err != nil {
		return nil, err
	}
	if _, err := p.expect(TokenWhen, keywordWhen+" after "+keywordCase); err != nil {
		return nil, err
	}
	when, err := p.parseBooleanExpr()
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(TokenThen, keywordThen+" after "+keywordWhen); err != nil {
		return nil, err
	}
	thenVal, err := p.parseLiteralValue()
	if err != nil {
		return nil, err
	}
	var elseVal any
	if p.current().Type == TokenElse {
		p.advance()
		elseVal, err = p.parseLiteralValue()
		if err != nil {
			return nil, err
		}
	}
	if _, err := p.expect(TokenEnd, keywordEnd+" to close "+keywordCase); err != nil {
		return nil, err
	}
	return &CaseExpr{When: when, Then: thenVal, Else: elseVal}, nil
}

func (p *Parser) parseCoalesceExpr() (*CoalesceExpr, error) {
	if _, err := p.expect(TokenCoalesce, keywordCoalesce); err != nil {
		return nil, err
	}
	if _, err := p.expect(TokenLParen, "'(' after "+keywordCoalesce); err != nil {
		return nil, err
	}
	if p.current().Type == TokenRParen {
		cur := p.current()
		return nil, fmt.Errorf("%s: line %d, column %d: %s requires at least one argument",
			ErrCodeZPARQLSyntaxError, cur.Line, cur.Column, keywordCoalesce)
	}
	args := make([]CoalesceArg, 0)
	for {
		arg, err := p.parseCoalesceArg()
		if err != nil {
			return nil, err
		}
		args = append(args, arg)
		if p.current().Type == TokenComma {
			p.advance()
			continue
		}
		break
	}
	if _, err := p.expect(TokenRParen, "')' to close "+keywordCoalesce); err != nil {
		return nil, err
	}
	return &CoalesceExpr{Args: args}, nil
}

func (p *Parser) parseCoalesceArg() (CoalesceArg, error) {
	cur := p.current()
	if cur.Type == TokenCoalesce || cur.Type == TokenCase || cur.Type == TokenCount ||
		cur.Type == TokenCollect || cur.Type == TokenMin || cur.Type == TokenMax {
		return CoalesceArg{}, fmt.Errorf("%s: line %d, column %d: nested functions are out of scope",
			ErrCodeZPARQLSyntaxError, cur.Line, cur.Column)
	}
	if p.peek().Type == TokenLParen {
		return CoalesceArg{}, fmt.Errorf("%s: line %d, column %d: nested functions are out of scope",
			ErrCodeZPARQLSyntaxError, cur.Line, cur.Column)
	}
	switch cur.Type {
	case TokenString, TokenNumber, TokenBool, TokenNull:
		lit, err := p.parseLiteralValue()
		if err != nil {
			return CoalesceArg{}, err
		}
		return CoalesceArg{Literal: lit, IsLiteral: true}, nil
	}
	if p.peek().Type == TokenDot {
		prop, err := p.parsePropertyRef()
		if err != nil {
			return CoalesceArg{}, err
		}
		return CoalesceArg{Variable: prop.Variable, Property: prop.Field}, nil
	}
	if cur.Type == TokenIdent {
		p.advance()
		return CoalesceArg{Variable: cur.Value}, nil
	}
	return CoalesceArg{}, fmt.Errorf("%s: line %d, column %d: invalid %s argument %q",
		ErrCodeZPARQLSyntaxError, cur.Line, cur.Column, keywordCoalesce, cur.Value)
}

func (p *Parser) validateCoalesceBound(c *CoalesceExpr) error {
	if c == nil {
		return nil
	}
	for _, arg := range c.Args {
		if arg.IsLiteral || arg.Variable == "" {
			continue
		}
		if !p.boundVars[arg.Variable] {
			return fmt.Errorf("%s: variable %q in RETURN was never bound in MATCH",
				ErrCodeZPARQLUndefinedProjection, arg.Variable)
		}
	}
	return nil
}

func (p *Parser) parseOrderByItem() (OrderByItem, error) {
	item := OrderByItem{Direction: "ASC"}

	if p.peek().Type == TokenDot {
		prop, err := p.parsePropertyRef()
		if err != nil {
			return item, err
		}
		item.Property = fmt.Sprintf("%s.%s", prop.Variable, prop.Field)
	} else if p.current().Type == TokenIdent {
		item.Property = p.current().Value
		p.advance()
	}

	if p.current().Type == TokenAsc {
		item.Direction = "ASC"
		p.advance()
	} else if p.current().Type == TokenDesc {
		item.Direction = "DESC"
		p.advance()
	}

	return item, nil
}

// ParseZPARQL parses a raw ZPARQL query string into QueryAST.
func ParseZPARQL(query string) (*QueryAST, error) {
	p, err := NewParser(query)
	if err != nil {
		return nil, err
	}
	return p.Parse()
}
