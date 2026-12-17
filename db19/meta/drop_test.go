// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package meta

import (
	"testing"

	"github.com/apmckinlay/gsuneido/db19/index"
	"github.com/apmckinlay/gsuneido/db19/meta/schema"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestDropPersistedInfo checks that dropping a table whose info was persisted
// writes an info tombstone, even when the schema clock (from schema-only
// persists) happens to equal the info clock. Without it, the dropped info
// is still in an older chunk and reopening fails the metadata checksum.
func TestDropPersistedInfo(t *testing.T) {
	st := stor.HeapStor(8192)
	st.Alloc(1) // so the first chunk isn't at offset 0
	m := &Meta{}
	m = m.AddView("v", "x")
	m.Write(st)
	m.Write(st) // schema only, schema clock 2, info clock 0
	m = putNewTable(m, "t1")
	m.Write(st)
	m.Write(st) // t1 info persisted, info clock 2 == t1 schema created
	assert.T(t).This(m.info.Clock).Is(2)
	m = m.Drop("t1")
	m = putNewTable(m, "t2")
	so, io := m.Write(st)

	m2 := ReadMeta(st, so, io) // panicked "metadata checksum mismatch"
	assert.T(t).That(m2.GetRoInfo("t1") == nil)
	assert.T(t).That(m2.GetRoSchema("t1") == nil)
	assert.T(t).That(m2.GetRoInfo("t2") != nil)
	assert.T(t).That(m2.GetRoSchema("t2") != nil)
}

// TestDropRenamedOverTombstone checks that dropping an unpersisted table
// that was renamed over a persisted tombstone keeps the tombstone.
// Without it, merging away the chunk with the tombstone
// exposes the original entry in an older chunk.
func TestDropRenamedOverTombstone(t *testing.T) {
	st := stor.HeapStor(8192)
	st.Alloc(1) // so the first chunk isn't at offset 0
	m := &Meta{}
	m = putNewTable(m, "target")
	for _, table := range []string{"t0", "t1", "t2", "t3"} {
		m = putNewTable(m, table)
		m.Write(st)
	}
	m = m.Drop("target")
	m.Write(st) // persist the tombstone in its own chunk
	assert.T(t).This(len(m.schema.Offs)).Is(2)
	assert.T(t).This(len(m.info.Offs)).Is(2)

	m = putNewTable(m, "tmp")
	m = m.RenameTable("tmp", "target")
	m = m.Drop("target")
	m = putNewTable(m, "t4")
	so, io := m.Write(st) // merges the tombstone chunk but not the older one
	assert.T(t).This(len(m.schema.Offs)).Is(2)
	assert.T(t).This(len(m.info.Offs)).Is(2)

	m2 := ReadMeta(st, so, io) // panicked "metadata checksum mismatch"
	for _, table := range []string{"target", "tmp"} {
		assert.T(t).That(m2.GetRoInfo(table) == nil)
		assert.T(t).That(m2.GetRoSchema(table) == nil)
	}
	assert.T(t).That(m2.GetRoInfo("t4") != nil)
	assert.T(t).That(m2.GetRoSchema("t4") != nil)
}

// TestDropRenamedUnpersisted checks that a table renamed to an unused name
// does not need a tombstone for the new name if it is dropped before persist.
func TestDropRenamedUnpersisted(t *testing.T) {
	m := &Meta{}
	m.schema.Clock, m.info.Clock = 5, 5
	m = putNewTable(m, "tmp")
	m = m.RenameTable("tmp", "target")
	m = m.Drop("target")
	_, ok := m.schema.Get("target")
	assert.T(t).That(!ok)
	_, ok = m.info.Get("target")
	assert.T(t).That(!ok)
}

func putNewTable(m *Meta, table string) *Meta {
	ts := &Schema{Schema: schema.Schema{Table: table,
		Columns: []string{"a"},
		Indexes: []schema.Index{{Mode: 'k', Columns: []string{"a"}}}}}
	ti := NewInfo(table, []*index.Overlay{index.OverlayStub()}, 0, 0)
	return m.PutNew(ts, ti, &ts.Schema)
}
