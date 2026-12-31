package mutation

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/zqk-os/zqk/pkg/strutil"
)

const maxZQLNestingDepth = 64

// Standard error codes conforming to SPEC-ZQL-DECLARATIVE-MUTATION-GRAMMAR.
const (
	ErrCodeZQLSyntaxError        = "ERR_ZQL_SYNTAX_ERROR"
	ErrCodeZQLUnboundVariable    = "ERR_ZQL_UNBOUND_VARIABLE"
	ErrCodeZQLCircularDependency = "ERR_ZQL_CIRCULAR_DEPENDENCY"
	ErrCodeZQLInvalidKind        = "ERR_ZQL_INVALID_KIND"
	ErrCodeZQLUnresolvedPath     = "ERR_ZQL_UNRESOLVED_PATH"
)

// ZQLTokenType represents lexical token categories.
type ZQLTokenType int

const (
	ZQLTokenEOF ZQLTokenType = iota
	ZQLTokenIdent
	ZQLTokenVariable // $ident
	ZQLTokenString
	ZQLTokenNumber
	ZQLTokenBool
	ZQLTokenNull
	ZQLTokenEqual     // =
	ZQLTokenColon     // :
	ZQLTokenComma     // ,
	ZQLTokenDot       // .
	ZQLTokenSemicolon // ;
	ZQLTokenLBrace    // {
	ZQLTokenRBrace    // }
	ZQLTokenLBracket  // [
	ZQLTokenRBracket  // ]
	ZQLTokenStar      // *

	// Keywords
	ZQLTokenBegin
	ZQLTokenTransaction
	ZQLTokenIsolation
	ZQLTokenLevel
	ZQLTokenCommit
	ZQLTokenRollback
	ZQLTokenLet
	ZQLTokenUpsert
	ZQLTokenID
	ZQLTokenWith
	ZQLTokenReturning
	ZQLTokenDelete
	ZQLTokenCascade
	ZQLTokenRestrict
	ZQLTokenAs
	ZQLTokenAppend
	ZQLTokenRemove
	ZQLTokenMatch
	ZQLTokenMatchClause
	ZQLTokenSet
	ZQLTokenPromote
	ZQLTokenTo
)

// ZQLToken is a lexical token with source position.
type ZQLToken struct {
	Type   ZQLTokenType
	Value  string
	Line   int
	Column int
}

// ZQLLexer scans ZQL source text into tokens.
type ZQLLexer struct {
	input       []rune
	pos         int
	line        int
	col         int
	atStmtStart bool
}

// NewZQLLexer creates a new lexer.
func NewZQLLexer(input string) *ZQLLexer {
	return &ZQLLexer{
		input:       []rune(input),
		pos:         0,
		line:        1,
		col:         1,
		atStmtStart: true,
	}
}

func (l *ZQLLexer) current() rune {
	if l.pos >= len(l.input) {
		return 0
	}
	return l.input[l.pos]
}

func (l *ZQLLexer) peek(n int) rune {
	if l.pos+n >= len(l.input) {
		return 0
	}
	return l.input[l.pos+n]
}

func (l *ZQLLexer) advance() rune {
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

func (l *ZQLLexer) lineCol() (int, int) {
	return l.line, l.col
}

func (l *ZQLLexer) skipWhitespaceAndComments() {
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
		// Multi-line comment /* ... */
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

// NextToken scans the next ZQL token.
func (l *ZQLLexer) NextToken() (ZQLToken, error) {
	tok, err := l.nextTokenInternal()
	if err != nil {
		return tok, err
	}
	if tok.Type == ZQLTokenSemicolon {
		l.atStmtStart = true
	} else if tok.Type != ZQLTokenEOF {
		l.atStmtStart = false
	}
	return tok, nil
}

func (l *ZQLLexer) nextTokenInternal() (ZQLToken, error) {
	l.skipWhitespaceAndComments()

	if l.pos >= len(l.input) {
		return ZQLToken{Type: ZQLTokenEOF, Line: l.line, Column: l.col}, nil
	}

	startLine, startCol := l.lineCol()
	ch := l.current()

	// Variable identifier $var
	if ch == '$' {
		l.advance() // consume $
		var sb strings.Builder
		for l.pos < len(l.input) {
			c := l.current()
			if unicode.IsLetter(c) || unicode.IsDigit(c) || c == '_' || c == '-' {
				sb.WriteRune(l.advance())
			} else {
				break
			}
		}
		if sb.Len() == 0 {
			return ZQLToken{}, fmt.Errorf("%s: line %d, column %d: expected variable identifier after '$'",
				ErrCodeZQLSyntaxError, startLine, startCol)
		}
		return ZQLToken{Type: ZQLTokenVariable, Value: sb.String(), Line: startLine, Column: startCol}, nil
	}

	// Punctuation
	switch ch {
	case '=':
		l.advance()
		return ZQLToken{Type: ZQLTokenEqual, Value: "=", Line: startLine, Column: startCol}, nil
	case ':':
		l.advance()
		return ZQLToken{Type: ZQLTokenColon, Value: ":", Line: startLine, Column: startCol}, nil
	case ',':
		l.advance()
		return ZQLToken{Type: ZQLTokenComma, Value: ",", Line: startLine, Column: startCol}, nil
	case '.':
		l.advance()
		return ZQLToken{Type: ZQLTokenDot, Value: ".", Line: startLine, Column: startCol}, nil
	case ';':
		l.advance()
		return ZQLToken{Type: ZQLTokenSemicolon, Value: ";", Line: startLine, Column: startCol}, nil
	case '{':
		l.advance()
		return ZQLToken{Type: ZQLTokenLBrace, Value: "{", Line: startLine, Column: startCol}, nil
	case '}':
		l.advance()
		return ZQLToken{Type: ZQLTokenRBrace, Value: "}", Line: startLine, Column: startCol}, nil
	case '[':
		l.advance()
		return ZQLToken{Type: ZQLTokenLBracket, Value: "[", Line: startLine, Column: startCol}, nil
	case ']':
		l.advance()
		return ZQLToken{Type: ZQLTokenRBracket, Value: "]", Line: startLine, Column: startCol}, nil
	case '*':
		l.advance()
		return ZQLToken{Type: ZQLTokenStar, Value: "*", Line: startLine, Column: startCol}, nil
	case '"', '\'':
		return l.scanString(ch)
	}

	// Numbers
	if unicode.IsDigit(ch) || (ch == '-' && unicode.IsDigit(l.peek(1))) {
		return l.scanNumber()
	}

	// Identifiers and Keywords
	if unicode.IsLetter(ch) || ch == '_' {
		return l.scanIdent()
	}

	l.advance()
	return ZQLToken{}, fmt.Errorf("%s: line %d, column %d: unexpected character %q",
		ErrCodeZQLSyntaxError, startLine, startCol, ch)
}

func (l *ZQLLexer) scanString(quote rune) (ZQLToken, error) {
	var sb strings.Builder
	l.advance() // skip open quote
	startLine, startCol := l.lineCol()

	for l.pos < len(l.input) {
		ch := l.current()
		if ch == quote {
			l.advance()
			return ZQLToken{Type: ZQLTokenString, Value: sb.String(), Line: startLine, Column: startCol}, nil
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

	return ZQLToken{}, fmt.Errorf("%s: unclosed string literal starting at line %d, column %d",
		ErrCodeZQLSyntaxError, startLine, startCol)
}

func (l *ZQLLexer) scanNumber() (ZQLToken, error) {
	var sb strings.Builder
	if l.current() == '-' {
		sb.WriteRune(l.advance())
	}
	startLine, startCol := l.lineCol()

	for l.pos < len(l.input) && (unicode.IsDigit(l.current()) || l.current() == '.') {
		sb.WriteRune(l.advance())
	}

	return ZQLToken{Type: ZQLTokenNumber, Value: sb.String(), Line: startLine, Column: startCol}, nil
}

func (l *ZQLLexer) scanIdent() (ZQLToken, error) {
	startLine, startCol := l.lineCol()
	var sb strings.Builder

	for l.pos < len(l.input) {
		ch := l.current()
		if unicode.IsLetter(ch) || unicode.IsDigit(ch) || ch == '_' || ch == '-' {
			sb.WriteRune(l.advance())
		} else {
			break
		}
	}

	val := sb.String()
	upper := strings.ToUpper(val)

	tokenType := ZQLTokenIdent
	switch upper {
	case "BEGIN":
		tokenType = ZQLTokenBegin
	case "TRANSACTION":
		tokenType = ZQLTokenTransaction
	case "ISOLATION":
		tokenType = ZQLTokenIsolation
	case "LEVEL":
		tokenType = ZQLTokenLevel
	case "COMMIT":
		tokenType = ZQLTokenCommit
	case "ROLLBACK":
		tokenType = ZQLTokenRollback
	case "LET":
		tokenType = ZQLTokenLet
	case "UPSERT":
		tokenType = ZQLTokenUpsert
	case "ID":
		tokenType = ZQLTokenID
	case "WITH":
		tokenType = ZQLTokenWith
	case "RETURNING":
		tokenType = ZQLTokenReturning
	case "DELETE":
		tokenType = ZQLTokenDelete
	case "CASCADE":
		tokenType = ZQLTokenCascade
	case "RESTRICT":
		tokenType = ZQLTokenRestrict
	case "AS":
		tokenType = ZQLTokenAs
	case "APPEND":
		tokenType = ZQLTokenAppend
	case "REMOVE":
		tokenType = ZQLTokenRemove
	case "MATCH":
		if l.atStmtStart {
			tokenType = ZQLTokenMatch
		}
	case "SET":
		tokenType = ZQLTokenSet
	case "PROMOTE":
		tokenType = ZQLTokenPromote
	case "TO":
		tokenType = ZQLTokenTo
	case "TRUE", "FALSE":
		tokenType = ZQLTokenBool
	case "NULL":
		tokenType = ZQLTokenNull
	}

	return ZQLToken{Type: tokenType, Value: val, Line: startLine, Column: startCol}, nil
}

// ZQLParser parses a sequence of ZQL tokens into a ZQLProgram AST.
type ZQLParser struct {
	tokens []ZQLToken
	pos    int
	depth  int
}

// NewZQLParser initializes a ZQL parser.
func NewZQLParser(input string) (*ZQLParser, error) {
	lexer := NewZQLLexer(input)
	var tokens []ZQLToken
	for {
		tok, err := lexer.NextToken()
		if err != nil {
			return nil, err
		}
		tokens = append(tokens, tok)
		if tok.Type == ZQLTokenMatch {
			clauseTok, err := lexer.scanMatchClause(tok.Line, tok.Column)
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, clauseTok)
		}
		if tok.Type == ZQLTokenEOF {
			break
		}
	}
	return &ZQLParser{
		tokens: tokens,
		pos:    0,
	}, nil
}

func isZQLIdentRune(ch rune) bool {
	return unicode.IsLetter(ch) || unicode.IsDigit(ch) || ch == '_' || ch == '-'
}

func (l *ZQLLexer) copyQuotedStringInMatch(sb *strings.Builder, startLine, startCol int) error {
	quote := l.advance()
	sb.WriteRune(quote)
	for l.pos < len(l.input) {
		c := l.advance()
		sb.WriteRune(c)
		if c == '\\' && l.pos < len(l.input) {
			sb.WriteRune(l.advance())
			continue
		}
		if c == quote {
			return nil
		}
	}
	return fmt.Errorf("%s: unclosed string literal in MATCH clause at line %d, column %d",
		ErrCodeZQLSyntaxError, startLine, startCol)
}

func (l *ZQLLexer) skipCommentInMatch(sb *strings.Builder) bool {
	ch := l.current()
	if (ch == '/' && l.peek(1) == '/') || (ch == '-' && l.peek(1) == '-') {
		for l.pos < len(l.input) && l.current() != '\n' {
			l.advance()
		}
		sb.WriteRune(' ')
		return true
	}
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
		sb.WriteRune(' ')
		return true
	}
	return false
}

func (l *ZQLLexer) isAtStandaloneSET() bool {
	ch := l.current()
	if ch != 'S' && ch != 's' {
		return false
	}
	if l.pos > 0 && isZQLIdentRune(l.input[l.pos-1]) {
		return false
	}
	if l.pos+3 > len(l.input) || !strings.EqualFold(string(l.input[l.pos:l.pos+3]), "SET") {
		return false
	}
	return l.pos+3 == len(l.input) || !isZQLIdentRune(l.input[l.pos+3])
}

func updateMatchNestingDepth(ch rune, paren, bracket, brace *int) {
	switch ch {
	case '(':
		*paren++
	case ')':
		if *paren > 0 {
			*paren--
		}
	case '[':
		*bracket++
	case ']':
		if *bracket > 0 {
			*bracket--
		}
	case '{':
		*brace++
	case '}':
		if *brace > 0 {
			*brace--
		}
	}
}

// scanMatchClause scans the raw ZPARQL MATCH ... [WHERE ...] clause up to the standalone SET keyword.
func (l *ZQLLexer) scanMatchClause(startLine, startCol int) (ZQLToken, error) {
	var sb strings.Builder
	sb.WriteString("MATCH")
	parenDepth, bracketDepth, braceDepth := 0, 0, 0

	for l.pos < len(l.input) {
		ch := l.current()
		if ch == '"' || ch == '\'' {
			if err := l.copyQuotedStringInMatch(&sb, startLine, startCol); err != nil {
				return ZQLToken{}, err
			}
			continue
		}
		if l.skipCommentInMatch(&sb) {
			continue
		}
		updateMatchNestingDepth(ch, &parenDepth, &bracketDepth, &braceDepth)
		atTop := parenDepth == 0 && bracketDepth == 0 && braceDepth == 0
		if atTop && ch == ';' {
			return ZQLToken{}, fmt.Errorf("%s: line %d, column %d: expected SET clause before ';' in MATCH statement",
				ErrCodeZQLSyntaxError, l.line, l.col)
		}
		if atTop && l.isAtStandaloneSET() {
			return ZQLToken{
				Type:   ZQLTokenMatchClause,
				Value:  strings.TrimSpace(sb.String()),
				Line:   startLine,
				Column: startCol,
			}, nil
		}
		sb.WriteRune(l.advance())
	}

	return ZQLToken{}, fmt.Errorf("%s: line %d, column %d: expected SET clause after MATCH",
		ErrCodeZQLSyntaxError, startLine, startCol)
}

func (p *ZQLParser) current() ZQLToken {
	if p.pos >= len(p.tokens) {
		return ZQLToken{Type: ZQLTokenEOF}
	}
	return p.tokens[p.pos]
}

func (p *ZQLParser) advance() ZQLToken {
	tok := p.current()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return tok
}

func (p *ZQLParser) expect(tt ZQLTokenType, expectedDesc string) (ZQLToken, error) {
	cur := p.current()
	if cur.Type != tt {
		return ZQLToken{}, fmt.Errorf("%s: line %d, column %d: expected %s, found %q",
			ErrCodeZQLSyntaxError, cur.Line, cur.Column, expectedDesc, cur.Value)
	}
	return p.advance(), nil
}

// Parse processes the entire ZQL program and resolves variable dependencies.
func (p *ZQLParser) Parse() (*ZQLProgram, error) {
	if p == nil {
		return nil, fmt.Errorf("%s: nil ZQLParser", ErrCodeZQLSyntaxError)
	}
	program := &ZQLProgram{
		Version:    "1.0.0",
		Type:       "Program",
		Statements: make([]Statement, 0),
	}

	for p.current().Type != ZQLTokenEOF {
		stmt, err := p.parseStatement()
		if err != nil {
			return nil, err
		}
		program.Statements = append(program.Statements, stmt)
	}

	// Topological sort and variable resolution via Kahn's algorithm
	resolvedStmts, err := ResolveVariableDependencies(program.Statements)
	if err != nil {
		return nil, err
	}
	program.Statements = resolvedStmts

	return program, nil
}

func (p *ZQLParser) parseStatement() (Statement, error) {
	cur := p.current()
	switch cur.Type {
	case ZQLTokenBegin:
		return p.parseBeginTransaction()
	case ZQLTokenCommit:
		return p.parseCommitTransaction()
	case ZQLTokenRollback:
		return p.parseRollbackTransaction()
	case ZQLTokenLet:
		return p.parseLetStatement()
	case ZQLTokenUpsert:
		return p.parseUpsertStatement("")
	case ZQLTokenDelete:
		return p.parseDeleteStatement()
	case ZQLTokenAppend:
		return p.parseRefPatchStatement(StmtAppend)
	case ZQLTokenRemove:
		return p.parseRefPatchStatement(StmtRemove)
	case ZQLTokenMatch:
		return p.parseMatchSetStatement()
	case ZQLTokenPromote:
		return p.parsePromoteStatement()
	default:
		return Statement{}, fmt.Errorf("%s: line %d, column %d: unexpected statement token %q",
			ErrCodeZQLSyntaxError, cur.Line, cur.Column, cur.Value)
	}
}

func (p *ZQLParser) parseBeginTransaction() (Statement, error) {
	tok := p.advance() // consume BEGIN
	stmt := Statement{
		NodeType:       StmtBeginTransaction,
		Line:           tok.Line,
		Column:         tok.Column,
		IsolationLevel: IsolationStagedSnapshot, // default
	}

	if p.current().Type == ZQLTokenTransaction {
		p.advance()
	}

	if p.current().Type == ZQLTokenIsolation {
		p.advance() // consume ISOLATION
		_, err := p.expect(ZQLTokenLevel, "LEVEL after ISOLATION")
		if err != nil {
			return stmt, err
		}
		levelTok := p.advance()
		stmt.IsolationLevel = IsolationMode(levelTok.Value)
	}

	_, err := p.expect(ZQLTokenSemicolon, "';' at end of BEGIN statement")
	if err != nil {
		return stmt, err
	}

	return stmt, nil
}

func (p *ZQLParser) parseCommitTransaction() (Statement, error) {
	tok := p.advance() // consume COMMIT
	stmt := Statement{
		NodeType: StmtCommitTransaction,
		Line:     tok.Line,
		Column:   tok.Column,
	}

	if p.current().Type == ZQLTokenTransaction {
		p.advance()
	}

	_, err := p.expect(ZQLTokenSemicolon, "';' at end of COMMIT statement")
	if err != nil {
		return stmt, err
	}
	return stmt, nil
}

func (p *ZQLParser) parseRollbackTransaction() (Statement, error) {
	tok := p.advance() // consume ROLLBACK
	stmt := Statement{
		NodeType: StmtRollbackTransaction,
		Line:     tok.Line,
		Column:   tok.Column,
	}

	if p.current().Type == ZQLTokenTransaction {
		p.advance()
	}

	_, err := p.expect(ZQLTokenSemicolon, "';' at end of ROLLBACK statement")
	if err != nil {
		return stmt, err
	}
	return stmt, nil
}

func (p *ZQLParser) parseLetStatement() (Statement, error) {
	letTok := p.advance() // consume LET
	varTok, err := p.expect(ZQLTokenVariable, "variable identifier ($var)")
	if err != nil {
		return Statement{}, err
	}

	_, err = p.expect(ZQLTokenEqual, "'=' after variable identifier")
	if err != nil {
		return Statement{}, err
	}

	var expr ZQLExpression
	var upsertStmt *UpsertExpr

	if p.current().Type == ZQLTokenUpsert {
		upsert, err := p.parseUpsertExpression(varTok.Value)
		if err != nil {
			return Statement{}, err
		}
		upsertStmt = &upsert
		expr = upsert
	} else {
		valExpr, err := p.parseExpression()
		if err != nil {
			return Statement{}, err
		}
		expr = valExpr
	}

	_, err = p.expect(ZQLTokenSemicolon, "';' at end of LET statement")
	if err != nil {
		return Statement{}, err
	}

	return Statement{
		NodeType:     StmtLet,
		Line:         letTok.Line,
		Column:       letTok.Column,
		VariableName: varTok.Value,
		Expression:   expr,
		Upsert:       upsertStmt,
	}, nil
}

func (p *ZQLParser) parseUpsertStatement(bindAs string) (Statement, error) {
	tok := p.current()
	upsert, err := p.parseUpsertExpression(bindAs)
	if err != nil {
		return Statement{}, err
	}

	_, err = p.expect(ZQLTokenSemicolon, "';' at end of UPSERT statement")
	if err != nil {
		return Statement{}, err
	}

	return Statement{
		NodeType: StmtUpsert,
		Line:     tok.Line,
		Column:   tok.Column,
		Upsert:   &upsert,
	}, nil
}

func (p *ZQLParser) parseUpsertExpression(bindAs string) (UpsertExpr, error) {
	p.advance() // consume UPSERT
	upsert := UpsertExpr{
		BindAs: bindAs,
	}

	// Kind identifier (e.g. priority_plan, backlog_item)
	if p.current().Type == ZQLTokenIdent {
		upsert.Kind = p.advance().Value
	}

	// Optional ID clause: ID "ID-123" or ID $plan.id
	if p.current().Type == ZQLTokenID {
		p.advance() // consume ID
		idExpr, err := p.parseExpression()
		if err != nil {
			return upsert, err
		}
		upsert.ID = idExpr
	}

	// Optional WITH keyword
	if p.current().Type == ZQLTokenWith {
		p.advance()
	}

	// Object literal payload
	payload, err := p.parseObjectLiteral()
	if err != nil {
		return upsert, err
	}
	upsert.Payload = payload

	// Optional RETURNING clause
	if p.current().Type == ZQLTokenReturning {
		p.advance() // consume RETURNING
		if p.current().Type == ZQLTokenStar {
			p.advance()
			upsert.Returning = []string{"*"}
		} else {
			for {
				if p.current().Type != ZQLTokenIdent && p.current().Type != ZQLTokenID {
					return upsert, fmt.Errorf("%s: line %d, column %d: expected field name in RETURNING clause, found %q",
						ErrCodeZQLSyntaxError, p.current().Line, p.current().Column, p.current().Value)
				}
				identTok := p.advance()
				upsert.Returning = append(upsert.Returning, identTok.Value)
				if p.current().Type == ZQLTokenComma {
					p.advance()
					continue
				}
				break
			}
		}
	}

	return upsert, nil
}

func (p *ZQLParser) parseDeleteStatement() (Statement, error) {
	delTok := p.advance() // consume DELETE
	stmt := Statement{
		NodeType:    StmtDelete,
		Line:        delTok.Line,
		Column:      delTok.Column,
		CascadeMode: "RESTRICT",
	}

	if p.current().Type == ZQLTokenIdent {
		stmt.DeleteKind = p.advance().Value
	}

	idExpr, err := p.parseExpression()
	if err != nil {
		return stmt, err
	}
	stmt.DeleteID = idExpr

	if p.current().Type == ZQLTokenCascade {
		stmt.CascadeMode = "CASCADE"
		p.advance()
	} else if p.current().Type == ZQLTokenRestrict {
		stmt.CascadeMode = "RESTRICT"
		p.advance()
	}

	_, err = p.expect(ZQLTokenSemicolon, "';' at end of DELETE statement")
	if err != nil {
		return stmt, err
	}

	return stmt, nil
}

func (p *ZQLParser) parseRefPatchStatement(stmtType StatementType) (Statement, error) {
	tok := p.advance() // consume APPEND or REMOVE
	patch := &RefPatchExpr{}

	if p.current().Type == ZQLTokenIdent {
		ident := p.advance()
		// If next token is '{', WITH, or ID, then ident is Kind; if next token is '{' and ident looks like an ID?
		// Standard form: APPEND <kind> ID <id> { ... } or APPEND <kind> { id: ... }
		patch.Kind = ident.Value
	}

	if p.current().Type == ZQLTokenID {
		p.advance() // consume ID
		idExpr, err := p.parseExpression()
		if err != nil {
			return Statement{}, err
		}
		patch.ID = idExpr
	} else if p.current().Type == ZQLTokenString || p.current().Type == ZQLTokenVariable {
		idExpr, err := p.parseExpression()
		if err != nil {
			return Statement{}, err
		}
		patch.ID = idExpr
	}

	if p.current().Type == ZQLTokenWith {
		p.advance()
	}

	payload, err := p.parseObjectLiteral()
	if err != nil {
		return Statement{}, err
	}
	patch.Payload = payload

	_, err = p.expect(ZQLTokenSemicolon, fmt.Sprintf("';' at end of %s statement", strings.ToUpper(string(stmtType))))
	if err != nil {
		return Statement{}, err
	}

	return Statement{
		NodeType: stmtType,
		Line:     tok.Line,
		Column:   tok.Column,
		RefPatch: patch,
	}, nil
}

func (p *ZQLParser) parseMatchSetStatement() (Statement, error) {
	matchTok := p.advance() // consume MATCH
	clauseTok, err := p.expect(ZQLTokenMatchClause, "MATCH pattern/WHERE clause")
	if err != nil {
		return Statement{}, err
	}
	_, err = p.expect(ZQLTokenSet, "SET keyword after MATCH clause")
	if err != nil {
		return Statement{}, err
	}

	ms := &MatchSetExpr{
		MatchWhere: clauseTok.Value,
		Payload: ObjectLiteralExpr{
			Fields: make(map[string]ZQLExpression),
		},
	}

	switch p.current().Type {
	case ZQLTokenLBrace:
		payload, err := p.parseObjectLiteral()
		if err != nil {
			return Statement{}, err
		}
		ms.Payload = payload
	case ZQLTokenIdent:
		varTok := p.advance()
		ms.TargetVar = varTok.Value
		if p.current().Type == ZQLTokenLBrace {
			payload, err := p.parseObjectLiteral()
			if err != nil {
				return Statement{}, err
			}
			ms.Payload = payload
		} else {
			// SET var.field = expr [, var.field2 = expr2 ...]
			if err := p.parseMatchSetAssignments(ms, varTok.Value); err != nil {
				return Statement{}, err
			}
		}
	default:
		return Statement{}, fmt.Errorf("%s: line %d, column %d: expected '{' or target variable after SET, found %q",
			ErrCodeZQLSyntaxError, p.current().Line, p.current().Column, p.current().Value)
	}

	_, err = p.expect(ZQLTokenSemicolon, "';' at end of MATCH ... SET statement")
	if err != nil {
		return Statement{}, err
	}

	return Statement{
		NodeType: StmtMatchSet,
		Line:     matchTok.Line,
		Column:   matchTok.Column,
		MatchSet: ms,
	}, nil
}

func (p *ZQLParser) parseMatchSetAssignments(ms *MatchSetExpr, firstVar string) error {
	for i := 0; ; i++ {
		if i > 0 {
			varTok, err := p.expect(ZQLTokenIdent, "target variable in SET assignment")
			if err != nil {
				return err
			}
			if varTok.Value != firstVar {
				return fmt.Errorf("%s: line %d, column %d: SET assignments must target the same variable %q, found %q",
					ErrCodeZQLSyntaxError, varTok.Line, varTok.Column, firstVar, varTok.Value)
			}
		}
		if _, err := p.expect(ZQLTokenDot, "'.' after target variable in SET"); err != nil {
			return err
		}
		fieldTok := p.advance()
		if fieldTok.Type != ZQLTokenIdent && fieldTok.Type != ZQLTokenID {
			return fmt.Errorf("%s: line %d, column %d: expected field name in SET, found %q",
				ErrCodeZQLSyntaxError, fieldTok.Line, fieldTok.Column, fieldTok.Value)
		}
		if _, err := p.expect(ZQLTokenEqual, "'=' in SET assignment"); err != nil {
			return err
		}
		valExpr, err := p.parseExpression()
		if err != nil {
			return err
		}
		ms.Payload.Fields[fieldTok.Value] = valExpr
		if p.current().Type == ZQLTokenComma {
			p.advance()
			continue
		}
		break
	}
	return nil
}

func (p *ZQLParser) parsePromoteStatement() (Statement, error) {
	promTok := p.advance() // consume PROMOTE
	prom := &PromoteExpr{}

	if p.current().Type == ZQLTokenIdent {
		first := p.advance()
		if p.current().Type == ZQLTokenTo {
			// PROMOTE <id_ident> TO <status>
			prom.ID = LiteralExpr{Value: first.Value}
		} else {
			// PROMOTE <kind> <id_expr> TO <status>
			prom.Kind = first.Value
			idExpr, err := p.parseExpression()
			if err != nil {
				return Statement{}, err
			}
			prom.ID = idExpr
		}
	} else {
		idExpr, err := p.parseExpression()
		if err != nil {
			return Statement{}, err
		}
		prom.ID = idExpr
	}

	if _, err := p.expect(ZQLTokenTo, "TO keyword in PROMOTE statement"); err != nil {
		return Statement{}, err
	}

	if p.current().Type == ZQLTokenIdent {
		statusTok := p.advance()
		prom.TargetStatus = LiteralExpr{Value: statusTok.Value}
	} else {
		statusExpr, err := p.parseExpression()
		if err != nil {
			return Statement{}, err
		}
		prom.TargetStatus = statusExpr
	}

	if _, err := p.expect(ZQLTokenSemicolon, "';' at end of PROMOTE statement"); err != nil {
		return Statement{}, err
	}

	return Statement{
		NodeType: StmtPromote,
		Line:     promTok.Line,
		Column:   promTok.Column,
		Promote:  prom,
	}, nil
}

func (p *ZQLParser) parseExpression() (ZQLExpression, error) {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > maxZQLNestingDepth {
		cur := p.current()
		return nil, fmt.Errorf("%s: line %d, column %d: expression nesting depth exceeds maximum (%d)",
			ErrCodeZQLSyntaxError, cur.Line, cur.Column, maxZQLNestingDepth)
	}
	cur := p.current()
	switch cur.Type {
	case ZQLTokenVariable:
		return p.parseVariableRef()
	case ZQLTokenLBrace:
		return p.parseObjectLiteral()
	case ZQLTokenLBracket:
		return p.parseListLiteral()
	case ZQLTokenString:
		p.advance()
		return LiteralExpr{Value: cur.Value}, nil
	case ZQLTokenNumber:
		p.advance()
		if strings.Contains(cur.Value, ".") {
			f, err := strconv.ParseFloat(cur.Value, 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				return nil, fmt.Errorf("%s: line %d, column %d: invalid float literal %q",
					ErrCodeZQLSyntaxError, cur.Line, cur.Column, cur.Value)
			}
			return LiteralExpr{Value: f}, nil
		}
		n, err := strconv.Atoi(cur.Value)
		if err != nil {
			return nil, fmt.Errorf("%s: line %d, column %d: invalid integer literal %q",
				ErrCodeZQLSyntaxError, cur.Line, cur.Column, cur.Value)
		}
		return LiteralExpr{Value: n}, nil
	case ZQLTokenBool:
		p.advance()
		return LiteralExpr{Value: strings.EqualFold(cur.Value, "true")}, nil
	case ZQLTokenNull:
		p.advance()
		return LiteralExpr{Value: nil}, nil
	default:
		return nil, fmt.Errorf("%s: line %d, column %d: unexpected expression token %q",
			ErrCodeZQLSyntaxError, cur.Line, cur.Column, cur.Value)
	}
}

func (p *ZQLParser) parseVariableRef() (VariableRefExpr, error) {
	varTok := p.advance() // consume $var
	ref := VariableRefExpr{
		VariableName: varTok.Value,
		Path:         make([]string, 0),
	}

	for p.current().Type == ZQLTokenDot {
		p.advance() // consume .
		if p.current().Type != ZQLTokenIdent && p.current().Type != ZQLTokenID {
			return ref, fmt.Errorf("%s: line %d, column %d: expected path segment after '.', found %q",
				ErrCodeZQLSyntaxError, p.current().Line, p.current().Column, p.current().Value)
		}
		segTok := p.advance()
		ref.Path = append(ref.Path, segTok.Value)
	}

	return ref, nil
}

func (p *ZQLParser) parseObjectLiteral() (ObjectLiteralExpr, error) {
	obj := ObjectLiteralExpr{
		Fields: make(map[string]ZQLExpression),
	}

	_, err := p.expect(ZQLTokenLBrace, "'{' at start of object literal")
	if err != nil {
		return obj, err
	}

	for {
		if p.current().Type == ZQLTokenRBrace {
			p.advance()
			break
		}

		keyTok := p.advance()
		if keyTok.Type != ZQLTokenIdent && keyTok.Type != ZQLTokenID && keyTok.Type != ZQLTokenString {
			return obj, fmt.Errorf("%s: line %d, column %d: expected object key, found %q",
				ErrCodeZQLSyntaxError, keyTok.Line, keyTok.Column, keyTok.Value)
		}

		_, err := p.expect(ZQLTokenColon, "':' after object field key")
		if err != nil {
			return obj, err
		}

		valExpr, err := p.parseExpression()
		if err != nil {
			return obj, err
		}
		obj.Fields[keyTok.Value] = valExpr

		if p.current().Type == ZQLTokenComma {
			p.advance()
			continue
		}
		if p.current().Type == ZQLTokenRBrace {
			p.advance()
			break
		}
		return obj, fmt.Errorf("%s: line %d, column %d: expected ',' or '}' in object literal, found %q",
			ErrCodeZQLSyntaxError, p.current().Line, p.current().Column, p.current().Value)
	}

	return obj, nil
}

func (p *ZQLParser) parseListLiteral() (ListLiteralExpr, error) {
	list := ListLiteralExpr{
		Items: make([]ZQLExpression, 0),
	}

	_, err := p.expect(ZQLTokenLBracket, "'[' at start of list literal")
	if err != nil {
		return list, err
	}

	for {
		if p.current().Type == ZQLTokenRBracket {
			p.advance()
			break
		}

		item, err := p.parseExpression()
		if err != nil {
			return list, err
		}
		list.Items = append(list.Items, item)

		if p.current().Type == ZQLTokenComma {
			p.advance()
			continue
		}
		if p.current().Type == ZQLTokenRBracket {
			p.advance()
			break
		}
		return list, fmt.Errorf("%s: line %d, column %d: expected ',' or ']' in list literal, found %q",
			ErrCodeZQLSyntaxError, p.current().Line, p.current().Column, p.current().Value)
	}

	return list, nil
}

// ResolveVariableDependencies builds statement dependency DAG and sorts via Kahn's algorithm.
func ResolveVariableDependencies(stmts []Statement) ([]Statement, error) {
	var begins []Statement
	var endings []Statement
	var body []Statement

	for _, s := range stmts {
		switch s.NodeType {
		case StmtBeginTransaction:
			begins = append(begins, s)
		case StmtCommitTransaction, StmtRollbackTransaction:
			endings = append(endings, s)
		default:
			body = append(body, s)
		}
	}

	if len(body) == 0 {
		var res []Statement
		res = append(res, begins...)
		res = append(res, endings...)
		return res, nil
	}

	// 1. Collect Defined variables per statement in body
	defMap := make(map[string]int) // variable_name -> statement index in body
	for i, s := range body {
		if s.NodeType == StmtLet && s.VariableName != "" {
			defMap[s.VariableName] = i
		}
	}

	// 2. Build dependency graph: stmt i depends on stmt j
	inDegrees := make([]int, len(body))
	adjList := make([][]int, len(body))

	for i, s := range body {
		refs := extractReferencedVariables(s)
		for _, ref := range refs {
			defIdx, exists := defMap[ref]
			if !exists {
				return nil, fmt.Errorf("%s: variable $%s referenced at line %d, column %d was never defined",
					ErrCodeZQLUnboundVariable, ref, s.Line, s.Column)
			}
			if defIdx == i {
				// Self-referencing cycle
				return nil, fmt.Errorf("%s: circular reference on variable $%s",
					ErrCodeZQLCircularDependency, ref)
			}
			adjList[defIdx] = append(adjList[defIdx], i)
			inDegrees[i]++
		}
	}

	// 3. Kahn's Algorithm
	var queue []int
	for i := range body {
		if inDegrees[i] == 0 {
			queue = append(queue, i)
		}
	}

	var ordered []Statement
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		ordered = append(ordered, body[u])

		for _, v := range adjList[u] {
			inDegrees[v]--
			if inDegrees[v] == 0 {
				queue = append(queue, v)
			}
		}
	}

	if len(ordered) < len(body) {
		return nil, fmt.Errorf("%s: variable dependency cycle detected among statements",
			ErrCodeZQLCircularDependency)
	}

	return slices.Concat(begins, ordered, endings), nil
}

func extractReferencedVariables(s Statement) []string {
	var refs []string
	seen := make(map[string]bool)

	var walkExpr func(e ZQLExpression)
	walkExpr = func(e ZQLExpression) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case VariableRefExpr:
			if !seen[x.VariableName] {
				seen[x.VariableName] = true
				refs = append(refs, x.VariableName)
			}
		case ObjectLiteralExpr:
			for _, val := range x.Fields {
				walkExpr(val)
			}
		case ListLiteralExpr:
			for _, item := range x.Items {
				walkExpr(item)
			}
		case UpsertExpr:
			walkExpr(x.ID)
			walkExpr(x.Payload)
		}
	}

	walkExpr(s.Expression)
	if s.Upsert != nil {
		walkExpr(s.Upsert.ID)
		walkExpr(s.Upsert.Payload)
	}
	walkExpr(s.DeleteID)
	if s.RefPatch != nil {
		walkExpr(s.RefPatch.ID)
		walkExpr(s.RefPatch.Payload)
	}
	if s.MatchSet != nil {
		walkExpr(s.MatchSet.Payload)
		for _, vName := range scanDollarVarsInText(s.MatchSet.MatchWhere) {
			if !seen[vName] {
				seen[vName] = true
				refs = append(refs, vName)
			}
		}
	}
	if s.Promote != nil {
		walkExpr(s.Promote.ID)
		walkExpr(s.Promote.TargetStatus)
	}

	return refs
}

func scanDollarVarsInText(text string) []string {
	var vars []string
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		if ch == '"' || ch == '\'' {
			quote := ch
			i++
			for i < len(runes) {
				if runes[i] == '\\' {
					i += 2
					continue
				}
				if runes[i] == quote {
					break
				}
				i++
			}
			continue
		}
		if ch == '$' && i+1 < len(runes) && (unicode.IsLetter(runes[i+1]) || runes[i+1] == '_') {
			i++
			var sb strings.Builder
			for i < len(runes) && isZQLIdentRune(runes[i]) {
				sb.WriteRune(runes[i])
				i++
			}
			i--
			if sb.Len() > 0 {
				vars = append(vars, sb.String())
			}
		}
	}
	return vars
}

// ParseZQL parses a ZQL mutation script into a validated, topologically resolved AST.
func ParseZQL(script string) (*ZQLProgram, error) {
	p, err := NewZQLParser(script)
	if err != nil {
		return nil, err
	}
	return p.Parse()
}
