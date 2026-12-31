package traversal

import (
	"fmt"
	"strings"
)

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
