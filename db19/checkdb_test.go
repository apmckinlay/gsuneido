// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package db19

import (
	"fmt"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestCheckDatabase(t *testing.T) {
	assert.TestOnlyIndividually(t)
	dbfile := assert.TempCopy(t, "../suneido.db") // check can mark as corrupt
	start := time.Now()
	if err := CheckDatabase(dbfile, true); err != nil {
		fmt.Println(err, err.(*errCorrupt).table)
	} else {
		fmt.Println("database checked in", time.Since(start).Round(time.Millisecond))
	}
}

func TestQuickCheck(t *testing.T) {
	assert.TestOnlyIndividually(t)
	assert.SkipIfMissing(t, "../suneido.db")
	start := time.Now()
	db, e := OpenDb("../suneido.db", stor.Read, false)
	if e != nil {
		panic(e)
	}
	if err := db.QuickCheck(); err != nil {
		fmt.Println(err)
	} else {
		fmt.Println("database checked in", time.Since(start).Round(time.Millisecond))
	}
}
