package traversal

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/zqk-os/zqk/pkg/strutil"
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
	TokenSum
	TokenAvg
	TokenBetween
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

	if ch == '-' && unicode.IsDigit(l.peek(1)) {
		return l.scanNumber()
	}

	if tok, ok := l.scanOperatorToken(ch, startLine, startCol); ok {
		return tok, nil
	}

	if tok, ok := l.scanDelimiterToken(ch, startLine, startCol); ok {
		return tok, nil
	}

	if ch == '"' || ch == '\'' {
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

func (l *Lexer) scanOperatorToken(ch rune, startLine, startCol int) (Token, bool) {
	switch ch {
	case '<':
		if l.peek(1) == '-' {
			l.advance()
			l.advance()
			return Token{Type: TokenArrowL, Value: "<-", Line: startLine, Column: startCol}, true
		}
		if l.peek(1) == '=' {
			l.advance()
			l.advance()
			return Token{Type: TokenLte, Value: "<=", Line: startLine, Column: startCol}, true
		}
		if l.peek(1) == '>' {
			l.advance()
			l.advance()
			return Token{Type: TokenNotEq, Value: "<>", Line: startLine, Column: startCol}, true
		}
		l.advance()
		return Token{Type: TokenLt, Value: "<", Line: startLine, Column: startCol}, true
	case '-':
		if l.peek(1) == '>' {
			l.advance()
			l.advance()
			return Token{Type: TokenArrowR, Value: "->", Line: startLine, Column: startCol}, true
		}
		l.advance()
		return Token{Type: TokenMinus, Value: "-", Line: startLine, Column: startCol}, true
	case '.':
		if l.peek(1) == '.' {
			l.advance()
			l.advance()
			return Token{Type: TokenDotDot, Value: "..", Line: startLine, Column: startCol}, true
		}
		l.advance()
		return Token{Type: TokenDot, Value: ".", Line: startLine, Column: startCol}, true
	case '!':
		if l.peek(1) == '=' {
			l.advance()
			l.advance()
			return Token{Type: TokenNotEq, Value: "!=", Line: startLine, Column: startCol}, true
		}
	case '=':
		l.advance()
		if l.current() == '~' {
			l.advance()
			return Token{Type: TokenRegex, Value: "=~", Line: startLine, Column: startCol}, true
		}
		if l.current() == '=' {
			l.advance()
		}
		return Token{Type: TokenEq, Value: "=", Line: startLine, Column: startCol}, true
	case '>':
		if l.peek(1) == '=' {
			l.advance()
			l.advance()
			return Token{Type: TokenGte, Value: ">=", Line: startLine, Column: startCol}, true
		}
		l.advance()
		return Token{Type: TokenGt, Value: ">", Line: startLine, Column: startCol}, true
	}
	return Token{}, false
}

func (l *Lexer) scanDelimiterToken(ch rune, startLine, startCol int) (Token, bool) {
	switch ch {
	case '(':
		l.advance()
		return Token{Type: TokenLParen, Value: "(", Line: startLine, Column: startCol}, true
	case ')':
		l.advance()
		return Token{Type: TokenRParen, Value: ")", Line: startLine, Column: startCol}, true
	case '[':
		l.advance()
		return Token{Type: TokenLBracket, Value: "[", Line: startLine, Column: startCol}, true
	case ']':
		l.advance()
		return Token{Type: TokenRBracket, Value: "]", Line: startLine, Column: startCol}, true
	case '{':
		l.advance()
		return Token{Type: TokenLBrace, Value: "{", Line: startLine, Column: startCol}, true
	case '}':
		l.advance()
		return Token{Type: TokenRBrace, Value: "}", Line: startLine, Column: startCol}, true
	case ':':
		l.advance()
		return Token{Type: TokenColon, Value: ":", Line: startLine, Column: startCol}, true
	case ',':
		l.advance()
		return Token{Type: TokenComma, Value: ",", Line: startLine, Column: startCol}, true
	case ';':
		l.advance()
		return Token{Type: TokenSemicolon, Value: ";", Line: startLine, Column: startCol}, true
	case '*':
		l.advance()
		return Token{Type: TokenStar, Value: "*", Line: startLine, Column: startCol}, true
	default:
		return Token{}, false
	}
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
	case "SUM":
		tokenType = TokenSum
	case "AVG":
		tokenType = TokenAvg
	case "BETWEEN":
		tokenType = TokenBetween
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
