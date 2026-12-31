// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"strings"

	"github.com/apmckinlay/gsuneido/compile/ast"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
)

func DoAction(th *Thread, ut *db19.UpdateTran, action string) int {
	a := ParseAction(action, ut, th.Sviews())
	return a.execute(th, ut)
}

//-------------------------------------------------------------------

type insertRecordAction struct {
	record *SuRecord
	query  Query
}

func (a *insertRecordAction) String() string {
	return "insert " + a.record.Show() + " into " + String(a.query)
}

func (a *insertRecordAction) execute(th *Thread, ut *db19.UpdateTran) int {
	a.query.SetTran(ut)
	rec := a.record.ToRecord(th, a.query.Header())
	a.query.Output(th, rec)
	return 1
}

//-------------------------------------------------------------------

// NOTE: doesn't execute rules or output _deps,
// except for rules that are the target of an extend forward (e.g. x = rule)
// because a PackForward must not be stored in the database.

type insertQueryAction struct {
	query Query
	table string
}

func (a *insertQueryAction) String() string {
	return "insert " + String(a.query) + " into " + a.table
}

func (a *insertQueryAction) execute(th *Thread, ut *db19.UpdateTran) int {
	qr, _, _ := Setup(th, a.query, ReadMode, ut)
	hdr := qr.Header()
	fields := ut.GetSchema(a.table).Columns
	tran := MakeSuTran(ut)
	n := 0
	for row := qr.Get(th, Next); !row.Eof(); row = qr.Get(th, Next) {
		var rb RecordBuilder
		var tsField string
		for _, f := range fields {
			if f == "-" || strings.HasSuffix(f, "_deps") {
				rb.AddRaw("")
			} else if strings.HasSuffix(f, "_TS") {
				if tsField != "" {
					panic("multiple _TS fields not supported")
				}
				rb.Add(th.Timestamp())
			} else {
				raw := row.GetRaw(hdr, f)
				if PackedIsForward(raw) {
					raw = row.GetRawVal(hdr, f, th, tran)
				}
				rb.AddRaw(raw)
			}
		}
		rec := rb.Trim().Build()
		ut.Output(th, a.table, rec)
		n++
	}
	return n
}

//-------------------------------------------------------------------

type updateAction struct {
	query Query
	cols  []string
	exprs []ast.Expr
}

func (a *updateAction) String() string {
	var sb strings.Builder
	sb.WriteString("update ")
	sb.WriteString(String(a.query))
	sb.WriteString(" set ")
	sep := ""
	for i := range a.cols {
		sb.WriteString(sep)
		sb.WriteString(a.cols[i])
		sb.WriteString(" = ")
		sb.WriteString(a.exprs[i].String())
		sep = ", "
	}
	return sb.String()
}

func (a *updateAction) execute(th *Thread, ut *db19.UpdateTran) int {
	q := SetupKey(th, a.query, UpdateMode, ut)
	table := q.Updateable()
	if table == "" {
		panic("update: query not updateable")
	}
	hdr := q.Header()
	tran := MakeSuTran(ut)
	ctx := ast.RowContext{Th: th, Tran: tran, Hdr: hdr}
	n := 0
	prev := uint64(0)
	for row := q.Get(th, Next); !row.Eof(); row = q.Get(th, Next) {
		// avoid getting stuck on the same record
		off := db19.RecToOff(ut.GetStore(), row.Get(0))
		if off == prev {
			continue
		}
		ctx.Row = row
		r := SuRecordFromRow(row, hdr, table, tran, off)
		for i, col := range a.cols {
			r.Put(th, StrVal(col), a.exprs[i].Eval(&ctx))
		}
		newrec := r.ToRecord(th, hdr)
		prev = ut.Update(th, table, off, newrec)
		n++
	}
	return n
}

//-------------------------------------------------------------------

type deleteAction struct {
	query Query
}

func (a *deleteAction) String() string {
	return "delete " + String(a.query)
}

func (a *deleteAction) execute(th *Thread, ut *db19.UpdateTran) int {
	//TODO optimize deleting all records of table (but still check foreign keys)
	q, _, _ := Setup(th, a.query, UpdateMode, ut)
	table := q.Updateable()
	if table == "" {
		panic("delete: query not updateable")
	}
	n := 0
	prev := uint64(0)
	for row := q.Get(th, Next); !row.Eof(); row = q.Get(th, Next) {
		off := db19.RecToOff(ut.GetStore(), row.Get(0))
		if off == prev {
			continue
		}
		prev = off
		ut.Delete(th, table, off)
		n++
	}
	return n
}
