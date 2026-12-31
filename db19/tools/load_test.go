// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package tools

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/apmckinlay/gsuneido/core"
	. "github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/meta"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/dbms/query"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestLoadIndexError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := CreateDb(stor.HeapStor(8192))
		defer db.Close()
		job := func(schema string, data []byte) *loadJob {
			ts := &meta.Schema{Schema: query.NewAdminParser(schema).Schema()}
			r := bufio.NewReader(bytes.NewReader(data))
			nrecs, size, list := loadTable1(db, r, schema, ts, false)
			return &loadJob{db: db, ts: ts, nrecs: nrecs, size: size, list: list}
		}
		rec := (&core.RecordBuilder{}).Add(core.SuStr("duplicate")).Build()
		frame := append(binary.BigEndian.AppendUint32(nil, uint32(len(rec))), rec...)
		bad := job("bad (id) key(id)", bytes.Repeat(frame, 2))
		next := job("next_table (id) key(id)", nil)

		var errVal atomic.Value
		jobs := make(chan *loadJob)
		defer close(jobs)
		go loadWorker(jobs, &errVal)
		jobs <- bad
		synctest.Wait()
		err, _ := errVal.Load().(error)
		assert.T(t).That(err != nil && strings.Contains(err.Error(), "duplicate value"))

		// Model a sender that passed its error check while the worker was busy.
		select {
		case jobs <- next:
		default:
			t.Fatal("load worker stopped receiving jobs after an index error")
		}
		synctest.Wait()
		assert.T(t).That(db.GetState().Meta.GetRoSchema("next_table") == nil)
	})
}

func TestLoadDatabaseTruncatedRecord(t *testing.T) {
	t.Chdir(t.TempDir())
	data := dumpVersion + "====== tbl (id) key(id)\n\x00"
	assert.T(t).This(os.WriteFile("dump.su", []byte(data), 0644)).Is(nil)

	// The bubble detects workers left blocked on the jobs channel after a panic.
	synctest.Test(t, func(t *testing.T) {
		_, _, err := LoadDatabase("dump.su", "loaded.db", "", "")
		assert.T(t).This(err).Is(io.ErrUnexpectedEOF)
	})
	entries, err := os.ReadDir(".")
	assert.T(t).This(err).Is(nil)
	assert.T(t).This(len(entries)).Is(1) // only the input dump remains
}

func TestLoadTable(t *testing.T) {
	assert.TestOnlyIndividually(t)
	dbfile := assert.TempCopy(t, "../../suneido.db") // dump can mark as corrupt
	defer os.Remove("tmp.su")
	_, err := DumpTable(dbfile, "configlib", "tmp.su")
	ck(err)
	start := time.Now()
	defer os.Remove("tmp.db")
	os.Remove("tmp.db")
	n, err := LoadTable("tmp", "tmp.db")
	ck(err)
	fmt.Println("loaded", n, "records in", time.Since(start).Round(time.Millisecond))
	ck(CheckDatabase("tmp.db", true))
}

func TestLoadDbTable(t *testing.T) {
	assert.TestOnlyIndividually(t)
	dbfile := assert.TempCopy(t, "../../suneido.db") // dump can mark as corrupt
	defer os.Remove("tmp.su")
	_, err := DumpTable(dbfile, "configlib", "tmp.su")
	ck(err)

	defer os.Remove("tmp.db")
	os.Remove("tmp.db")
	db, err := CreateDatabase("tmp.db")
	ck(err)
	StartConcur(db, 100*time.Millisecond)

	start := time.Now()
	n, err := LoadDbTable("tmp", "tmp.su", "", "", db)
	ck(err)
	fmt.Println("loaded", n, "records in", time.Since(start).Round(time.Millisecond))

	db.Close()
	ck(CheckDatabase("tmp.db", true))
}

func TestLoadDatabase(t *testing.T) {
	assert.TestOnlyIndividually(t)
	assert.SkipIfMissing(t, "../../database.su")
	start := time.Now()
	defer os.Remove("tmp.db")
	nTables, nViews, err := LoadDatabase("../../database.su", "tmp.db", "", "")
	ck(err)
	fmt.Println("loaded", nTables, "tables", nViews, "views in",
		time.Since(start).Round(time.Millisecond))
	ck(CheckDatabase("tmp.db", true))
}

func TestLoadFkey(t *testing.T) {
	assert.TestOnlyIndividually(t)
	db := CreateDb(stor.HeapStor(8192))
	doAdmin := func(cmd string) {
		query.DoAdminTest(db, cmd)
	}
	doAdmin("create tmp (a) key(a)")
	doAdmin("create tmp2 (k, a) key(k) index(a) in tmp")
	doAdmin("create tmp3 (k, a) key(k) index(a)")
	_, err := DumpDbTable(db, "tmp", "tmp.su", "")
	ck(err)
	defer os.Remove("tmp.su")
	_, err = DumpDbTable(db, "tmp2", "tmp2.su", "")
	ck(err)
	defer os.Remove("tmp2.su")
	_, err = DumpDbTable(db, "tmp3", "tmp3.su", "")
	ck(err)
	defer os.Remove("tmp3.su")
	_, err = LoadDbTable("tmp", "tmp.su", "", "", db)
	assert.That(strings.Contains(err.Error(),
		"can't overwrite table that foreign keys point to"))
	_, err = LoadDbTable("tmp2", "tmp2.su", "", "", db)
	assert.That(strings.Contains(err.Error(),
		"can't load single table with foreign keys"))
	_, err = LoadDbTable("tmp3", "tmp3.su", "", "", db)
	ck(err)
	doAdmin("drop tmp3")
	_, err = LoadDbTable("tmp3", "tmp3.su", "", "", db)
	ck(err)
}
