// Package sql parses the supported SQL subset (CREATE TABLE, CREATE INDEX,
// INSERT, SELECT, UPDATE, DELETE, EXPLAIN SELECT) into statement structs.
package sql

import (
	"errors"
	"strconv"
	"strings"

	"dbonthego/internal/types"
)

// Parser is a hand-written recursive-descent parser over one input string.
type Parser struct {
	buf string
	pos int
}

// NewParser returns a parser positioned at the start of s.
func NewParser(s string) Parser {
	return Parser{buf: s}
}

// StmtSelect is a SELECT statement. Cols == nil means SELECT * (all columns);
// Conds == nil means no WHERE.
type StmtSelect struct {
	Table string
	Cols  []string
	Conds []types.Cond
}

// StmtCreateIndex is a CREATE INDEX statement on a single column.
type StmtCreateIndex struct {
	Name  string
	Table string
	Col   string
}

// StmtExplain is an EXPLAIN SELECT statement.
type StmtExplain struct {
	Sel *StmtSelect
}

// NamedCell is a column assignment (column = value).
type NamedCell struct {
	Column string
	Value  types.Cell
}

// StmtCreateTable is a CREATE TABLE statement.
type StmtCreateTable struct {
	Table string
	Cols  []types.Column
	PKey  []string
}

// StmtInsert is an INSERT statement with one or more rows.
type StmtInsert struct {
	Table string
	Rows  [][]types.Cell
}

// StmtUpdate is an UPDATE statement; Keys are equality conditions on the
// primary key and Value the assignments.
type StmtUpdate struct {
	Table string
	Keys  []types.Cond
	Value []NamedCell
}

// StmtDelete is a DELETE statement; Keys are equality conditions on the
// primary key.
type StmtDelete struct {
	Table string
	Keys  []types.Cond
}

func isSpace(ch byte) bool {
	switch ch {
	case '\t', '\n', '\v', '\f', '\r', ' ':
		return true
	}
	return false
}

func isAlpha(ch byte) bool {
	return 'a' <= (ch|32) && (ch|32) <= 'z'
}
func isDigit(ch byte) bool {
	return '0' <= ch && ch <= '9'
}

// IsNameStart reports whether ch can start an identifier.
func IsNameStart(ch byte) bool {
	return isAlpha(ch) || ch == '_'
}

// IsNameContinue reports whether ch can continue an identifier.
func IsNameContinue(ch byte) bool {
	return isAlpha(ch) || isDigit(ch) || ch == '_'
}
func isSeparator(ch byte) bool {
	return ch < 128 && !IsNameContinue(ch)
}

func (p *Parser) skipSpaces() {
	for p.pos < len(p.buf) && isSpace(p.buf[p.pos]) {
		p.pos += 1
	}
}

func (p *Parser) tryKeyword(kws ...string) bool {
	save := p.pos
	for _, kw := range kws {
		p.skipSpaces()
		if !(p.pos+len(kw) <= len(p.buf) && strings.EqualFold(p.buf[p.pos:p.pos+len(kw)], kw)) {
			p.pos = save
			return false
		}
		if p.pos+len(kw) < len(p.buf) && !isSeparator(p.buf[p.pos+len(kw)]) {
			p.pos = save
			return false
		}
		p.pos += len(kw)
	}
	return true
}

func (p *Parser) tryPunctuation(tok string) bool {
	p.skipSpaces()
	if !(p.pos+len(tok) <= len(p.buf) && p.buf[p.pos:p.pos+len(tok)] == tok) {
		return false
	}
	p.pos += len(tok)
	return true
}

func (p *Parser) tryName() (string, bool) {
	p.skipSpaces()
	start, curr := p.pos, p.pos
	if !(curr < len(p.buf) && IsNameStart(p.buf[curr])) {
		return "", false
	}

	curr++
	for curr < len(p.buf) && IsNameContinue(p.buf[curr]) {
		curr++
	}
	p.pos = curr
	return p.buf[start:curr], true
}

func (p *Parser) parseValue(out *types.Cell) error {
	p.skipSpaces()
	if p.pos >= len(p.buf) {
		return errors.New("expect value")
	}
	ch := p.buf[p.pos]
	if ch == '"' || ch == '\'' {
		return p.parseString(out)
	} else if isDigit(ch) || ch == '-' || ch == '+' {
		return p.parseInt(out)
	} else {
		return errors.New("expect value")
	}
}

func (p *Parser) parseString(out *types.Cell) error {
	quote := p.buf[p.pos]
	curr := p.pos + 1
	for curr < len(p.buf) {
		ch := p.buf[curr]
		switch ch {
		case '\\':
			curr++
			if curr < len(p.buf) && (p.buf[curr] == '\'' || p.buf[curr] == '"') {
				out.Str = append(out.Str, p.buf[curr])
				curr++
			} else {
				return errors.New("bad escape")
			}
		case quote:
			out.Type = types.TypeStr
			p.pos = curr + 1
			return nil
		default:
			out.Str = append(out.Str, p.buf[curr])
			curr++
		}
	}
	return errors.New("string is not terminated")
}

func (p *Parser) parseInt(out *types.Cell) (err error) {
	start, curr := p.pos, p.pos
	if p.buf[curr] == '-' || p.buf[curr] == '+' {
		curr++
	}

	for curr < len(p.buf) && isDigit(p.buf[curr]) {
		curr++
	}

	if out.I64, err = strconv.ParseInt(p.buf[start:curr], 10, 64); err != nil {
		return err
	}
	out.Type = types.TypeI64
	p.pos = curr
	return nil
}

func (p *Parser) parseEqual(out *NamedCell) error {
	var ok bool
	out.Column, ok = p.tryName()
	if !ok {
		return errors.New("expect column")
	}
	if !p.tryPunctuation("=") {
		return errors.New("expect =")
	}
	return p.parseValue(&out.Value)
}

func (p *Parser) parseCond(out *types.Cond) error {
	var ok bool
	out.Column, ok = p.tryName()
	if !ok {
		return errors.New("expect column")
	}
	switch {
	case p.tryPunctuation("<="):
		out.Op = types.OpLe
	case p.tryPunctuation(">="):
		out.Op = types.OpGe
	case p.tryPunctuation("<"):
		out.Op = types.OpLt
	case p.tryPunctuation(">"):
		out.Op = types.OpGt
	case p.tryPunctuation("="):
		out.Op = types.OpEq
	default:
		return errors.New("expect comparison operator")
	}
	return p.parseValue(&out.Value)
}

func (p *Parser) parseSelect(out *StmtSelect) error {
	if !p.tryPunctuation("*") {
		for {
			if len(out.Cols) > 0 && !p.tryPunctuation(",") {
				break
			}
			name, ok := p.tryName()
			if !ok {
				return errors.New("expect column")
			}
			out.Cols = append(out.Cols, name)
		}
	}
	if !p.tryKeyword("FROM") {
		return errors.New("expect FROM")
	}
	var ok bool
	if out.Table, ok = p.tryName(); !ok {
		return errors.New("expect table name")
	}
	return p.parseWhere(&out.Conds, true)
}

// parseWhere parses `WHERE cond {AND cond} ;`. If optional, a bare `;` is accepted.
func (p *Parser) parseWhere(out *[]types.Cond, optional bool) error {
	if !p.tryKeyword("WHERE") {
		if optional && p.tryPunctuation(";") {
			return nil
		}
		return errors.New("expect WHERE")
	}
	for {
		cond := types.Cond{}
		if err := p.parseCond(&cond); err != nil {
			return err
		}
		*out = append(*out, cond)
		if p.tryKeyword("AND") {
			continue
		}
		if !p.tryPunctuation(";") {
			return errors.New("expect AND or ;")
		}
		return nil
	}
}

// CheckEqOnly rejects any condition whose operator is not =.
func CheckEqOnly(conds []types.Cond) error {
	for _, c := range conds {
		if c.Op != types.OpEq {
			return errors.New("only = is allowed in UPDATE/DELETE WHERE")
		}
	}
	return nil
}

func (p *Parser) parseCommaList(item func() error) error {
	if !p.tryPunctuation("(") {
		return errors.New("expect (")
	}
	comma := false
	for !p.tryPunctuation(")") {
		if comma && !p.tryPunctuation(",") {
			return errors.New("expect comma")
		}
		comma = true
		if err := item(); err != nil {
			return err
		}
	}
	return nil
}

func (p *Parser) parseNameItem(out *[]string) error {
	name, ok := p.tryName()
	if !ok {
		return errors.New("expect name")
	}
	*out = append(*out, name)
	return nil
}

func (p *Parser) parseCreateTableItem(out *StmtCreateTable) error {
	if p.tryKeyword("PRIMARY", "KEY") {
		return p.parseCommaList(func() error { return p.parseNameItem(&out.PKey) })
	}

	var ok bool
	col := types.Column{}
	if col.Name, ok = p.tryName(); !ok {
		return errors.New("expect column name")
	}

	kind, ok := p.tryName()
	if !ok {
		return errors.New("expect column type")
	}

	switch kind {
	case "int64":
		col.Type = types.TypeI64
	case "string":
		col.Type = types.TypeStr
	default:
		return errors.New("unknown column type " + kind)
	}
	out.Cols = append(out.Cols, col)
	return nil
}

func (p *Parser) parseCreateTable(out *StmtCreateTable) error {
	var ok bool
	if out.Table, ok = p.tryName(); !ok {
		return errors.New("expect table name")
	}

	err := p.parseCommaList(func() error { return p.parseCreateTableItem(out) })
	if err != nil {
		return err
	}

	if !p.tryPunctuation(";") {
		return errors.New("expect ;")
	}
	return nil
}

func (p *Parser) parseValueItem(out *[]types.Cell) error {
	cell := types.Cell{}
	if err := p.parseValue(&cell); err != nil {
		return err
	}
	*out = append(*out, cell)
	return nil
}

func (p *Parser) parseInsert(out *StmtInsert) error {
	var ok bool
	if out.Table, ok = p.tryName(); !ok {
		return errors.New("expect table name")
	}

	if !p.tryKeyword("VALUES") {
		return errors.New("expect values")
	}

	for {
		var row []types.Cell
		if err := p.parseCommaList(func() error { return p.parseValueItem(&row) }); err != nil {
			return err
		}
		out.Rows = append(out.Rows, row)
		if !p.tryPunctuation(",") {
			break
		}
	}

	if !p.tryPunctuation(";") {
		return errors.New("expect ;")
	}
	return nil
}

func (p *Parser) parseUpdate(out *StmtUpdate) error {
	var ok bool
	if out.Table, ok = p.tryName(); !ok {
		return errors.New("expect table name")
	}

	if !p.tryKeyword("SET") {
		return errors.New("expect SET")
	}

	for !p.tryKeyword("WHERE") {
		expr := NamedCell{}
		if len(out.Value) > 0 && !p.tryPunctuation(",") {
			return errors.New("expect ;")
		}

		if err := p.parseEqual(&expr); err != nil {
			return err
		}

		out.Value = append(out.Value, expr)
	}

	if len(out.Value) == 0 {
		return errors.New("expect assignment list")
	}

	p.pos -= len("WHERE")
	if err := p.parseWhere(&out.Keys, false); err != nil {
		return err
	}
	return CheckEqOnly(out.Keys)
}

func (p *Parser) parseDelete(out *StmtDelete) error {
	var ok bool
	if out.Table, ok = p.tryName(); !ok {
		return errors.New("expect table name")
	}
	if err := p.parseWhere(&out.Keys, false); err != nil {
		return err
	}
	return CheckEqOnly(out.Keys)
}

func (p *Parser) parseCreateIndex(out *StmtCreateIndex) error {
	var ok bool
	if out.Name, ok = p.tryName(); !ok {
		return errors.New("expect index name")
	}
	if !p.tryKeyword("ON") {
		return errors.New("expect ON")
	}
	if out.Table, ok = p.tryName(); !ok {
		return errors.New("expect table name")
	}
	var cols []string
	if err := p.parseCommaList(func() error { return p.parseNameItem(&cols) }); err != nil {
		return err
	}
	if len(cols) != 1 {
		return errors.New("index must have exactly one column")
	}
	out.Col = cols[0]
	if !p.tryPunctuation(";") {
		return errors.New("expect ;")
	}
	return nil
}

// ParseStmt parses one statement and returns a pointer to its Stmt* struct.
func (p *Parser) ParseStmt() (out interface{}, err error) {
	if p.tryKeyword("SELECT") {
		stmt := &StmtSelect{}
		err = p.parseSelect(stmt)
		out = stmt
	} else if p.tryKeyword("EXPLAIN") {
		if !p.tryKeyword("SELECT") {
			return nil, errors.New("EXPLAIN expects SELECT")
		}
		sel := &StmtSelect{}
		err = p.parseSelect(sel)
		out = &StmtExplain{Sel: sel}
	} else if p.tryKeyword("CREATE", "INDEX") {
		stmt := &StmtCreateIndex{}
		err = p.parseCreateIndex(stmt)
		out = stmt
	} else if p.tryKeyword("CREATE", "TABLE") {
		stmt := &StmtCreateTable{}
		err = p.parseCreateTable(stmt)
		out = stmt
	} else if p.tryKeyword("INSERT", "INTO") {
		stmt := &StmtInsert{}
		err = p.parseInsert(stmt)
		out = stmt
	} else if p.tryKeyword("UPDATE") {
		stmt := &StmtUpdate{}
		err = p.parseUpdate(stmt)
		out = stmt
	} else if p.tryKeyword("DELETE", "FROM") {
		stmt := &StmtDelete{}
		err = p.parseDelete(stmt)
		out = stmt
	} else {
		err = errors.New("unknown statement")
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

// IsEnd reports whether only whitespace remains.
func (p *Parser) IsEnd() bool {
	p.skipSpaces()
	return p.pos >= len(p.buf)
}
