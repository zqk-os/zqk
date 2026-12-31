package traversal

import (
	"fmt"
	"maps"
	"strconv"
	"strings"
)

// Standard error codes conforming to SPEC-ZPARQL-GRAPH-TRAVERSAL-GRAMMAR.
const (
	ErrCodeZPARQLSyntaxError          = "ERR_ZPARQL_SYNTAX_ERROR"
	ErrCodeZPARQLDisconnectedVariable = "ERR_ZPARQL_DISCONNECTED_VARIABLE"
	ErrCodeZPARQLInvalidEdgeType      = "ERR_ZPARQL_INVALID_EDGE_TYPE"
	ErrCodeZPARQLInvalidDepthRange    = "ERR_ZPARQL_INVALID_DEPTH_RANGE"
	ErrCodeZPARQLUndefinedProjection  = "ERR_ZPARQL_UNDEFINED_PROJECTION"
	ErrCodeZPARQLUnsupportedFunction  = "ERR_ZPARQL_UNSUPPORTED_FUNCTION"
)

// UnsupportedFunctionError is a typed error returned when an unknown function is invoked.
type UnsupportedFunctionError struct {
	Name      string
	Line      int
	Column    int
	Supported []string
}

func (e *UnsupportedFunctionError) Error() string {
	return fmt.Sprintf("%s: line %d, column %d: unsupported function %q; supported functions: %s",
		ErrCodeZPARQLUnsupportedFunction, e.Line, e.Column, e.Name, strings.Join(e.Supported, ", "))
}

var supportedFunctionNames = []string{
	"toLower", "toUpper", "trim", "size",
	"any", "all", "none", "single",
	"coalesce", "count", "collect", "min", "max", "sum", "avg",
}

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

// Parser parses ZPARQL query string into QueryAST.
type Parser struct {
	tokens    []Token
	pos       int
	boundVars map[string]bool
	listVars  map[string]bool
	// whereRefs allows a WHERE comparison to use a bound variable or property
	// on the right-hand side. Comparisons inside projections keep literal operands.
	whereRefs bool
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
		listVars:  make(map[string]bool),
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
	if err := validateWhereReferences(ast); err != nil {
		return nil, err
	}
	for _, arm := range ast.Union {
		if err := validateWhereReferences(arm); err != nil {
			return nil, err
		}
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
	p.whereRefs = true
	whereExpr, err := p.parseBooleanExpr()
	p.whereRefs = false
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
		if ret.Scalar != nil {
			if err := p.validateScalarBound(ret.Scalar); err != nil {
				return err
			}
			continue
		}
		if ret.ListPredicate != nil {
			if err := p.validateListPredicateBound(ret.ListPredicate, p.boundVars); err != nil {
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

func (p *Parser) validateScalarBound(sf *ScalarFuncExpr) error {
	if sf == nil {
		return nil
	}
	if sf.Arg.Nested != nil {
		return p.validateScalarBound(sf.Arg.Nested)
	}
	if !sf.Arg.IsLiteral && sf.Arg.Variable != "" && !p.boundVars[sf.Arg.Variable] {
		return fmt.Errorf("%s: variable %q in RETURN was never bound in MATCH",
			ErrCodeZPARQLUndefinedProjection, sf.Arg.Variable)
	}
	return nil
}

func (p *Parser) validateListPredicateBound(lp *ListPredicateExpr, bound map[string]bool) error {
	if lp == nil {
		return nil
	}
	if !lp.List.IsLiteral && lp.List.Variable != "" && !bound[lp.List.Variable] {
		return fmt.Errorf("%s: variable %q in RETURN was never bound in MATCH",
			ErrCodeZPARQLUndefinedProjection, lp.List.Variable)
	}
	if lp.Where != nil {
		innerBound := maps.Clone(bound)
		if innerBound == nil {
			innerBound = make(map[string]bool)
		}
		innerBound[lp.Variable] = true
		return validateExprBoundWithMap(lp.Where, innerBound)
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
	return validateExprBoundWithMap(expr, p.boundVars)
}

func validateExprBoundWithMap(expr Expr, bound map[string]bool) error {
	switch x := expr.(type) {
	case ComparisonExpr:
		if x.Scalar != nil {
			if err := validateScalarBoundWithMap(x.Scalar, bound); err != nil {
				return err
			}
		} else if x.Property.Variable != "" && !bound[x.Property.Variable] {
			return fmt.Errorf("%s: variable %q in RETURN was never bound in MATCH",
				ErrCodeZPARQLUndefinedProjection, x.Property.Variable)
		}
	case BetweenExpr:
		if x.Scalar != nil {
			if err := validateScalarBoundWithMap(x.Scalar, bound); err != nil {
				return err
			}
		} else if x.Property.Variable != "" && !bound[x.Property.Variable] {
			return fmt.Errorf("%s: variable %q in RETURN was never bound in MATCH",
				ErrCodeZPARQLUndefinedProjection, x.Property.Variable)
		}
	case *ListPredicateExpr:
		if x != nil {
			return validateListPredicateBoundWithMap(x, bound)
		}
	case ListPredicateExpr:
		return validateListPredicateBoundWithMap(&x, bound)
	case LogicalExpr:
		if err := validateExprBoundWithMap(x.Left, bound); err != nil {
			return err
		}
		return validateExprBoundWithMap(x.Right, bound)
	case NotExpr:
		return validateExprBoundWithMap(x.Inner, bound)
	}
	return nil
}

func validateScalarBoundWithMap(sf *ScalarFuncExpr, bound map[string]bool) error {
	if sf == nil {
		return nil
	}
	if sf.Arg.Nested != nil {
		return validateScalarBoundWithMap(sf.Arg.Nested, bound)
	}
	if !sf.Arg.IsLiteral && sf.Arg.Variable != "" && !bound[sf.Arg.Variable] {
		return fmt.Errorf("%s: variable %q in RETURN was never bound in MATCH",
			ErrCodeZPARQLUndefinedProjection, sf.Arg.Variable)
	}
	return nil
}

func validateListPredicateBoundWithMap(lp *ListPredicateExpr, bound map[string]bool) error {
	if lp == nil {
		return nil
	}
	if !lp.List.IsLiteral && lp.List.Variable != "" && !bound[lp.List.Variable] {
		return fmt.Errorf("%s: variable %q in RETURN was never bound in MATCH",
			ErrCodeZPARQLUndefinedProjection, lp.List.Variable)
	}
	if lp.Where != nil {
		innerBound := maps.Clone(bound)
		if innerBound == nil {
			innerBound = make(map[string]bool)
		}
		innerBound[lp.Variable] = true
		return validateExprBoundWithMap(lp.Where, innerBound)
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

		switch p.current().Type {
		case TokenArrowR:
			p.advance() // consume ->
			edge.Direction = DirectionOutgoing
		case TokenMinus:
			p.advance() // consume -
			edge.Direction = DirectionUndirected
		default:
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
			parsedMin, err := p.parseEdgeDepthNumber("min")
			if err != nil {
				return err
			}
			minD = parsedMin
			maxD = minD
		}

		if p.current().Type == TokenDotDot {
			p.advance() // consume ..
			if p.current().Type == TokenNumber {
				parsedMax, err := p.parseEdgeDepthNumber("max")
				if err != nil {
					return err
				}
				maxD = parsedMax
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

func (p *Parser) parseEdgeDepthNumber(bound string) (int, error) {
	tok := p.current()
	depth, err := strconv.Atoi(tok.Value)
	if err != nil {
		return 0, fmt.Errorf("%s: line %d, column %d: invalid %s depth %q: %w",
			ErrCodeZPARQLInvalidDepthRange, tok.Line, tok.Column, bound, tok.Value, err)
	}
	p.advance()
	return depth, nil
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

	if p.current().Type == TokenIdent && p.peek().Type == TokenLParen {
		cur := p.current()
		if _, ok := canonicalListPredicateKind(cur.Value); ok {
			return p.parseListPredicateExpr()
		}
		if _, ok := canonicalScalarFuncName(cur.Value); ok {
			sf, err := p.parseScalarFuncExpr()
			if err != nil {
				return nil, err
			}
			return p.parsePredicateComparison(PropertyRef{}, sf)
		}
		return nil, &UnsupportedFunctionError{
			Name:      cur.Value,
			Line:      cur.Line,
			Column:    cur.Column,
			Supported: supportedFunctionNames,
		}
	}

	// Comparison expression: prop comparison_op literal
	var prop PropertyRef
	var err error
	if p.current().Type == TokenIdent && p.peek().Type != TokenDot && p.listVars[p.current().Value] {
		prop = PropertyRef{Variable: p.current().Value}
		p.advance()
	} else {
		prop, err = p.parsePropertyRef()
		if err != nil {
			return nil, err
		}
	}

	return p.parsePredicateComparison(prop, nil)
}

func (p *Parser) parsePredicateComparison(prop PropertyRef, sf *ScalarFuncExpr) (Expr, error) {
	if p.isNullPredicateStart() {
		expr, err := p.parseIsNullExpr(prop)
		if err != nil {
			return nil, err
		}
		if cmp, ok := expr.(ComparisonExpr); ok {
			cmp.Scalar = sf
			return cmp, nil
		}
		return expr, nil
	}

	if p.current().Type == TokenBetween {
		return p.parseBetweenExpr(prop, sf, false)
	}
	if p.current().Type == TokenNot && p.peek().Type == TokenBetween {
		p.advance()
		return p.parseBetweenExpr(prop, sf, true)
	}
	if p.current().Type == TokenNot && p.peek().Type == TokenIn {
		opTok := p.current()
		p.advance() // NOT
		p.advance() // IN
		return p.parseComparisonRightHandWithScalar(prop, sf, OpNotIn, opTok)
	}

	opTok := p.current()
	op, err := p.parseComparisonOp(opTok)
	if err != nil {
		return nil, err
	}

	return p.parseComparisonRightHandWithScalar(prop, sf, op, opTok)
}

func (p *Parser) parseComparisonRightHandWithScalar(prop PropertyRef, sf *ScalarFuncExpr, op ComparisonOp, opTok Token) (Expr, error) {
	expr, err := p.parseComparisonRightHand(prop, op, opTok)
	if err != nil {
		return nil, err
	}
	if cmp, ok := expr.(ComparisonExpr); ok {
		cmp.Scalar = sf
		return cmp, nil
	}
	return expr, nil
}

func (p *Parser) parseBetweenExpr(prop PropertyRef, sf *ScalarFuncExpr, negated bool) (Expr, error) {
	if _, err := p.expect(TokenBetween, "BETWEEN"); err != nil {
		return nil, err
	}
	low, lowRef, err := p.parseBetweenBound()
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(TokenAnd, "AND after BETWEEN lower bound"); err != nil {
		return nil, err
	}
	high, highRef, err := p.parseBetweenBound()
	if err != nil {
		return nil, err
	}
	return BetweenExpr{
		Property: prop,
		Scalar:   sf,
		Low:      low,
		LowRef:   lowRef,
		High:     high,
		HighRef:  highRef,
		Negated:  negated,
	}, nil
}

func (p *Parser) parseBetweenBound() (any, *PropertyRef, error) {
	if p.whereRefs && p.current().Type == TokenIdent {
		ref, err := p.parseRightHandReference()
		if err != nil {
			return nil, nil, err
		}
		return nil, &ref, nil
	}
	val, err := p.parseLiteralValue()
	if err != nil {
		return nil, nil, err
	}
	return val, nil, nil
}

func (p *Parser) parseComparisonRightHand(prop PropertyRef, op ComparisonOp, opTok Token) (Expr, error) {
	if p.whereRefs && op != OpIn && op != OpNotIn && p.current().Type == TokenIdent {
		ref, err := p.parseRightHandReference()
		if err != nil {
			return nil, err
		}
		return ComparisonExpr{Property: prop, Op: op, RightRef: &ref}, nil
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
	return ComparisonExpr{Property: prop, Op: op, Value: val}, nil
}

func (p *Parser) parseRightHandReference() (PropertyRef, error) {
	varTok := p.current()
	p.advance()
	ref := PropertyRef{Variable: varTok.Value}
	if p.current().Type != TokenDot {
		return ref, nil
	}
	p.advance()
	fieldTok, err := p.expect(TokenIdent, "field name after '.'")
	if err != nil {
		return PropertyRef{}, err
	}
	ref.Field = fieldTok.Value
	return ref, nil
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
		p.advance()
		op := OpIsEmpty
		if negated {
			op = OpIsNotEmpty
		}
		return ComparisonExpr{Property: prop, Op: op, Value: nil}, nil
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

	if err := p.parseProjectionTarget(&item); err != nil {
		return item, err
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

func (p *Parser) parseProjectionTarget(item *ProjectionItem) error {
	cur := p.current()
	switch {
	case isAggregateToken(cur.Type):
		return p.parseAggregateProjection(item, cur)
	case cur.Type == TokenIdent && p.peek().Type == TokenLParen:
		if _, ok := canonicalScalarFuncName(cur.Value); ok {
			sf, err := p.parseScalarFuncExpr()
			if err != nil {
				return err
			}
			item.Scalar = sf
			item.Expression = formatScalarFuncExpr(sf)
			return nil
		}
		if _, ok := canonicalListPredicateKind(cur.Value); ok {
			lp, err := p.parseListPredicateExpr()
			if err != nil {
				return err
			}
			item.ListPredicate = lp
			item.Expression = formatListPredicateExpr(lp)
			return nil
		}
		return &UnsupportedFunctionError{
			Name:      cur.Value,
			Line:      cur.Line,
			Column:    cur.Column,
			Supported: supportedFunctionNames,
		}
	case isScalarLiteralToken(cur.Type):
		return p.parseLiteralProjection(item)
	case p.peek().Type == TokenDot:
		return p.parsePropertyProjection(item)
	case cur.Type == TokenIdent:
		item.Variable = cur.Value
		item.Expression = cur.Value
		p.advance()
		return nil
	default:
		return fmt.Errorf("%s: line %d, column %d: invalid projection expression %q",
			ErrCodeZPARQLSyntaxError, cur.Line, cur.Column, cur.Value)
	}
}

func isAggregateToken(tt TokenType) bool {
	return tt == TokenCount || tt == TokenCollect || tt == TokenMin || tt == TokenMax || tt == TokenSum || tt == TokenAvg
}

func (p *Parser) parseAggregateProjection(item *ProjectionItem, cur Token) error {
	item.Aggregate = strings.ToUpper(cur.Value)
	p.advance()
	if _, err := p.expect(TokenLParen, "'(' after aggregate function"); err != nil {
		return err
	}

	switch {
	case p.current().Type == TokenStar:
		if item.Aggregate == "SUM" || item.Aggregate == "AVG" {
			return fmt.Errorf("%s: line %d, column %d: %s cannot be used with '*'",
				ErrCodeZPARQLSyntaxError, p.current().Line, p.current().Column, item.Aggregate)
		}
		item.Expression = "*"
		p.advance()
	case p.peek().Type == TokenDot:
		if err := p.parsePropertyProjection(item); err != nil {
			return err
		}
	case p.current().Type == TokenIdent:
		item.Variable = p.current().Value
		item.Expression = item.Variable
		p.advance()
	}

	_, err := p.expect(TokenRParen, "')' to close aggregate function")
	return err
}

func (p *Parser) parsePropertyProjection(item *ProjectionItem) error {
	prop, err := p.parsePropertyRef()
	if err != nil {
		return err
	}
	item.Variable = prop.Variable
	item.Property = prop.Field
	item.Expression = fmt.Sprintf("%s.%s", prop.Variable, prop.Field)
	return nil
}

func isScalarLiteralToken(tt TokenType) bool {
	return tt == TokenString || tt == TokenNumber || tt == TokenBool || tt == TokenNull
}

func literalProjectionExpression(tok Token) string {
	if tok.Type == TokenString {
		return strconv.Quote(tok.Value)
	}
	return tok.Value
}

func validProjectionNumber(value string) bool {
	i := 0
	if i < len(value) && value[i] == '-' {
		i++
	}
	digits := 0
	for i < len(value) && value[i] >= '0' && value[i] <= '9' {
		i++
		digits++
	}
	if digits == 0 {
		return false
	}
	if i == len(value) {
		return true
	}
	if value[i] != '.' {
		return false
	}
	i++
	fraction := 0
	for i < len(value) && value[i] >= '0' && value[i] <= '9' {
		i++
		fraction++
	}
	return fraction > 0 && i == len(value)
}

func (p *Parser) parseLiteralProjection(item *ProjectionItem) error {
	tok := p.current()
	if tok.Type == TokenNumber && !validProjectionNumber(tok.Value) {
		return fmt.Errorf("%s: line %d, column %d: malformed literal projection %q",
			ErrCodeZPARQLSyntaxError, tok.Line, tok.Column, tok.Value)
	}
	value, err := p.parseLiteralValue()
	if err != nil {
		return fmt.Errorf("%s: line %d, column %d: malformed literal projection %q: %w",
			ErrCodeZPARQLSyntaxError, tok.Line, tok.Column, tok.Value, err)
	}
	item.IsLiteral = true
	item.Literal = value
	item.Expression = literalProjectionExpression(tok)
	return nil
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

func canonicalScalarFuncName(name string) (string, bool) {
	switch strings.ToLower(name) {
	case "tolower":
		return "toLower", true
	case "toupper":
		return "toUpper", true
	case "trim":
		return "trim", true
	case "size":
		return "size", true
	default:
		return "", false
	}
}

func canonicalListPredicateKind(name string) (string, bool) {
	switch strings.ToLower(name) {
	case "any":
		return "ANY", true
	case "all":
		return "ALL", true
	case "none":
		return "NONE", true
	case "single":
		return "SINGLE", true
	default:
		return "", false
	}
}

func (p *Parser) parseScalarFuncExpr() (*ScalarFuncExpr, error) {
	tok := p.advance()
	name, _ := canonicalScalarFuncName(tok.Value)
	if _, err := p.expect(TokenLParen, "'(' after "+name); err != nil {
		return nil, err
	}
	if p.current().Type == TokenRParen {
		return nil, fmt.Errorf("%s: line %d, column %d: %s requires one argument",
			ErrCodeZPARQLSyntaxError, tok.Line, tok.Column, name)
	}
	arg, err := p.parseScalarFuncArg()
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(TokenRParen, "')' to close "+name); err != nil {
		return nil, err
	}
	return &ScalarFuncExpr{Name: name, Arg: arg}, nil
}

func (p *Parser) parseScalarFuncArg() (ScalarFuncArg, error) {
	cur := p.current()
	if cur.Type == TokenIdent && p.peek().Type == TokenLParen {
		if _, ok := canonicalScalarFuncName(cur.Value); ok {
			nested, err := p.parseScalarFuncExpr()
			if err != nil {
				return ScalarFuncArg{}, err
			}
			return ScalarFuncArg{Nested: nested}, nil
		}
		return ScalarFuncArg{}, &UnsupportedFunctionError{
			Name:      cur.Value,
			Line:      cur.Line,
			Column:    cur.Column,
			Supported: supportedFunctionNames,
		}
	}
	switch cur.Type {
	case TokenString, TokenNumber, TokenBool, TokenNull, TokenLBracket:
		lit, err := p.parseLiteralValue()
		if err != nil {
			return ScalarFuncArg{}, err
		}
		return ScalarFuncArg{Literal: lit, IsLiteral: true}, nil
	}
	if p.peek().Type == TokenDot {
		prop, err := p.parsePropertyRef()
		if err != nil {
			return ScalarFuncArg{}, err
		}
		return ScalarFuncArg{Variable: prop.Variable, Property: prop.Field}, nil
	}
	if cur.Type == TokenIdent {
		p.advance()
		return ScalarFuncArg{Variable: cur.Value}, nil
	}
	return ScalarFuncArg{}, fmt.Errorf("%s: line %d, column %d: invalid function argument %q",
		ErrCodeZPARQLSyntaxError, cur.Line, cur.Column, cur.Value)
}

func (p *Parser) parseListPredicateExpr() (*ListPredicateExpr, error) {
	tok := p.advance()
	kind, _ := canonicalListPredicateKind(tok.Value)
	lowerKind := strings.ToLower(kind)
	if _, err := p.expect(TokenLParen, "'(' after "+lowerKind); err != nil {
		return nil, err
	}
	varTok, err := p.expect(TokenIdent, "loop variable in "+lowerKind)
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(TokenIn, "IN after loop variable in "+lowerKind); err != nil {
		return nil, err
	}
	listArg, err := p.parseScalarFuncArg()
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(TokenWhere, "WHERE in "+lowerKind); err != nil {
		return nil, err
	}
	prevListVar := p.listVars[varTok.Value]
	prevWhereRefs := p.whereRefs
	p.listVars[varTok.Value] = true
	p.whereRefs = true
	whereExpr, err := p.parseBooleanExpr()
	if prevListVar {
		p.listVars[varTok.Value] = true
	} else {
		delete(p.listVars, varTok.Value)
	}
	p.whereRefs = prevWhereRefs
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(TokenRParen, "')' to close "+lowerKind); err != nil {
		return nil, err
	}
	return &ListPredicateExpr{
		Kind:     kind,
		Variable: varTok.Value,
		List:     listArg,
		Where:    whereExpr,
	}, nil
}

func formatScalarFuncArg(arg ScalarFuncArg) string {
	if arg.Nested != nil {
		return formatScalarFuncExpr(arg.Nested)
	}
	if arg.IsLiteral {
		return fmt.Sprintf("%v", arg.Literal)
	}
	if arg.Property != "" {
		return arg.Variable + "." + arg.Property
	}
	return arg.Variable
}

func formatScalarFuncExpr(sf *ScalarFuncExpr) string {
	if sf == nil {
		return ""
	}
	return sf.Name + "(" + formatScalarFuncArg(sf.Arg) + ")"
}

func formatListPredicateExpr(lp *ListPredicateExpr) string {
	if lp == nil {
		return ""
	}
	return strings.ToLower(lp.Kind) + "(" + lp.Variable + " IN " + formatScalarFuncArg(lp.List) + ")"
}
