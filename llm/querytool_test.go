// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package llm

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/dbms"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestQueryTool(t *testing.T) {
	assert := assert.T(t)
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	dbmsLocal := dbms.NewDbmsLocal(db)
	dbmsLocal.AdminTest("create querytool (k, a) key(k)")

	th := core.NewThread(dbmsLocal, nil)
	defer th.Close()
	tran := dbmsLocal.Transaction(true, core.AllPerms)
	for i, a := range []string{"one", "two"} {
		n := tran.Action(th, fmt.Sprintf("insert { k: %d, a: %q } into querytool", i, a))
		assert.This(n).Is(1)
	}
	tran.Complete()

	result, err := queryTool(testToolContext(dbmsLocal), "querytool sort k")
	assert.That(err == nil)
	assert.This(result.Results).Is("[\n" +
		"[\"k\", \"a\"]\n" +
		"[0, \"one\"]\n" +
		"[1, \"two\"]\n" +
		"]\n")
	assert.That(!result.HasMore)
}

func TestQueryToolSizeLimit(t *testing.T) {
	assert := assert.T(t)
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	dbmsLocal := dbms.NewDbmsLocal(db)
	dbmsLocal.AdminTest("create big (k, a) key(k)")

	th := core.NewThread(dbmsLocal, nil)
	defer th.Close()
	tran := dbmsLocal.Transaction(true, core.AllPerms)
	xs := strings.Repeat("x", 1500)
	for i := range 10 {
		n := tran.Action(th, fmt.Sprintf("insert { k: %d, a: %q } into big", i, xs))
		assert.This(n).Is(1)
	}
	tran.Complete()

	result, err := queryTool(testToolContext(dbmsLocal), "big")
	assert.That(err == nil)
	assert.That(result.HasMore)
	head := "[\n[\"k\", \"a\"]\n" +
		"[0, \"" + xs + "\"]\n" +
		"[1, \"" + xs + "\"]\n"
	tail := "[4, \"" + xs + "\"]\n" +
		"[5, \"" + xs + "\"]\n" +
		"[6]\n" +
		"// too large, truncated\n" +
		"]\n"
	assert.That(strings.HasPrefix(result.Results, head))
	assert.That(strings.HasSuffix(result.Results, tail))
}

func TestQueryToolRowLimit(t *testing.T) {
	assert := assert.T(t)
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	dbmsLocal := dbms.NewDbmsLocal(db)
	dbmsLocal.AdminTest("create many (k) key(k)")

	th := core.NewThread(dbmsLocal, nil)
	defer th.Close()
	tran := dbmsLocal.Transaction(true, core.AllPerms)
	for i := range 150 {
		n := tran.Action(th, fmt.Sprintf("insert { k: %d } into many", i))
		assert.This(n).Is(1)
	}
	tran.Complete()

	result, err := queryTool(testToolContext(dbmsLocal), "many sort k")
	assert.That(err == nil)
	assert.That(result.HasMore)
	head := "[\n[\"k\"]\n[0]\n[1]\n[2]\n[3]\n[4]\n[5]\n[6]\n[7]\n[8]\n[9]\n"
	tail := "[90]\n[91]\n[92]\n[93]\n[94]\n[95]\n[96]\n[97]\n[98]\n[99]\n" +
		"// too large, truncated\n]\n"
	assert.That(strings.HasPrefix(result.Results, head))
	assert.That(strings.HasSuffix(result.Results, tail))
}

func TestQueryToolReadOnly(t *testing.T) {
	assert := assert.T(t)
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	dbmsLocal := dbms.NewDbmsLocal(db)
	dbmsLocal.AdminTest("create rotool (k) key(k)")
	defer core.Global.UnloadAll()
	def := func(name string, fn func(th *core.Thread)) {
		core.Global.TestDef(name, &core.SuBuiltinRaw{
			Fn: func(th *core.Thread, _ *core.ArgSpec, _ []core.Value) core.Value {
				fn(th)
				return core.True
			},
			ParamSpec: core.ParamSpecAt})
	}
	insert := func(th *core.Thread) {
		tran := th.Dbms().Transaction(true, th.Perms())
		defer tran.Complete()
		tran.Action(th, "insert { k: 2 } into rotool")
	}
	def("QtInsert", insert)
	def("QtAdmin", func(th *core.Thread) {
		th.Dbms().Admin("destroy rotool", nil, th.Perms())
	})
	def("Rule_qtrule", insert)

	th := core.NewThread(dbmsLocal, core.AllPerms)
	defer th.Close()
	tran := dbmsLocal.Transaction(true, core.AllPerms)
	assert.This(tran.Action(th, "insert { k: 1 } into rotool")).Is(1)
	tran.Complete()

	ctx := testToolContext(dbmsLocal)
	refused := func(query string) {
		t.Helper()
		_, err := queryTool(ctx, query)
		if err == nil {
			t.Fatal("expected read-only error for:", query)
		}
		assert.That(strings.Contains(err.Error(), "not allowed (read-only)"))
	}
	refused("rotool where QtInsert() is k")
	refused("rotool extend x = QtInsert()")
	refused("rotool extend x = QtAdmin()")
	refused("rotool extend qtrule")

	// unchanged, and the parent thread is not affected
	result, err := queryTool(ctx, "rotool")
	assert.This(err).Is(nil)
	assert.This(result.Results).Is("[\n[\"k\"]\n[1]\n]\n")
	parent := ctx.Value(toolThreadKey{}).(*core.Thread)
	insert(parent)
}
