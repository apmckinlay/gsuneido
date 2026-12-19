// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package tools_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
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
	loadTable := func(dbfile, from string, newPackFormat bool) {
		t.Helper()
		db, err := db19.CreateDatabaseVersion(dbfile, newPackFormat)
		assert.This(err).Is(nil)
		db19.StartConcur(db, 50*time.Millisecond)
		_, err = tools.LoadDbTable("dates", from, "", "", db)
		assert.This(err).Is(nil)
		db.Close()
		assert.This(db19.CheckDatabase(dbfile, true)).Is(nil)
		assert.This(readRows(t, dbfile, newPackFormat)).Is(orig)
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

// readRows returns the unpacked values of the dates table in key order,
// checking the database's version
func readRows(t *testing.T, dbfile string, newPackFormat bool) []string {
	t.Helper()
	db, err := db19.OpenDb(dbfile, stor.Read, false)
	assert.T(t).This(err).Is(nil)
	defer db.Close()
	assert.T(t).This(db.NewPackFormat()).Is(newPackFormat)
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
			assert.T(t).This(core.ConvertPackFormat(s, newPackFormat)).Is(s)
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
