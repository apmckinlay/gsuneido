// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package db19

import (
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestRepair(t *testing.T) {
	// go test -tags portable -run ^TestRepair$ ./db19 -v -vet=off -count=1
	assert.TestOnlyIndividually(t)
	dbfile := assert.TempCopy(t, "../suneido.db")
	// Repair creates its temp file in the current directory and renames it,
	// which requires the same file system
	t.Chdir(filepath.Dir(dbfile))
	msg, err := Repair(dbfile, nil)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println(msg)
}

func TestSearch(t *testing.T) {
	// go test -tags portable -run ^TestSearch$ ./db19 -v -vet=off -count=1
	assert.TestOnlyIndividually(t)
	assert.SkipIfMissing(t, "../suneido.db")
	store, err := stor.MmapStor("../suneido.db", stor.Read)
	if err != nil {
		fmt.Println(err)
	}
	defer store.Close(true)
	r := repair{store: store}
	i, off, _ := r.search()
	if off == 0 {
		fmt.Println("no valid states found")
	}
	fmt.Println("result", i, off)
}

func TestSearchNoStates(t *testing.T) {
	r := repair{store: stor.HeapStor(8192)}
	i, off, state := r.search()
	assert.T(t).This(i).Is(0)
	assert.T(t).This(off).Is(uint64(0))
	assert.T(t).That(state == nil)
}

func TestPrintStates(t *testing.T) {
	// go test -tags portable -run ^TestPrintStates$ ./db19 -v -vet=off -count=1
	assert.TestOnlyIndividually(t)
	assert.SkipIfMissing(t, "../suneido.db")
	PrintStates("../suneido.db", true)
}

func TestStates(t *testing.T) {
	// go test -tags portable -run ^TestStates$ ./db19 -v -vet=off -count=1
	assert.TestOnlyIndividually(t)
	assert.SkipIfMissing(t, "../suneido.db")
	store, err := stor.MmapStor("../suneido.db", stor.Read)
	if err != nil {
		t.Fatal(err)
	}

	var offsets []uint64
	off := store.Size()
	for {
		off = store.LastOffset(off, magic1, nil)
		if off == 0 { // no more
			break
		}
		offsets = append(offsets, off)
	}
	ec := &errCorrupt{}
	check := func(i int) {
		off := offsets[i]
		state := getState(store, off)
		if state == nil {
			fmt.Println(i, off, "read state failed")
			return
		}
		ec = checkState(state, checkTable, ec.Table(), ec.Ixcols())
		if ec != nil {
			fmt.Println(i, off, ec)
			return
		}
		fmt.Println(i, off, "good")
	}
	check(0)
	check(len(offsets) - 1)
	for range 10 {
		i := rand.IntN(len(offsets))
		check(i)
	}
}

func TestBisect(t *testing.T) {
	if testing.Short() {
		return
	}
	const n = 10001
	// lastGood := rand.IntN(n)
	for lastGood := range n {
		// fmt.Println("last good:", lastGood)
		check := func(i int) bool {
			// fmt.Println("check", i)
			return i >= lastGood
		}
		good := -1
		i := 0
		var prev int
		for skip := 1; ; skip *= 2 {
			if i > n {
				i = n
			}
			if check(i) {
				good = i
				break
			}
			if i == n {
				// fmt.Println("no good value found")
				return
			}
			prev = i
			i += skip
		}
		// fmt.Println("good:", good, "so >", prev, "<=", good)
		lo := prev
		hi := good
		for lo < hi-1 {
			mid := lo + (hi-lo)/2
			if check(mid) {
				hi = mid
			} else {
				lo = mid
			}
		}
		// fmt.Println("=>", hi)
		assert.This(hi).Is(lastGood)
	}
}

func TestScanner(t *testing.T) {
	// go test -tags portable -run ^TestScanner$ ./db19 -v -vet=off -count=1
	assert.TestOnlyIndividually(t)
	assert.SkipIfMissing(t, "../suneido.db")
	store, err := stor.MmapStor("../suneido.db", stor.Read)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(true)

	scnr := newScanner(store)
	for i := 0; ; i++ {
		offsets, done := scnr.getUpTo(i)
		if done {
			break
		}
		fmt.Println(i, offsets[i])
	}
}

// TestScannerNoLostWakeup checks that getUpTo returns once the scanner
// finishes, even if it finishes while getUpTo is about to wait.
// Before the fix, the scanner set done and signalled without holding
// the lock, so the wakeup could be lost and getUpTo would block forever.
func TestScannerNoLostWakeup(t *testing.T) {
	store := stor.HeapStor(8192) // no states, so the scanner finishes at once
	for range 20000 {
		s := newScanner(store)
		result := make(chan bool, 1)
		go func() {
			_, done := s.getUpTo(0)
			result <- done
		}()
		select {
		case done := <-result:
			assert.T(t).That(done)
		case <-time.After(5 * time.Second):
			t.Fatal("getUpTo missed the scanner's final wakeup")
		}
		s.close()
	}
}
