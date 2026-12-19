// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query_test

import (
	"fmt"
	"hash/crc64"
	"testing"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/db19/stor"
	. "github.com/apmckinlay/gsuneido/dbms/query"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/exit"
	"github.com/apmckinlay/gsuneido/util/hacks"
	"github.com/apmckinlay/gsuneido/util/hash"
	"github.com/apmckinlay/gsuneido/util/shmap"
)

func TestQuery(t *testing.T) {
	assert.TestOnlyIndividually(t)
	assert.SkipIfMissing(t, "../../suneido.db")

	// Global.TestDef("Rule_c",
	// 	compile.Constant("function() { return .b }"))
	db, err := db19.OpenDb("../../suneido.db", stor.Read, true)
	if err != nil {
		panic(err.Error())
	}
	MakeSuTran = func(qt QueryTran) *SuTran {
		return nil
	}
	tran := db.NewReadTran(AllPerms)
	s := `bln join by(ik,b2) ((ivc where ik is "") leftjoin by(ck) (cus extend b2 = c1))`
	fmt.Println("----------------")
	fmt.Println(Format(tran, s))
	fmt.Println("----------------")
	q := ParseQuery(s, tran, nil)
	// trace.QueryOpt.Set()
	// trace.JoinOpt.Set()
	q, _, _ = Setup(q, ReadMode, tran)
	Warnings("", q)

	fmt.Println("----------------")
	fmt.Println(Strategy(q))
	fmt.Println("----------------")
	th := &Thread{}
	n := 0
	hdr := q.Header()
	fields := hdr.Physical()
	hashes := make(map[uint64]struct{})
	for {
		row := q.Get(th, Next)
		if row.Eof() {
			break
		}
		// fmt.Println(row2str(hdr, row))
		hash := hashRow(hdr, fields, row)
		if _, ok := hashes[hash]; ok {
			panic("duplicate hash")
		}
		hashes[hash] = struct{}{}
		n++
	}
	fmt.Println(n, "rows")
	exit.RunFuncs()
}

// func row2str(hdr *Header, row Row) string {
// 	if row.Eof() {
// 		return "nil"
// 	}
// 	var sb strings.Builder
// 	sep := ""
// 	for _, col := range hdr.Columns {
// 		val := row.GetVal(hdr, col, nil, nil)
// 		if s := AsStr(val); s != "" {
// 			fmt.Fprint(&sb, sep, col, "=", s)
// 			sep = " "
// 		}
// 	}
// 	return sb.String()
// }

func hashRow(hdr *Header, fields []string, row Row) uint64 {
	hash := uint64(0)
	for _, fld := range fields {
		hash = hash*31 + hashPacked(row.GetRaw(hdr, fld))
	}
	return hash
}

var ecma = crc64.MakeTable(crc64.ECMA)

func hashPacked(p string) uint64 {
	if len(p) > 0 && (p[0] == PackObject || p[0] == PackRecord) {
		return hashObject(p)
	}
	return crc64.Checksum(hacks.Stobs(p), ecma)
}

func hashObject(p string) uint64 {
	hash := uint64(0)
	for i := range len(p) {
		// use simple addition to be insensitive to member order
		hash += uint64(p[i])
	}
	return hash
}

func TestQuery2(t *testing.T) {
	assert.TestOnlyIndividually(t)
	assert.SkipIfMissing(t, "../../suneido.db")

	db, err := db19.OpenDb("../../suneido.db", stor.Read, true)
	if err != nil {
		panic(err.Error())
	}
	MakeSuTran = func(qt QueryTran) *SuTran {
		return nil
	}
	tran := db.NewReadTran(AllPerms)
	s := `aln where ik is "67" sort ik`
	q := ParseQuery(s, tran, nil)
	// trace.QueryOpt.Set()
	const frac = 100
	q, _, _ = SetupReq(q, ReadMode, tran, NoneReq(frac))

	fmt.Println("----------------")
	fmt.Println(Strategy(q))
	th := &Thread{}
	fmt.Println(q.Get(th, Next))
}

func BenchmarkProject_Old(b *testing.B) {
	assert.SkipIfMissing(b, "../../suneido.db")
	db, err := db19.OpenDb("../../suneido.db", stor.Read, true)
	if err != nil {
		panic(err.Error())
	}
	MakeSuTran = func(qt QueryTran) *SuTran {
		return nil
	}
	tran := db.NewReadTran(AllPerms)
	q := ParseQuery("gl_transactions", tran, nil)
	q, _, _ = Setup(q, ReadMode, tran)
	data := make([]Row, 0, 1000)
	for row := q.Get(nil, Next); !row.Eof(); row = q.Get(nil, Next) {
		data = append(data, row)
	}
	hdr := q.Header()
	cols := []string{"gltran_currency", "gltran_date", "glacct_num"}
	for b.Loop() {
		results := make(map[string]Row)
		for _, row := range data {
			key := ixkey.Make(row, hdr, cols, nil, nil)
			if _, ok := results[key]; !ok {
				results[key] = row
			}
		}
	}
}

func BenchmarkProject_Hmap(b *testing.B) {
	assert.SkipIfMissing(b, "../../suneido.db")
	db, err := db19.OpenDb("../../suneido.db", stor.Read, true)
	if err != nil {
		panic(err.Error())
	}
	MakeSuTran = func(qt QueryTran) *SuTran {
		return nil
	}
	tran := db.NewReadTran(AllPerms)
	q := ParseQuery("gl_transactions", tran, nil)
	q, _, _ = Setup(q, ReadMode, tran)
	data := make([]Row, 0, 1000)
	for row := q.Get(nil, Next); !row.Eof(); row = q.Get(nil, Next) {
		data = append(data, row)
	}
	hdr := q.Header()
	cols := []string{"gltran_currency", "gltran_date", "glacct_num"}
	hn, en := 0, 0
	type T struct {
		row  Row
		hash uint64
	}
	hfn := func(t T) uint64 {
		return t.hash
	}
	eqfn := func(x, y T) bool {
		en++
		return x.hash == y.hash &&
			equalCols(x.row, y.row, hdr, cols, nil, nil)
	}
	for b.Loop() {
		results := shmap.NewMapFuncs[T, struct{}](hfn, eqfn)
		for _, row := range data {
			hn++
			t := T{row: row, hash: hashCols(row, hdr, cols, nil, nil)}
			results.GetInit(t)
		}
	}
	fmt.Println("rows", len(data), "hn", hn, "en", en)
}

func hashCols(row Row, hdr *Header, cols []string, th *Thread, st *SuTran) uint64 {
	h := uint64(17)
	for _, col := range cols {
		x := row.GetRawVal(hdr, col, th, st)
		h = 31*h + hash.String(x)
	}
	return h
}
func equalCols(x, y Row, hdr *Header, cols []string, th *Thread, st *SuTran) bool {
	for _, col := range cols {
		if x.GetRawVal(hdr, col, th, st) != y.GetRawVal(hdr, col, th, st) {
			return false
		}
	}
	return true
}

func TestHeader_Union(t *testing.T) {
	Global.TestDef("Rule_two",
		compile.Constant("function() { return 22 }"))
	hdr1 := SimpleHeader([]string{"one", "two", "three"})
	hdr2 := NewHeader([][]string{{"one", "three"}},
		[]string{"one", "two", "three"}) // two is a rule
	hdr := JoinHeaders(hdr1, hdr2)
	rec1 := new(RecordBuilder).Add(IntVal(1)).Add(IntVal(2)).Add(IntVal(3)).Build()
	rec2 := new(RecordBuilder).Add(IntVal(11)).Add(IntVal(33)).Build()
	row1 := NewRow(rec1).With("")
	row2 := NewRow("").With(rec2)

	th := &Thread{}
	assert.This(row1.GetVal(hdr, "one", th, nil)).Is(IntVal(1))
	assert.This(row1.GetVal(hdr, "two", th, nil)).Is(IntVal(2))
	assert.This(row1.GetVal(hdr, "three", th, nil)).Is(IntVal(3))
	assert.This(row2.GetVal(hdr, "one", th, nil)).Is(IntVal(11))
	assert.This(row2.GetVal(hdr, "two", th, nil)).Is(IntVal(22))
	assert.This(row2.GetVal(hdr, "three", th, nil)).Is(IntVal(33))
}

func TestSimple(t *testing.T) {
	assert.TestOnlyIndividually(t)
	assert.SkipIfMissing(t, "../../suneido.db")

	MakeSuTran = func(QueryTran) *SuTran {
		return nil
	}
	s := `cus extend r0 extend x1 = r0 where x1 is ""`
	db, err := db19.OpenDb("../../suneido.db", stor.Read, true)
	if err != nil {
		panic(err.Error())
	}
	tran := db.NewReadTran(AllPerms)
	fmt.Println("----------------")
	fmt.Println(Format(tran, s))
	fmt.Println("----------------")
	q := ParseQuery(s, tran, nil)
	th := &Thread{}
	rows := q.Simple(th)
	assert.This(len(rows)).Is(10)
}
