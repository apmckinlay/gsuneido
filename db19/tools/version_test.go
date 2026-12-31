// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package tools_test

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/db19/tools"
	"github.com/apmckinlay/gsuneido/dbms/query"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestVersionUpgrade converts a database to the new version with compact,
// dumps and loads it, loads a table across versions,
// and compacts back to the old version.
func TestVersionUpgrade(t *testing.T) {
	assert.TestOnlyIndividually(t)
	assert := assert.T(t)
	t.Chdir(t.TempDir())
	makeSuTran := db19.MakeSuTran
	db19.MakeSuTran = func(*db19.UpdateTran) *core.SuTran {
		return core.NewSuTran(nil, true)
	}
	defer func() { db19.MakeSuTran = makeSuTran }()
	defer core.SetNewPackFormat(core.NewPackFormat())
	core.SetNewPackFormat(false)

	db, err := db19.CreateDatabase(dbName)
	assert.This(err).Is(nil)
	db19.StartConcur(db, 50*time.Millisecond)
	query.DoAdminTest(db, "create dates (k, d, ob, n) key(k) index(d, n)")
	ut := db.NewUpdateTran(core.AllPerms)
	query.DoAction(nil, ut, "insert {k: #20261218, d: #20261218.1234, "+
		"ob: #(#20200101, x: #19000101.235959999), n: 1} into dates")
	query.DoAction(nil, ut, "insert {k: #20261219, d: #20261218, n: 2} into dates")
	query.DoAction(nil, ut, "insert {k: #19991231.2359, d: #20261218, n: 3} into dates")
	query.DoAction(nil, ut, "insert {k: 'not a date', d: '', n: 4} into dates")
	ut.Commit()
	db.Close()
	assert.This(os.WriteFile("busycols.txt", []byte("100\tdates.d\n"), 0644)).Is(nil)

	orig := readRows(t, dbName, false)
	assert.This(len(orig)).Is(4)
	_, err = tools.DumpTable(dbName, "dates", "orig.su")
	assert.This(err).Is(nil)
	assert.That(strings.HasPrefix(readFile(t, "orig.su"), "Suneido dump 3\n"))

	// compact to the new version
	_, _, _, _, err = tools.Compact(dbName, true)
	assert.This(err).Is(nil)
	assert.This(db19.CheckDatabase(dbName, true)).Is(nil)
	assert.This(readRows(t, dbName, true)).Is(orig)

	// dump and load stay in the new version (no conversion)
	_, _, err = tools.DumpDatabase(dbName, "new.su")
	assert.This(err).Is(nil)
	assert.That(strings.HasPrefix(readFile(t, "new.su"), "Suneido dump 4\n"))
	_, _, err = tools.LoadDatabase("new.su", "loaded.tmp", "", "")
	assert.This(err).Is(nil)
	assert.This(db19.CheckDatabase("loaded.tmp", true)).Is(nil)
	assert.This(readRows(t, "loaded.tmp", true)).Is(orig)

	// loading a table converts if the versions differ
	_, err = tools.DumpTable(dbName, "dates", "newtable.su")
	assert.This(err).Is(nil)
	loadTable := func(dbfile, from string, newFormat bool) {
		t.Helper()
		db, err := db19.CreateDatabaseVersion(dbfile, newFormat)
		assert.This(err).Is(nil)
		db19.StartConcur(db, 50*time.Millisecond)
		_, err = tools.LoadDbTable("dates", from, "", "", db)
		assert.This(err).Is(nil)
		db.Close()
		assert.This(db19.CheckDatabase(dbfile, true)).Is(nil)
		assert.This(readRows(t, dbfile, newFormat)).Is(orig)
	}
	loadTable("old.tmp", "newtable.su", false)
	loadTable("new.tmp", "orig.su", true)

	// compact back to the old version gives the original records
	_, _, _, _, err = tools.Compact(dbName, false)
	assert.This(err).Is(nil)
	assert.This(db19.CheckDatabase(dbName, true)).Is(nil)
	assert.This(readRows(t, dbName, false)).Is(orig)
	_, err = tools.DumpTable(dbName, "dates", "back.su")
	assert.This(err).Is(nil)
	assert.This(readFile(t, "back.su")).Is(readFile(t, "orig.su"))
}

// TestVersionIndexKeys converts a database with composite indexes
// and foreign keys, containing zero bytes and empty values,
// to the new version and back, checking the indexes in each.
func TestVersionIndexKeys(t *testing.T) {
	assert := assert.T(t)
	t.Chdir(t.TempDir())
	makeSuTran := db19.MakeSuTran
	db19.MakeSuTran = func(*db19.UpdateTran) *core.SuTran {
		return core.NewSuTran(nil, true)
	}
	defer func() { db19.MakeSuTran = makeSuTran }()
	defer core.SetNewPackFormat(core.NewPackFormat())
	defer ixkey.SetNewFormat(ixkey.NewFormat())
	core.SetNewPackFormat(false)

	vals := []string{"''", "'a'", "'a\\x00'", "'a\\x00b'", "false", "true",
		"0", "1", "-1", "#20261218", "-990", "-995", "-1000", "-100", "-100.5", "-841", "-840"}
	db, err := db19.CreateDatabase(dbName)
	assert.This(err).Is(nil)
	db19.StartConcur(db, 50*time.Millisecond)
	query.DoAdminTest(db, "create hdr (a, b) key(a, b)")
	query.DoAdminTest(db, "create dtl (n, a, b) key(n) "+
		"index(a, b) in hdr cascade")
	query.DoAdminTest(db, "create unq (n, a, b) key(n) "+
		"index unique(a, b) in hdr cascade")
	query.DoAdminTest(db, "create lin (n, a, b, u) key(n) "+
		"index(a, b) index unique(u)")
	ut := db.NewUpdateTran(core.AllPerms)
	n := 0
	for _, a := range vals {
		for _, b := range vals {
			query.DoAction(nil, ut,
				fmt.Sprintf("insert {a: %s, b: %s} into hdr", a, b))
			for i := range 2 {
				rec := fmt.Sprintf("insert {n: %d, a: %s, b: %s} into ", n, a, b)
				query.DoAction(nil, ut, rec+"lin")
				query.DoAction(nil, ut, rec+"dtl")
				// unique indexes allow multiple all-empty entries
				if i == 0 || (a == "''" && b == "''") {
					query.DoAction(nil, ut, rec+"unq")
				}
				n++
			}
		}
	}
	ut.Commit()
	db.Close()

	// check does queries and then a cascading delete (which is aborted)
	check := func(dbfile string, newFormat bool) {
		t.Helper()
		assert.This(db19.CheckDatabase(dbfile, true)).Is(nil)
		db, err := db19.OpenDatabase(dbfile)
		assert.This(err).Is(nil)
		defer db.Close()
		assert.This(db.NewFormat()).Is(newFormat)
		core.SetNewPackFormat(newFormat)
		db19.StartConcur(db, 50*time.Millisecond)
		count := func(q string) int {
			t.Helper()
			ut := db.NewUpdateTran(core.AllPerms)
			defer ut.Abort()
			return query.DoAction(nil, ut, "delete "+q)
		}
		for i, a := range vals {
			assert.Msg(a).This(count("lin where a is " + a)).Is(2 * len(vals))
			for _, b := range vals {
				where := " where a is " + a + " and b is " + b
				assert.Msg(where).This(count("lin" + where)).Is(2)
			}
			b := vals[(i+3)%len(vals)]
			nless := count("lin where a is " + a + " and b < " + b)
			nmore := count("lin where a is " + a + " and b > " + b)
			assert.This(nless + nmore + 2).Is(2 * len(vals))
		}
		for i, a := range vals {
			ut := db.NewUpdateTran(core.AllPerms)
			b := vals[(i+1)%len(vals)] // includes trailing empty
			where := " where a is " + a + " and b is " + b
			assert.This(query.DoAction(nil, ut, "delete hdr"+where)).Is(1)
			assert.Msg("cascade", a).
				This(query.DoAction(nil, ut, "delete dtl where a is "+a)).
				Is(2 * (len(vals) - 1))
			ut.Abort()
		}
	}
	compact := func(newFormat bool) {
		t.Helper()
		_, _, _, _, err := tools.Compact(dbName, newFormat)
		assert.This(err).Is(nil)
		check(dbName, newFormat)
	}
	check(dbName, false)
	compact(true)
	compact(true)
	_, _, err = tools.DumpDatabase(dbName, "new.su")
	assert.This(err).Is(nil)
	ixkey.SetNewFormat(false, false) // load should set it
	_, _, err = tools.LoadDatabase("new.su", "loaded.tmp", "", "")
	assert.This(err).Is(nil)
	check("loaded.tmp", true)
	compact(false)
}

// TestConvertForwards checks that compact and load replace forward references,
// which insert query used to store, when converting,
// and build the indexes without them.
func TestConvertForwards(t *testing.T) {
	assert := assert.T(t)
	t.Chdir(t.TempDir())
	defer core.SetNewPackFormat(core.NewPackFormat())
	defer ixkey.SetNewFormat(ixkey.NewFormat())
	core.SetNewPackFormat(false)
	var logged bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logged)

	db, err := db19.CreateDatabase(dbName)
	assert.This(err).Is(nil)
	db19.StartConcur(db, 50*time.Millisecond)
	query.DoAdminTest(db, "create dates (k, x, y) key(k) index(x)")
	ut := db.NewUpdateTran(core.AllPerms)
	fwd := core.PackForwardTo("rule")
	one := core.Pack(core.One)
	for i, vals := range [][]string{{one, one}, {fwd, one}, {one, fwd}, {fwd, fwd}} {
		var rb core.RecordBuilder
		rb.Add(core.IntVal(i)).AddRaw(vals[0]).AddRaw(vals[1])
		ut.Output(nil, "dates", rb.Build())
	}
	ut.Commit()
	db.Close()

	check := func(op, dbfile string) {
		t.Helper()
		assert.This(db19.CheckDatabase(dbfile, true)).Is(nil)
		assert.This(readRows(t, dbfile, true)).
			Is([]string{"0 1 1 ", `1 "" 1 `, "2 1 ", "3 "})
		for _, col := range []string{"x", "y"} {
			assert.That(strings.Contains(logged.String(),
				"WARNING: "+op+": dates column "+col+
					` replaced forward references with "" in 2 records`))
		}
	}

	_, err = tools.DumpTable(dbName, "dates", "fwd.su")
	assert.This(err).Is(nil)
	db, err = db19.CreateDatabaseVersion("loaded.tmp", true)
	assert.This(err).Is(nil)
	db19.StartConcur(db, 50*time.Millisecond)
	_, err = tools.LoadDbTable("dates", "fwd.su", "", "", db)
	assert.This(err).Is(nil)
	db.Close()
	check("load", "loaded.tmp")

	_, _, _, _, err = tools.Compact(dbName, true)
	assert.This(err).Is(nil)
	check("compact", dbName)
}

// readRows returns the unpacked values of the dates table in key order,
// checking the database's version
func readRows(t *testing.T, dbfile string, newFormat bool) []string {
	t.Helper()
	db, err := db19.OpenDb(dbfile, stor.Read, false)
	assert.T(t).This(err).Is(nil)
	defer db.Close()
	assert.T(t).This(db.NewFormat()).Is(newFormat)
	rt := db.NewReadTran(core.AllPerms)
	defer rt.Abort()
	var rows []string
	iter := rt.IndexIter("dates", 0)
	for iter.Next(rt); !iter.Eof(); iter.Next(rt) {
		rec := rt.GetRecord(iter.CurOff())
		var sb strings.Builder
		for i := range rec.Count() {
			s := rec.GetRaw(i)
			// only values in the database's format
			assert.T(t).This(core.ConvertPackFormat(s, newFormat)).Is(s)
			sb.WriteString(core.Unpack(s).String())
			sb.WriteString(" ")
		}
		rows = append(rows, sb.String())
	}
	return rows
}

func readFile(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	assert.T(t).This(err).Is(nil)
	return string(b)
}
