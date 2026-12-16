// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package db19

import (
	"fmt"
	"math/rand"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestCheckCoTimeout(t *testing.T) {
	if testing.Short() {
		return
	}
	defer func(ma int) { MaxAge = ma }(MaxAge)
	MaxAge = 1
	ck := StartCheckCo(nil, nil, nil)
	tran := ck.StartTran()
	assert.T(t).False(tran.Failed())
	time.Sleep(2 * time.Second)
	assert.T(t).True(tran.Failed())
	ck.pq.Put(stopPriority, 0, nil)
}

func TestCheckCoRandom(*testing.T) {
	db := CreateDb(stor.HeapStor(8192))
	db.ck = StartCheckCo(db, mergeSink(), nil)
	nThreads := 6
	nTrans := 10000
	if testing.Short() {
		nThreads = 2
		nTrans = 1000
	}
	var wg sync.WaitGroup
	for range nThreads {
		wg.Go(func() {
			for range nTrans {
				randTran(db)
			}
		})
	}
	wg.Wait()
	f := float32(nConflict.Load()) / float32(nCommit.Load())
	fmt.Println("commit", nCommit.Load(), "conflict", nConflict.Load(), "=", f)
	assert.That(f < .1)
}

func mergeSink() chan todo {
	c := make(chan todo)
	go func() {
		for range c {
		}
	}()
	return c
}

var nCommit, nConflict atomic.Int32

func randTran(db *Database) {
	t := db.NewUpdateTran(core.AllPerms)
	nActions := rand.Intn(20)
	for range nActions {
		randAction(db.ck, t.ct)
	}
	if rand.Intn(2) == 1 {
		db.ck.Abort(t.ct, "")
	} else {
		if db.ck.Commit(t) {
			nCommit.Add(1)
		} else {
			nConflict.Add(1)
		}
	}

}

func randAction(ck Checker, t *CkTran) {
	nIndexes := 4
	table := randTable()
	if rand.Intn(3) == 1 {
		// Always do a read before update to make the test realistic
		index := rand.Intn(nIndexes)
		oldKeys := randKeys()
		// Make the read range match the key that will be updated
		from := oldKeys[index]
		to := from + "\x00" // range that includes the key
		ck.Read(t, table, index, from, to)
		ck.Update(t, table, uint64(1+rand.Intn(2000)), oldKeys, randKeys())
	} else {
		index := rand.Intn(nIndexes)
		from, to := randRange()
		ck.Read(t, table, index, from, to)
	}

}

func randTable() string {
	tables := []string{"one", "two", "three", "four", "five"}
	return tables[rand.Intn(len(tables))]
}

func randKeys() []string {
	nIndexes := 4
	keys := make([]string, nIndexes)
	for i := range keys {
		keys[i] = strconv.Itoa(rand.Intn(10000))
	}
	return keys
}

func randRange() (string, string) {
	from := rand.Intn(10000)
	to := from + rand.Intn(10)
	return strconv.Itoa(from), strconv.Itoa(to)
}

func TestStartDelay(t *testing.T) {
	assert := assert.T(t)
	ms := time.Millisecond
	assert.This(startDelay(0, 0)).Is(0)
	assert.This(startDelay(199, 0)).Is(0)
	assert.This(startDelay(200, 0)).Is(3 * ms)
	assert.This(startDelay(299, 0)).Is(300 * ms)
	assert.This(startDelay(399, 0)).Is(600 * ms)
	// no step at capStartAt
	assert.This(startDelay(400, 100)).Is(603 * ms)
	assert.This(startDelay(401, 1)).Is(606 * ms)
	assert.This(startDelay(401, 100)).Is(606 * ms)
	// server-wide limit takes over with more waiters
	assert.This(startDelay(450, 5)).Is(753 * ms)
	assert.This(startDelay(450, 100)).Is(10 * time.Second)
	assert.This(startDelay(500, 5)).Is(1 * time.Second) // 5 per second
	assert.This(startDelay(500, 10)).Is(2 * time.Second)
	// capped
	assert.This(startDelay(500, 100)).Is(maxStartDelay)
	assert.This(startDelay(8000, 0)).Is(maxStartDelay)
	assert.This(startDelay(5000, 1000)).Is(maxStartDelay)
	// non-decreasing in n and waiting
	prev := time.Duration(0)
	for n := range 1000 {
		d := startDelay(n, 10)
		assert.That(d >= prev)
		assert.That(startDelay(n, 11) >= d)
		prev = d
	}
}
