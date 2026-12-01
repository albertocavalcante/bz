package mod

import (
	"errors"
	"strings"
)

// licenseExpr is a parsed SPDX license expression
// (https://spdx.github.io/spdx-spec/v2.3/SPDX-license-expressions/).
// A leaf has id set; otherwise kids are joined by and (AND) or OR.
type licenseExpr struct {
	id   string
	and  bool
	kids []*licenseExpr
}

func parseLicenseExpr(s string) (*licenseExpr, error) {
	p := &exprParser{tokens: strings.Fields(strings.NewReplacer("(", " ( ", ")", " ) ").Replace(s))}
	e, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.pos < len(p.tokens) {
		return nil, errors.New("unexpected " + p.tokens[p.pos])
	}
	return e, nil
}

type exprParser struct {
	tokens []string
	pos    int
}

func (p *exprParser) peekIs(word string) bool {
	return p.pos < len(p.tokens) && strings.EqualFold(p.tokens[p.pos], word)
}

func (p *exprParser) parseOr() (*licenseExpr, error) {
	return p.parseList("OR", false, p.parseAnd)
}

func (p *exprParser) parseAnd() (*licenseExpr, error) {
	return p.parseList("AND", true, p.parseAtom)
}

func (p *exprParser) parseList(op string, and bool, next func() (*licenseExpr, error)) (*licenseExpr, error) {
	first, err := next()
	if err != nil {
		return nil, err
	}
	kids := []*licenseExpr{first}
	for p.peekIs(op) {
		p.pos++
		k, err := next()
		if err != nil {
			return nil, err
		}
		kids = append(kids, k)
	}
	if len(kids) == 1 {
		return first, nil
	}
	return &licenseExpr{and: and, kids: kids}, nil
}

func (p *exprParser) parseAtom() (*licenseExpr, error) {
	if p.pos >= len(p.tokens) {
		return nil, errors.New("unexpected end of expression")
	}
	tok := p.tokens[p.pos]
	switch {
	case tok == "(":
		p.pos++
		e, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.pos >= len(p.tokens) || p.tokens[p.pos] != ")" {
			return nil, errors.New("missing )")
		}
		p.pos++
		return e, nil
	case tok == ")", strings.EqualFold(tok, "AND"), strings.EqualFold(tok, "OR"), strings.EqualFold(tok, "WITH"):
		return nil, errors.New("unexpected " + tok)
	}
	p.pos++
	id := tok
	if p.peekIs("WITH") {
		if p.pos+1 >= len(p.tokens) {
			return nil, errors.New("WITH needs an exception")
		}
		id += " WITH " + p.tokens[p.pos+1]
		p.pos += 2
	}
	return &licenseExpr{id: id}, nil
}

// satisfied reports whether the licensee can comply by choosing alternatives
// that all match: any branch of OR, every branch of AND.
func (e *licenseExpr) satisfied(match func(id string) bool) bool {
	if e.id != "" {
		return match(e.id)
	}
	for _, k := range e.kids {
		if k.satisfied(match) != e.and {
			return !e.and
		}
	}
	return e.and
}

// mentions reports whether any identifier in the expression matches,
// regardless of which alternative the licensee would choose.
func (e *licenseExpr) mentions(match func(id string) bool) bool {
	if e.id != "" {
		return match(e.id)
	}
	for _, k := range e.kids {
		if k.mentions(match) {
			return true
		}
	}
	return false
}
