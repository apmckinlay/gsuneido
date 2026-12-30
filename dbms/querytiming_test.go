// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package dbms

import (
	"runtime"
	"testing"
	"time"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestQueryTiming checks that tget is only available
// if StartTiming is called before reading the rows
func TestQueryTiming(t *testing.T) {
	// tsc.Read always returns 0 on other architectures
	hasCounter := runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64"
	db := db19.CreateDb(stor.HeapStor(64 * 1024))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	dbms := NewDbmsLocal(db)
	dbms.AdminTest("create one (a, b) key(a)")
	dbms.AdminTest("create two (a, c) key(a)")
	ut := db.NewUpdateTran(AllPerms)
	// enough rows to get non-zero times from the coarser arm64 counter
	for i := range 200 {
		var rb RecordBuilder
		rec := rb.Add(IntVal(i)).Add(IntVal(i % 5)).Build()
		ut.Output(nil, "one", rec)
		ut.Output(nil, "two", rec)
	}
	ut.Commit()

	th := &Thread{}
	get := func(tree Value, name string) Value {
		return tree.Get(th, SuStr(name))
	}
	// check calls fn for each node of the tree
	var check func(tree Value, fn func(node Value))
	check = func(tree Value, fn func(node Value)) {
		fn(tree)
		switch ToInt(get(tree, "nchild")) {
		case 1:
			check(get(tree, "source"), fn)
		case 2:
			check(get(tree, "source1"), fn)
			check(get(tree, "source2"), fn)
		}
	}
	zero := func(node Value) {
		assert.T(t).Msg(get(node, "type")).This(get(node, "tget")).Is(Zero)
	}
	positive := func(node Value) {
		if get(node, "ngets").Equal(Zero) {
			return // e.g. only used by lookups, which are not timed
		}
		assert.T(t).Msg(get(node, "type")).
			That(get(node, "tget").Compare(Zero) > 0)
	}

	dbms.AdminTest("view myview = one")
	for _, query := range []string{
		"one",
		"one sort reverse a",
		"one sort b",
		"one where b > 1",
		"one extend x = a + b",
		"one rename b to bb",
		"one project b /* CHECKQUERY SUPPRESS: PROJECT NOT UNIQUE */",
		"one summarize b, total a",
		"one union (two rename c to b) /* CHECKQUERY SUPPRESS: UNION NOT DISJOINT */",
		"one minus (two rename c to b where b is 1)",
		"one intersect (two rename c to b)",
		"one join two",
		"one leftjoin two",
		"one semijoin two",
		"(one rename a to a1) times two",
		"myview",
	} {
		run := func(timing bool) Value {
			tran := dbms.Transaction(false, AllPerms)
			defer tran.Complete()
			q := tran.Query(th, query, nil)
			if timing {
				q.StartTiming()
			}
			check(q.Tree(), zero) // Tree should not start timing
			n := 0
			for {
				row, _, _ := q.Get(th, Next)
				if row.Eof() {
					break
				}
				n++
			}
			assert.T(t).Msg(query).That(n > 0)
			return q.Tree()
		}
		check(run(false), zero)
		timed := run(true)
		if hasCounter {
			check(timed, positive)
		} else {
			check(timed, zero)
		}
	}

	tran := dbms.Transaction(false, AllPerms)
	defer tran.Complete()
	q := tran.Query(th, "one extend x = a + b", nil)
	read := func(n int) {
		for range n {
			row, _, _ := q.Get(th, Next)
			assert.T(t).That(!row.Eof())
		}
	}
	// tree nodes are live so get the values, returns total, self, source
	times := func() (int, int, int) {
		tree := q.Tree()
		total := ToInt(get(tree, "tget"))
		self := ToInt(get(tree, "tgetself"))
		source := ToInt(get(get(tree, "source"), "tget"))
		assert.T(t).This(self).Is(total - source)
		return total, self, source
	}
	read(60)
	q.StartTiming()
	total, _, _ := times()
	assert.T(t).Msg("earlier reads").This(total).Is(0)
	read(60)
	total1, self1, source1 := times()
	if hasCounter {
		assert.T(t).That(total1 > 0)
	}
	q.StartTiming() // should not reset
	total2, self2, source2 := times()
	assert.T(t).This([]int{total2, self2, source2}).
		Is([]int{total1, self1, source1})
	read(60)
	total3, self3, _ := times()
	if hasCounter {
		assert.T(t).That(total3 > total1)
		assert.T(t).That(self3 > self1) // recalculated
	}
}
