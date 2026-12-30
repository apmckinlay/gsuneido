package llm

import (
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/dbms"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestCodeTool(t *testing.T) {
	assert := assert.T(t)
	db := db19.CreateDb(stor.HeapStor(8192))
	db.CheckerSync()
	db19.StartConcur(db, 50*time.Millisecond)
	dbmsLocal := dbms.NewDbmsLocal(db)

	// Create stdlib table
	dbmsLocal.AdminTest("create stdlib (name, text, lib_before_text, group) key(name, group)")

	// Insert a record
	th := core.NewThread(dbmsLocal, nil)
	tran := dbmsLocal.Transaction(true, core.AllPerms)
	n := tran.Action(th, "insert { name: 'Foo', text: 'function(){}', lib_before_text: '', group: -1 } into stdlib")
	assert.This(n).Is(1)
	tran.Complete()

	// Verify insert
	rt := dbmsLocal.Transaction(false, core.AllPerms)
	q := rt.Query(&core.Thread{}, "stdlib", nil)
	row, _, _ := q.Get(th, core.Next)
	assert.That(!row.Eof())
	rt.Complete()

	// Test codeTool
	res, err := readCodeTool(testToolContext(dbmsLocal), "stdlib", "Foo", 1, codeLineLimit, true)
	if err != nil {
		t.Fatal(err)
	}
	assert.This(res.Library).Is("stdlib")
	assert.This(res.Name).Is("Foo")
	assert.This(res.Text).Is("function(){}")
	assert.This(res.StartLine).Is(1)
	assert.This(res.TotalLines).Is(1)
	assert.That(!res.HasMore)
	assert.This(res.Diff).Is(nil)

	// Test start_line past end
	res, err = readCodeTool(testToolContext(dbmsLocal), "stdlib", "Foo", 2, codeLineLimit, true)
	if err != nil {
		t.Fatal(err)
	}
	assert.This(res.Text).Is("")
	assert.This(res.StartLine).Is(2)
	assert.This(res.TotalLines).Is(1)
	assert.That(res.HasMore)
	assert.That(res.Diff == nil)

	// Test invalid library
	_, err = readCodeTool(testToolContext(dbmsLocal), "nonexistent", "Foo", 1, codeLineLimit, true)
	assert.That(err != nil)
	assert.This(err.Error()).Is("library not found: nonexistent")

	// Test invalid name
	_, err = readCodeTool(testToolContext(dbmsLocal), "stdlib", "invalid name", 1, codeLineLimit, true)
	assert.That(err != nil)
	assert.This(err.Error()).Is("invalid name: invalid name")

	// Test invalid start_line
	_, err = readCodeTool(testToolContext(dbmsLocal), "stdlib", "Foo", 0, codeLineLimit, true)
	assert.That(err != nil)
	assert.This(err.Error()).Is("start_line must be >= 1")

	// Test not found
	_, err = readCodeTool(testToolContext(dbmsLocal), "stdlib", "NonExistent", 1, codeLineLimit, true)
	assert.That(err != nil)
	assert.This(err.Error()).Is("code not found for: NonExistent in stdlib")
}

func TestIsValidName(t *testing.T) {
	assert := assert.T(t)
	assert.True(isValidName("Object"))
	assert.True(isValidName("MyClass_1"))
	assert.True(isValidName("Is_Empty?"))
	assert.True(isValidName("Do_Something!"))

	assert.False(isValidName("lowerCase"))
	assert.False(isValidName("1Number"))
	assert.False(isValidName("_Underscore"))
	assert.False(isValidName("Space Name"))
	assert.False(isValidName("Hyphen-Name"))
}

func TestSliceCode(t *testing.T) {
	assert := assert.T(t)
	text := "a\nb\nc"
	snippet, total, hasMore := sliceCode(text, 1, 2)
	assert.This(snippet).Is("a\nb")
	assert.This(total).Is(3)
	assert.That(hasMore)

	snippet, total, hasMore = sliceCode(text, 2, 2)
	assert.This(snippet).Is("b\nc")
	assert.This(total).Is(3)
	assert.That(hasMore)

	snippet, total, hasMore = sliceCode(text, 4, 2)
	assert.This(snippet).Is("")
	assert.This(total).Is(3)
	assert.That(hasMore)

	snippet, total, hasMore = sliceCode(text, 1, 5)
	assert.This(snippet).Is("a\nb\nc")
	assert.This(total).Is(3)
	assert.That(!hasMore)
}

func TestAddLineNumbers(t *testing.T) {
	assert := assert.T(t)
	result := addLineNumbers("a\nb\nc", 1)
	assert.This(result).Is("[   1]a\n[   2]b\n[   3]c")

	result = addLineNumbers("a\nb\nc", 10)
	assert.This(result).Is("[  10]a\n[  11]b\n[  12]c")

	result = addLineNumbers("", 1)
	assert.This(result).Is("")
}
