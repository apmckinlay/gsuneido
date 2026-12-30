// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package dbms

import (
	"fmt"
	"strings"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/core/trace"
	"github.com/apmckinlay/gsuneido/db19"
	qry "github.com/apmckinlay/gsuneido/dbms/query"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/set"
	"github.com/apmckinlay/gsuneido/util/str"
)

type Sels = qry.Sels

var slow = map[Dir]int{Only: 100, Any: 2000}

// slowLimit returns the number of records read before a get is slow.
// Reading by the first (physical) index is faster,
// so it is allowed twice as many.
func slowLimit(dir Dir, firstIndex bool) int {
	if firstIndex {
		return 2 * slow[dir]
	}
	return slow[dir]
}

func get(th *Thread, tran qry.QueryTran, args Value, dir Dir) (Row, *Header, string, uint64) {
	defer UseMainSuneido(th)()

	// for dir == Strat
	// if the query has a sort, assume QueryFirst or QueryLast
	// if the query does not have a sort, assume Query1 or QueryEmpty?

	ob := args.(*SuObject)
	query := getQuery(ob)
	if dir == Only || dir == Any ||
		(dir == Strat && qry.GetSort(query) == "") {
		query = qry.StripSort(query)
		if row, hdr, s, ok := fastGet(th, tran, query, ob, dir); ok {
			var off uint64
			if !row.Eof() {
				off = db19.RecToOff(tran.GetStore(), row.Get(0))
			}
			return row, hdr, s, off
		}
	}
	if where := getWhere(ob); where != "" {
		// need a newline in case the query ends with //comment
		query += "\n" + where
	}
	q := qry.ParseQuery(query, tran, th.Sviews())
	qs, sorted := q.(*qry.Sort)
	if dir == Only || dir == Any {
		if sorted {
			q = qs.Source() // remove sort
		}
	} else if !sorted && dir != Strat &&
		!strings.Contains(query, "CHECKQUERY SUPPRESS: SORT REQUIRED") {
		panic("QueryFirst and QueryLast require sort")
	}

	qry.UnionRuleWarning(query, q)
	q, fixcost, varcost := qry.Setup1(th, q, qry.ReadMode, tran)
	qry.Warnings(query, q)
	if dir == Strat {
		n, _ := q.Nrows()
		return existsRow, existsHdr, fmt.Sprint(qry.Strategy(q), "\n",
			"[nrecs~ ", trace.Number(n),
			" cost~ ", trace.Number(fixcost+varcost), "]"), 0
	}
	trace.Query.Println(dir, fixcost+varcost, "-", query)
	d := dir
	if dir == Only || dir == Any {
		d = Next
	}
	row := q.Get(th, d)
	if dir == Only || dir == Any {
		if w, ok := q.(*qry.Where); ok &&
			w.InCount() > slowLimit(dir, w.FirstIndex()) {
			Warning(dir, "slow:", w.InCount(), query)
		}
	}
	if row.Eof() {
		return Row{}, nil, "", 0
	} else if dir == Any {
		return existsRow, existsHdr, "", 0
	}
	if dir == Only && !single(q) && !q.Get(th, Next).Eof() {
		panic("Query1 not unique: " + query)
	}
	return row, q.Header(), q.Updateable(), db19.RecToOff(tran.GetStore(), row.Get(0))
}

var existsRow = NewRow("\x00")
var existsHdr = SimpleHeader([]string{"x"})

func getQuery(ob *SuObject) string {
	if ob.ListSize() >= 1 {
		return ToStr(ob.ListGet(0))
	} else if q := ob.NamedGet(StrVal("query")); q != nil {
		return ToStr(q)
	}
	return ""
}

// fastGet returns ok=false to indicate it was not applicable.
// When ok is true the result is authoritative, even when no row was found
// (in which case hdr is nil, matching the normal path in get).
func fastGet(th *Thread, tran qry.QueryTran, query string, ob *SuObject, dir Dir) (row Row, hdr *Header, strarg string, ok bool) {
	strarg = query
	table := qry.JustTable(query)
	if table == "" || tran.GetView(table) != "" {
		return
	}
	tbl := qry.NewTable(tran, table)
	sels := make(Sels, 0, ob.NamedSize())
	fields := make([]string, 0, ob.NamedSize())
	iter := ob.Iter2(false, true)
	for k, v := iter(); v != nil; k, v = iter() {
		field := ToStr(k)
		if field == "query" {
			continue
		}
		sels = append(sels, qry.NewSel(field, Pack(v.(Packable))))
		fields = append(fields, field)
	}
	if !set.HasSubset(tbl.Columns(), fields) {
		// invalid named argument(s): let the normal path report the error
		// (it validates columns when building the where)
		return Row{}, nil, "", false
	}
	switch dir {
	case Strat:
		_, strarg, _ = getIndex(th, tran, tbl, sels, dir)
		if strarg == "" {
			return Row{}, nil, "", false
		}
		return existsRow, existsHdr, strarg, true
	case Only:
		row, hdr, ok = getLookup(th, tran, tbl, sels, dir)
		return
	case Any:
		row, hdr, ok = getExists(th, tran, tbl, sels, dir)
		return
	}
	panic(assert.ShouldNotReachHere())
}

func getLookup(th *Thread, tran qry.QueryTran, table *qry.Table, sels Sels, dir Dir) (row Row, hdr *Header, ok bool) {
	single, _, getfn := getIndex(th, tran, table, sels, dir)
	if getfn == nil {
		return Row{}, nil, false
	}
	row = getfn()
	if !row.Eof() && !single && !getfn().Eof() {
		panic("Query1 not unique")
	}
	if row.Eof() {
		// no row: handled, but no header, to match the normal path in get
		return Row{}, nil, true
	}
	return row, table.Header(), true
}

func getExists(th *Thread, tran qry.QueryTran, table *qry.Table, sels Sels, dir Dir) (row Row, hdr *Header, ok bool) {
	_, _, getfn := getIndex(th, tran, table, sels, dir)
	if getfn == nil {
		return Row{}, nil, false
	}
	row = getfn()
	if !row.Eof() {
		return existsRow, existsHdr, true
	}
	// no row: handled, but no header, to match the normal path in get
	return Row{}, nil, true
}

func getIndex(th *Thread, tran qry.QueryTran, table *qry.Table,
	sels Sels, dir Dir) (single bool, strat string,
	getfn func() Row) {
	st := qry.MakeSuTran(tran)
	hdr := table.Header()
	filter := func(osels Sels, row Row) Row {
		if !row.Eof() {
			rr := NewRowRec(row, hdr, th, st)
			for col, val := range osels.All() {
				if rr.GetRawVal(col) != val {
					return Row{}
				}
			}
		}
		return row
	}
	if len(sels) == 0 {
		indexes := table.Indexes()
		table.SetIndex(indexes[0], qry.ReadMode)
		strat = "no select: " + table.String()
		trace.QueryOpt.Println(dir, strat)
		return false, strat, func() Row {
			return table.Get(th, Next)
		}
	}
	if key := findKey(table.Keys(), sels); key != nil {
		// selecting on a key so only one record in the result
		table.SetIndex(key, qry.ReadMode)
		strat = "key: " + table.String()
		trace.QueryOpt.Println(dir, strat)
		isels, osels := qry.Split(false, sels, key)
		return true, strat, func() Row {
			return filter(osels, table.Lookup(th, isels))
		}
	}
	if idx := findUnique(table.UniqueIndexes(), sels); idx != nil {
		table.SetIndex(idx, qry.ReadMode)
		strat = "unique index: " + table.String()
		trace.QueryOpt.Println(dir, strat)
		isels, osels := qry.Split(false, sels, idx)
		return true, strat, func() Row {
			return filter(osels, table.Lookup(th, isels))
		}
	}
	if idx := findAll(table.Indexes(), sels); idx != nil {
		table.SetIndex(idx, qry.ReadMode)
		strat = "just index: " + table.String()
		trace.QueryOpt.Println(dir, strat)
		table.Select(sels)
		return false, strat, func() Row {
			return table.Get(th, Next)
		}
	}
	indexes := usableIndexes(table.Indexes(), sels)
	if len(indexes) == 0 {
		return
	}
	if len(indexes) == 1 {
		table.SetIndex(indexes[0], qry.ReadMode)
		strat = "only " + table.String()
		trace.QueryOpt.Println(dir, strat)
		table.Select(sels)
		return false, strat, func() Row {
			for n := 0; ; n++ {
				row := table.Get(th, Next)
				if row.Eof() || !filter(sels, row).Eof() {
					if n > slowLimit(dir, table.FirstIndex()) {
						Warning(dir, "slow:", n, table, formatFieldsVals(sels))
					}
					return row
				}
			}
		}
	}
	strat = "multiple indexes: " + table.Name()
	tables := make([]*qry.Table, len(indexes))
	for i, idx := range indexes {
		tables[i] = table.Clone()
		tables[i].SetIndex(idx, qry.ReadMode)
		tables[i].Select(sels)
		strat += " " + str.Join("(,)", idx)
	}
	var prevRow Row
	return false, strat, func() Row {
		// iterate the indexes in parallel
		for n := 0; ; n++ {
			for _, tbl := range tables {
				if tbl == nil {
					continue
				}
				row := tbl.Get(th, Next)
				if row.Eof() ||
					(!row.EqualRecs(prevRow) && !filter(sels, row).Eof()) {
					trace.QueryOpt.Println(dir, "multi", tbl)
					// not the first index limit, regardless of which finished,
					// because the other index(es) have also read n records
					if n > slowLimit(dir, false) {
						Warning(dir, "slow:", n, tbl, formatFieldsVals(sels))
					}
					prevRow = row
					return row
				}
			}
		}
	}
}

func findKey(keys [][]string, sels Sels) []string {
	for _, key := range keys {
		if selsSubset(sels, key) {
			return key
		}
	}
	return nil
}

// findUnique returns a unique index that is covered by the sels,
// with at least one non-empty value, so a Lookup is valid.
// Unique indexes allow multiple all-empty entries (via Fields2),
// so a Lookup with all empty values would not be unique.
func findUnique(indexes [][]string, sels Sels) []string {
	for _, idx := range indexes {
		if selsSubset(sels, idx) && !allEmpty(sels, idx) {
			return idx
		}
	}
	return nil
}

func allEmpty(sels Sels, idx []string) bool {
	for _, col := range idx {
		if val, ok := sels.Get(col); !ok || val != "" {
			return false
		}
	}
	return true
}

// findAll returns the first index that contains all the fields
func findAll(indexes [][]string, sels Sels) []string {
	for _, idx := range indexes {
		if len(idx) >= len(sels) && sels.ColsAre(idx[:len(sels)]) {
			return idx
		}
	}
	return nil
}

func usableIndexes(indexes [][]string, sels Sels) [][]string {
	var usable [][]string
	for _, idx := range indexes {
		if hasPrefix(idx, sels) {
			usable = append(usable, idx)
		}
	}
	return usable
}

func hasPrefix(idx []string, sels Sels) bool {
	return sels.HasCol(idx[0])
}

func selsSubset(sels Sels, cols []string) bool {
	if len(cols) > len(sels) {
		return false
	}
	for _, col := range cols {
		if !sels.HasCol(col) {
			return false
		}
	}
	return true
}

// getWhere builds a where for the named arguments.
// It should be eqivalent to builtin queryWhere
func getWhere(ob *SuObject) string {
	var sb strings.Builder
	sep := "where "
	iter := ob.Iter2(false, true)
	for k, v := iter(); v != nil; k, v = iter() {
		field := ToStr(k)
		if field == "query" {
			continue
		}
		sb.WriteString(sep)
		sep = "\nand "
		sb.WriteString(field)
		sb.WriteString(" is ")
		sb.WriteString(v.String())
	}
	return sb.String()
}

func formatFieldsVals(sels Sels) string {
	var sb strings.Builder
	first := true
	for col, val := range sels.All() {
		if !first {
			sb.WriteString(", ")
		}
		first = false
		sb.WriteString(col)
		sb.WriteString(": ")
		sb.WriteString(Unpack(val).String())
	}
	return sb.String()
}

func single(q qry.Query) bool {
	keys := q.Keys()
	return len(keys) == 1 && len(keys[0]) == 0
}
