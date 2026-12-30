// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"testing"

	"github.com/apmckinlay/gsuneido/util/assert"
)

type asofTran struct {
	ITran
	result int64
}

func (t *asofTran) Asof(int64) int64 {
	return t.result
}

func (t *asofTran) Query(*Thread, string, *Sviews) IQuery {
	return &asofQuery{}
}

type asofQuery struct {
	IQuery
}

func (*asofQuery) Get(*Thread, Dir) (Row, string, uint64) {
	return Row{}, "", 0 // eof
}

func (*asofQuery) Rewind() {}

func (*asofQuery) Close() {}

func TestQueryAsofChange(t *testing.T) {
	const asof = 1_700_000_000_000 // arbitrary
	test := func(arg Value, result int64, valid bool) {
		t.Helper()
		st := NewSuTran(&asofTran{result: result}, false)
		st.Asof(MinusOne) // before creating the query is fine
		q := st.Query(nil, "tbl")
		assert.T(t).This(q.GetRec(nil, Next)).Is(False)
		st.Asof(arg)
		get := func() { q.GetRec(nil, Next) }
		if valid {
			get()
		} else {
			assert.T(t).This(get).Panics("transaction.Asof change")
			q.Rewind()
			assert.T(t).This(get).Panics("transaction.Asof change")
			// a new query is ok
			assert.T(t).This(st.Query(nil, "tbl").GetRec(nil, Next)).Is(False)
		}
		q.Close() // should always work
	}
	test(False, asof, true) // just getting the date
	test(False, 0, true)
	test(MinusOne, 0, true) // no previous state, so not changed
	test(MinusOne, asof, false)
	test(One, asof, false)
	test(SuDateFromUnixMilli(asof), asof, false)
}
