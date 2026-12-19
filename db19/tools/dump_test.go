// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestDumpTable(t *testing.T) {
	assert.TestOnlyIndividually(t)
	dbfile := assert.TempCopy(t, "../../suneido.db") // dump can mark as corrupt
	start := time.Now()
	defer os.Remove("tmp.su")
	defer os.Remove("tmp.su.bak")
	n, err := DumpTable(dbfile, "configlib", "tmp.su")
	assert.T(t).This(err).Is(nil)
	fmt.Println("dumped", n, "records in", time.Since(start).Round(time.Millisecond))
}

func TestDumpDatabase(t *testing.T) {
	assert.TestOnlyIndividually(t)
	dbfile := assert.TempCopy(t, "../../suneido.db") // dump can mark as corrupt
	start := time.Now()
	defer os.Remove("tmp.su")
	nTables, nViews, err := DumpDatabase(dbfile, "tmp.su")
	assert.T(t).This(err).Is(nil)
	fmt.Println("dumped", nTables, "tables", nViews, "views in",
		time.Since(start).Round(time.Millisecond))
}

// closeErrorFile closes the real file but reports an error,
// like a network share where a write error only shows up at close.
type closeErrorFile struct {
	*os.File
	err error
}

func (f closeErrorFile) Close() error {
	if err := f.File.Close(); err != nil {
		return err
	}
	return f.err
}

func TestDumpCloseRename(t *testing.T) {
	dir := t.TempDir()
	to := filepath.Join(dir, "test.su")
	check := func(file, expected string) {
		t.Helper()
		b, err := os.ReadFile(file)
		assert.T(t).This(err).Is(nil)
		assert.T(t).This(string(b)).Is(expected)
	}
	tmp := func() *os.File {
		f, err := os.CreateTemp(dir, "gs*.tmp")
		assert.T(t).This(err).Is(nil)
		_, err = f.WriteString("new")
		assert.T(t).This(err).Is(nil)
		return f
	}
	assert.T(t).This(os.WriteFile(to, []byte("old"), 0644)).Is(nil)

	// errors must not replace the existing dump
	unchanged := func() {
		t.Helper()
		check(to, "old")
		_, err := os.Stat(to + ".bak")
		assert.T(t).That(os.IsNotExist(err))
	}

	f := tmp()
	f.Close() // so Sync gets an error
	assert.T(t).That(dumpCloseRename(f, to) != nil)
	unchanged()

	closeErr := errors.New("close error")
	err := dumpCloseRename(closeErrorFile{File: tmp(), err: closeErr}, to)
	assert.T(t).This(err).Is(closeErr)
	unchanged()

	assert.T(t).This(dumpCloseRename(tmp(), to)).Is(nil)
	check(to, "new")
	check(to+".bak", "old")
}
