// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"strings"

	"github.com/apmckinlay/gsuneido/core/types"
)

// SuQueryCursor ----------------------------------------------------

// ISuQueryCursor is the common interface to SuQuery and SuCursor
type ISuQueryCursor interface {
	Close()
	Columns() Value
	Keys() Value
	Order() Value
	Rewind()
	RuleColumns() Value
	StartTiming()
	Strategy(formatted bool) Value
	Tree() Value
}

// SuQueryCursor is the common base for SuQuery and SuCursor
type SuQueryCursor struct {
	ckActive func()
	iqc      IQueryCursor
	query    string
	eof      Dir
	closed   bool
}

var _ ISuQueryCursor = (*SuQueryCursor)(nil)

func (qc *SuQueryCursor) Columns() Value {
	qc.ckActive()
	hdr := qc.iqc.Header()
	ob := &SuObject{}
	for _, col := range hdr.Columns {
		if !strings.HasSuffix(col, "_deps") {
			ob.Add(StrVal(col))
		}
	}
	return ob
}

func (qc *SuQueryCursor) Keys() Value {
	qc.ckActive()
	return SuObjectOfStrs(qc.iqc.Keys())
}

func (qc *SuQueryCursor) Order() Value {
	qc.ckActive()
	return SuObjectOfStrs(qc.iqc.Order())
}

func (qc *SuQueryCursor) Rewind() {
	qc.ckActive()
	qc.iqc.Rewind()
	qc.eof = 0
}

func (qc *SuQueryCursor) RuleColumns() Value {
	qc.ckActive()
	hdr := qc.iqc.Header()
	ob := &SuObject{}
	for _, col := range hdr.Rules() {
		ob.Add(StrVal(col))
	}
	return ob
}

func (qc *SuQueryCursor) Strategy(formatted bool) Value {
	qc.ckActive()
	return StrVal(qc.iqc.Strategy(formatted))
}

func (qc *SuQueryCursor) StartTiming() {
	qc.ckActive()
	qc.iqc.StartTiming()
}

func (qc *SuQueryCursor) Tree() Value {
	qc.ckActive()
	return qc.iqc.Tree()
}

func (qc *SuQueryCursor) Close() {
	qc.ckActive()
	qc.closed = true
	qc.iqc.Close()
}

// SuQuery ------------------------------------------------------------

type SuQuery struct {
	ValueBase[SuQuery]
	tran *SuTran
	SuQueryCursor
	asofCount int // the tran.asofCount when the query was created
}

func NewSuQuery(th *Thread, tran *SuTran, query string, iquery IQuery) *SuQuery {
	q := &SuQuery{tran: tran, query: query, iqc: iquery,
		asofCount: tran.asofCount}
	q.SuQueryCursor.ckActive = q.ckActive
	return q
}

var _ Value = (*SuQuery)(nil)

func (q *SuQuery) Equal(other any) bool {
	return q == other
}

func (*SuQuery) Type() types.Type {
	return types.Query
}

func (q *SuQuery) String() string {
	return "Query('" + q.query + "')"
}

func (*SuQuery) SetConcurrent() {
	// FIXME
}

// QueryMethods is initialized by the builtin package
var QueryMethods Methods

func (q *SuQuery) Lookup(_ *Thread, method string) Value {
	//FIXME concurrency
	// if q.owner != th {
	// 	panic("can't use a query from a different thread")
	// }
	return QueryMethods[method]
}

// GetRec sticks at eof unidirectionally
// i.e. if you hit eof going Next, additional Next will return False
// or if you hit eof going Prev, additional Prev will return False
// but Prev after hitting eof going Next will return the last record
// and Next after hitting eof going Prev will return the first record
func (q *SuQuery) GetRec(th *Thread, dir Dir) Value {
	q.ckActive()
	// not in ckActive because Close should still work
	if q.asofCount != q.tran.asofCount {
		panic("can't read from query after transaction.Asof change")
	}
	if dir == q.eof {
		return False
	}
	row, table, off := q.iqc.(IQuery).Get(th, dir)
	if row.Eof() {
		q.eof = dir
		return False
	}
	q.eof = 0
	return SuRecordFromRow(row, q.iqc.Header(), table, q.tran, off)
}

func (q *SuQuery) Output(th *Thread, ob Container) {
	q.ckActive()
	rec := ob.ToRecord(th, q.iqc.Header())
	q.iqc.(IQuery).Output(th, rec)
}

func (q *SuQuery) ckActive() {
	q.tran.ckActive()
	if q.closed {
		panic("can't use closed query")
	}
}

func (q *SuQuery) Tree() Value {
	return q.iqc.Tree()
}

// SuCursor ---------------------------------------------------------

type SuCursor struct {
	ValueBase[SuCursor]
	SuQueryCursor
}

func NewSuCursor(th *Thread, query string, icursor ICursor) *SuCursor {
	q := &SuCursor{query: query, iqc: icursor}
	q.SuQueryCursor.ckActive = q.ckActive
	return q
}

func (q *SuCursor) Equal(other any) bool {
	return q == other
}

func (*SuCursor) Type() types.Type {
	return types.Cursor
}

func (q *SuCursor) String() string {
	return "Cursor('" + q.query + "')"
}

func (*SuCursor) SetConcurrent() {
	// FIXME
}

// CursorMethods is initialized by the builtin package
var CursorMethods Methods

func (q *SuCursor) Lookup(_ *Thread, method string) Value {
	if f, ok := CursorMethods[method]; ok {
		return f
	}
	return QueryMethods[method]
}

func (q *SuCursor) GetRec(th *Thread, tran *SuTran, dir Dir) Value {
	tran.ckActive()
	q.ckActive()
	if dir == q.eof {
		return False
	}
	row, table, off := q.iqc.(ICursor).Get(th, tran.itran, dir)
	if row.Eof() {
		q.eof = dir
		return False
	}
	q.eof = 0
	return SuRecordFromRow(row, q.iqc.Header(), table, tran, off)
}

func (q *SuCursor) ckActive() {
	if q.closed {
		panic("can't use closed cursor")
	}
}
