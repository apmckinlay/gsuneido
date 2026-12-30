// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package dbms

import (
	"fmt"
	"strings"
	"testing"
	"time"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stor"
	qry "github.com/apmckinlay/gsuneido/dbms/query"
	"github.com/apmckinlay/gsuneido/options"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/regex"
)

func TestGetQuery(t *testing.T) {
	test := func(ob *SuObject, expected string) {
		t.Helper()
		assert.T(t).This(getQuery(ob)).Is(expected)
	}

	// From list position 0
	ob := &SuObject{}
	ob.Add(SuStr("mytable"))
	test(ob, "mytable")

	ob2 := &SuObject{}
	ob2.Add(SuStr("customer join orders"))
	test(ob2, "customer join orders")

	// From named argument
	obj := &SuObject{}
	obj.Set(SuStr("query"), SuStr("table"))
	test(obj, "table")

	// Empty object
	test(&SuObject{}, "")

	// List takes precedence
	obj2 := &SuObject{}
	obj2.Add(SuStr("list_query"))
	obj2.Set(SuStr("query"), SuStr("named_query"))
	test(obj2, "list_query")
}

func TestGetWhere(t *testing.T) {
	// Empty object
	assert.T(t).This(getWhere(&SuObject{})).Is("")

	// Single field
	obj := &SuObject{}
	obj.Set(SuStr("name"), SuStr("John"))
	assert.T(t).This(getWhere(obj)).Is(`where name is "John"`)

	// With query argument (should be excluded)
	obj3 := &SuObject{}
	obj3.Set(SuStr("query"), SuStr("customer"))
	obj3.Set(SuStr("city"), SuStr("Calgary"))
	assert.T(t).This(getWhere(obj3)).Is(`where city is "Calgary"`)

	// Multiple fields - check structure
	obj4 := &SuObject{}
	obj4.Set(StrVal("a"), SuInt16(1))
	obj4.Set(StrVal("b"), SuInt16(2))
	w := getWhere(obj4)
	assert.T(t).True(strings.HasPrefix(w, "where "))
	assert.T(t).True(strings.Contains(w, "\nand "))
}

func TestFindUnique(t *testing.T) {
	indexes := [][]string{
		{"x"},
		{"a", "b"},
	}

	test := func(sels Sels, expected []string) {
		t.Helper()
		result := findUnique(indexes, sels)
		assert.T(t).This(result).Is(expected)
	}

	// non-empty value matches
	test(selVals("x", "5"), []string{"x"})

	// empty value does not match (Lookup would not be unique)
	test(selVals("x", ""), nil)

	// not all index columns selected
	test(selVals("a", "1"), nil)

	// exact match on multi-column index
	test(selVals("a", "1", "b", "2"), []string{"a", "b"})

	// superset of index columns
	test(selVals("a", "1", "b", "2", "z", "3"), []string{"a", "b"})

	// multi-column with one empty, one non-empty
	test(selVals("a", "", "b", "2"), []string{"a", "b"})

	// all values empty does not match
	test(selVals("a", "", "b", ""), nil)

	// no match
	test(selVals("z", "1"), nil)
}

func TestFindKey(t *testing.T) {
	keys := [][]string{
		{"id"},
		{"name", "date"},
		{"a", "b", "c"},
	}

	test := func(sels Sels, expected []string) {
		t.Helper()
		result := findKey(keys, sels)
		assert.T(t).This(result).Is(expected)
	}

	// Exact match
	test(selCols("id"), []string{"id"})

	// Superset match (sels must contain all of key)
	test(selCols("name", "date", "extra"), []string{"name", "date"})
	test(selCols("name", "date"), []string{"name", "date"})

	// No match (sels doesn't contain all of key)
	test(selCols("name"), nil)
	test(selCols("date"), nil)
	test(selCols("xyz"), nil)
	test(Sels{}, nil)

	// Multiple keys possible (should return first match)
	test(selCols("a", "b", "c"), []string{"a", "b", "c"})
}

func selCols(cols ...string) Sels {
	sels := make(Sels, len(cols))
	for i, col := range cols {
		sels[i] = qry.NewSel(col, "")
	}
	return sels
}

func selVals(colvals ...string) Sels {
	sels := make(Sels, len(colvals)/2)
	for i := 0; i < len(colvals); i += 2 {
		sels[i/2] = qry.NewSel(colvals[i], Pack(SuStr(colvals[i+1])))
	}
	return sels
}

// TestGetOnlyUniqueIndex verifies that get Only uses a unique ('u') index
// for a Lookup when the selected values are non-empty.
func TestGetOnlyUniqueIndex(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	qry.DoAdminTest(db, "create tmp (k, u, data) key(k) index unique(u)")
	act := func(action string) {
		ut := db.NewUpdateTran(AllPerms)
		defer ut.Commit()
		qry.DoAction(nil, ut, action)
	}
	act("insert { k: 1, u: '', data: 'first' } into tmp")
	act("insert { k: 2, u: '', data: 'second' } into tmp")
	act("insert { k: 3, u: 'x', data: 'third' } into tmp")

	tran := db.NewReadTran(AllPerms)
	defer tran.Complete()
	th := &Thread{}
	ob := &SuObject{}
	ob.Set(SuStr("query"), SuStr("tmp"))
	ob.Set(StrVal("u"), StrVal("x"))
	row, hdr, _, _ := get(th, tran, ob, Only)
	assert.T(t).Msg("get Only u=x").
		This(AsStr(row.GetVal(hdr, "u", nil, nil))).Is("x")
	assert.T(t).This(AsStr(row.GetVal(hdr, "k", nil, nil))).Is("3")

	// verify it uses the unique index for the Lookup
	tbl := qry.NewTable(tran, "tmp")
	sels := Sels{qry.NewSel("u", Pack(SuStr("x")))}
	single, strat, getfn := getIndex(th, tran, tbl, sels, Only)
	assert.T(t).Msg("single").True(single)
	assert.T(t).Msg("strategy").
		True(strings.Contains(strat, "unique index"))
	assert.T(t).Msg("lookup row").
		This(AsStr(getfn().GetVal(tbl.Header(), "data", nil, nil))).
		Is("third")
}

// TestGetOnlyUniqueIndexEmpty verifies that get Only with an empty value
// on a unique index does NOT use a Lookup (it falls back to a scan),
// and correctly reports multiple matching records as not unique.
func TestGetOnlyUniqueIndexEmpty(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	qry.DoAdminTest(db, "create tmp (k, u, data) key(k) index unique(u)")
	act := func(action string) {
		ut := db.NewUpdateTran(AllPerms)
		defer ut.Commit()
		qry.DoAction(nil, ut, action)
	}
	act("insert { k: 1, u: '', data: 'first' } into tmp")
	act("insert { k: 2, u: '', data: 'second' } into tmp")

	tran := db.NewReadTran(AllPerms)
	defer tran.Complete()
	th := &Thread{}
	tbl := qry.NewTable(tran, "tmp")
	sels := Sels{qry.NewSel("u", "")}
	single, strat, getfn := getIndex(th, tran, tbl, sels, Only)
	assert.T(t).Msg("not single").True(!single)
	assert.T(t).Msg("strategy").
		True(!strings.Contains(strat, "unique index"))
	assert.T(t).Msg("lookup row").This(getfn()).Isnt(nil)
}

func TestSlowLimit(t *testing.T) {
	assert.T(t).This(slowLimit(Only, false)).Is(100)
	assert.T(t).This(slowLimit(Only, true)).Is(200)
	assert.T(t).This(slowLimit(Any, false)).Is(2000)
	assert.T(t).This(slowLimit(Any, true)).Is(4000)
}

// TestSlowFirstIndex verifies detection of reading by the first index,
// which gets double the slow threshold
func TestSlowFirstIndex(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	qry.DoAdminTest(db, "create tmp (a, b, c) key(a) index(b)")
	tran := db.NewReadTran(AllPerms)
	defer tran.Complete()
	th := &Thread{}

	// fastGet
	test := func(col string, expected bool) {
		t.Helper()
		tbl := qry.NewTable(tran, "tmp")
		sels := Sels{qry.NewSel(col, Pack(SuStr("x")))}
		_, _, getfn := getIndex(th, tran, tbl, sels, Only)
		assert.T(t).Msg(col).That(getfn != nil)
		assert.T(t).Msg(col).This(tbl.FirstIndex()).Is(expected)
	}
	test("a", true)
	test("b", false)

	// normal path (where)
	testq := func(query string, expected bool) {
		t.Helper()
		q := qry.ParseQuery(query, tran, nil)
		q, _, _ = qry.Setup1(nil, q, qry.ReadMode, tran)
		w, ok := q.(*qry.Where)
		assert.T(t).Msg(query).That(ok)
		assert.T(t).Msg(query).This(w.FirstIndex()).Is(expected)
	}
	testq("tmp where a > 1 and c is 2", true)
	testq("tmp where b is 1 and c is 2", false)
	testq("tmp where c is 2", true)
}

// TestSlowWarning verifies when reading actually gives a slow warning
func TestSlowWarning(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	qry.DoAdminTest(db, "create tmp (a, b, c, d, k) key(a,k) index(b,c)")
	ut := db.NewUpdateTran(AllPerms)
	insert := func(a, b, k int) {
		qry.DoAction(nil, ut, fmt.Sprintf(
			"insert { a: %d, b: %d, c: 0, d: 0, k: %d } into tmp", a, b, k))
	}
	for k := range 150 {
		insert(5, 0, k)
	}
	for k := range 300 {
		insert(0, 5, k)
	}
	insert(5, 5, 999) // last for both a is 5 and b is 5
	ut.Commit()

	tran := db.NewReadTran(AllPerms)
	defer tran.Complete()
	th := &Thread{}

	prevWarn := options.WarningsThrow.Load()
	options.WarningsThrow.Store(regex.Compile("slow:"))
	defer options.WarningsThrow.Store(prevWarn)

	test := func(strategy, col1 string, val1 int, col2 string, val2 int,
		expected bool) {
		t.Helper()
		sels := Sels{qry.NewSel(col1, Pack(IntVal(val1))),
			qry.NewSel(col2, Pack(IntVal(val2)))}
		_, strat, getfn := getIndex(th, tran, qry.NewTable(tran, "tmp"),
			sels, Only)
		assert.T(t).This(strat).Like(strategy)
		if expected {
			assert.T(t).Msg(strat).This(func() { getfn() }).Panics("slow:")
		} else {
			getfn()
		}
	}
	// single index, no matches
	test("only tmp^(a,k)", "a", 5, "d", 9, false)    // first, 151 records
	test("only tmp^(a,k)", "a", 0, "d", 9, true)     // first, 300 records
	test("only tmp^(b,c,a,k)", "b", 0, "d", 9, true) // secondary, 150 records
	// the first index finds the match after 150 records
	// but the secondary index has also read 150, which is over its limit
	test("multiple indexes: tmp (a,k) (b,c,a,k)", "a", 5, "b", 5, true)
}

func TestFindAll(t *testing.T) {
	indexes := [][]string{
		{"a", "b", "c"},
		{"x", "y"},
		{"p", "q", "r"},
	}

	test := func(sels Sels, expected []string) {
		t.Helper()
		result := findAll(indexes, sels)
		assert.T(t).This(result).Is(expected)
	}

	// Exact match on first index
	test(selCols("a", "b", "c"), []string{"a", "b", "c"})

	// Prefix match
	test(selCols("a", "b"), []string{"a", "b", "c"})
	test(selCols("a"), []string{"a", "b", "c"})

	// Match on second index
	test(selCols("x", "y"), []string{"x", "y"})
	test(selCols("x"), []string{"x", "y"})

	// No match
	test(selCols("z"), nil)
	test(selCols("a", "x"), nil)
	test(selCols("b", "c"), nil) // must start from beginning
}

func TestHasPrefix(t *testing.T) {
	test := func(idx []string, sels Sels, expected bool) {
		t.Helper()
		result := hasPrefix(idx, sels)
		assert.T(t).This(result).Is(expected)
	}

	test([]string{"a", "b"}, selCols("a"), true)
	test([]string{"a", "b"}, selCols("b"), false)
	test([]string{"a", "b"}, selCols("a", "b"), true)
	test([]string{"a", "b"}, selCols("x"), false)
	test([]string{"a"}, selCols("a"), true)
}

func TestUsableIndexes(t *testing.T) {
	indexes := [][]string{
		{"a", "b"},
		{"b", "c"},
		{"c", "d"},
		{"a", "x"},
	}

	test := func(sels Sels, expected [][]string) {
		t.Helper()
		result := usableIndexes(indexes, sels)
		assert.T(t).This(result).Is(expected)
	}

	// Fields match first elements (any index whose first field is in sels)
	test(selCols("a"), [][]string{{"a", "b"}, {"a", "x"}})
	test(selCols("b"), [][]string{{"b", "c"}})
	test(selCols("c"), [][]string{{"c", "d"}})

	// Multiple fields - includes indexes starting with "a" or "b"
	test(selCols("a", "b"), [][]string{{"a", "b"}, {"b", "c"}, {"a", "x"}})

	// No matches
	test(selCols("x"), nil)
	test(selCols("d"), nil)
}

func TestFormatFieldsVals(t *testing.T) {
	test := func(sels Sels, expected string) {
		t.Helper()
		result := formatFieldsVals(sels)
		assert.T(t).This(result).Is(expected)
	}

	// Single field
	test(Sels{qry.NewSel("name", Pack(SuStr("John")))}, `name: "John"`)

	// Multiple fields
	test(Sels{qry.NewSel("name", Pack(SuStr("John"))), qry.NewSel("age", Pack(SuInt16(30)))}, `name: "John", age: 30`)

	// Empty
	test(Sels{}, "")
}

func TestGetSchema(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	qry.DoAdminTest(db, "create tmp (k, u, data, Foo) key(k) index unique(u)")
	qry.DoAdminTest(db, "view myview = tmp")

	tran := db.NewReadTran(AllPerms)
	defer tran.Complete()
	th := &Thread{}

	// lookup a schema table by its key, returning the row and header
	test := func(table string, sels ...[2]string) (Row, *Header) {
		t.Helper()
		ob := &SuObject{}
		ob.Add(SuStr(table))
		for _, sel := range sels {
			ob.Set(SuStr(sel[0]), SuStr(sel[1]))
		}
		row, hdr, _, _ := get(th, tran, ob, Only)
		return row, hdr
	}
	val := func(row Row, hdr *Header, col string) string {
		t.Helper()
		if row.Eof() {
			return "<nil>"
		}
		return AsStr(row.GetVal(hdr, col, nil, nil))
	}

	// tables - real table, virtual schema table, and nonexistent
	row, hdr := test("tables", [2]string{"table", "tmp"})
	assert.T(t).Msg("tables tmp").This(val(row, hdr, "table")).Is("tmp")
	row, hdr = test("tables", [2]string{"table", "tables"})
	assert.T(t).Msg("tables tables").This(val(row, hdr, "table")).Is("tables")
	row, _ = test("tables", [2]string{"table", "nosuch"})
	assert.T(t).Msg("tables nosuch").That(row.Eof())

	// columns - regular, derived (uncapitalized), virtual, and nonexistent
	row, hdr = test("columns", [2]string{"table", "tmp"}, [2]string{"column", "u"})
	assert.T(t).Msg("columns tmp u").This(val(row, hdr, "field")).Is("1")
	row, hdr = test("columns", [2]string{"table", "tmp"}, [2]string{"column", "foo"})
	assert.T(t).Msg("columns tmp foo (derived)").
		This(val(row, hdr, "column")).Is("foo")
	assert.T(t).Msg("columns tmp foo field").This(val(row, hdr, "field")).Is("-1")
	row, _ = test("columns", [2]string{"table", "tmp"}, [2]string{"column", "nosuch"})
	assert.T(t).Msg("columns tmp nosuch").That(row.Eof())
	row, hdr = test("columns", [2]string{"table", "columns"}, [2]string{"column", "column"})
	assert.T(t).Msg("columns columns column (virtual)").
		This(val(row, hdr, "field")).Is("1")
	row, _ = test("columns", [2]string{"table", "nosuch"}, [2]string{"column", "x"})
	assert.T(t).Msg("columns nosuch (no panic)").That(row.Eof())

	// indexes - key, unique index, virtual, and nonexistent table
	row, hdr = test("indexes", [2]string{"table", "tmp"}, [2]string{"columns", "k"})
	assert.T(t).Msg("indexes tmp k").This(val(row, hdr, "key")).Is("true")
	row, hdr = test("indexes", [2]string{"table", "tmp"}, [2]string{"columns", "u"})
	assert.T(t).Msg("indexes tmp u").This(val(row, hdr, "key")).Is("u")
	row, hdr = test("indexes", [2]string{"table", "indexes"}, [2]string{"columns", "table,columns"})
	assert.T(t).Msg("indexes indexes (virtual)").This(val(row, hdr, "key")).Is("true")
	row, _ = test("indexes", [2]string{"table", "nosuch"}, [2]string{"columns", "x"})
	assert.T(t).Msg("indexes nosuch (no panic)").That(row.Eof())

	// views
	row, hdr = test("views", [2]string{"view_name", "myview"})
	assert.T(t).Msg("views myview").This(val(row, hdr, "view_definition")).Is("tmp")
	row, _ = test("views", [2]string{"view_name", "nosuch"})
	assert.T(t).Msg("views nosuch").That(row.Eof())
}

// TestGetSchemaNoSels verifies that querying a schema table with no sels
// does not panic (eg. indexing into a nil Indexes) and instead falls back
// to the normal query path.
func TestGetSchemaNoSels(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	qry.DoAdminTest(db, "create tmp (k, u, data) key(k) index unique(u)")

	tran := db.NewReadTran(AllPerms)
	defer tran.Complete()
	th := &Thread{}

	test := func(table string, dir Dir, exists bool) {
		t.Helper()
		ob := &SuObject{}
		ob.Add(SuStr(table))
		row, hdr, _, _ := get(th, tran, ob, dir)
		assert.T(t).Msg(table, " ", dir, " hdr").This(hdr != nil).Is(exists)
		assert.T(t).Msg(table, " ", dir, " row").This(!row.Eof()).Is(exists)
	}
	for _, table := range []string{"tables", "columns", "indexes", "views", "dbstats"} {
		test(table, Any, table != "views" && table != "dbstats")
		test(table, Strat, true)
	}
}

// TestGetSchemaNotFound verifies that QueryEmpty? on a schema table select
// that matches nothing is handled by the fast path rather than falling back
// to the normal path, which would scan the whole (virtual) table and emit a
// slow query warning.
func TestGetSchemaNotFound(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	qry.DoAdminTest(db, "create tmp (k, u, data) key(k) index unique(u)")

	tran := db.NewReadTran(AllPerms)
	defer tran.Complete()
	th := &Thread{}

	ob := &SuObject{}
	ob.Add(SuStr("columns"))
	ob.Set(SuStr("table"), SuStr("tmp"))
	ob.Set(SuStr("column"), SuStr("nosuch"))

	// a fallback to the normal path would run a where over a full scan and
	// emit a slow warning, so make any such warning throw
	prevWarn := options.WarningsThrow.Load()
	options.WarningsThrow.Store(regex.Compile("slow:"))
	defer options.WarningsThrow.Store(prevWarn)
	prevSlow := slow[Any]
	slow[Any] = 0
	defer func() { slow[Any] = prevSlow }()

	row, hdr, _, _ := get(th, tran, ob, Any)
	assert.T(t).Msg("not found").That(row.Eof())
	assert.T(t).Msg("no header when not found").That(hdr == nil)
}

// TestGetInvalidField verifies that an invalid named argument is not silently
// treated as "no match" by the fast path (which would ignore the nonexistent
// column), but falls back to the normal path which reports the error.
func TestGetInvalidField(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	qry.DoAdminTest(db, "create tmp (k, u, data) key(k) index unique(u)")

	tran := db.NewReadTran(AllPerms)
	defer tran.Complete()
	th := &Thread{}

	ob := &SuObject{}
	ob.Add(SuStr("tmp"))
	ob.Set(StrVal("k"), SuInt16(999))
	ob.Set(StrVal("typo"), SuInt16(1))
	assert.T(t).This(func() { get(th, tran, ob, Only) }).
		Panics("nonexistent columns: typo")
}
