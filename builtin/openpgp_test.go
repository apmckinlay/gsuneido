// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/openpgputil"
)

func TestOpenPGPRenameFails(t *testing.T) {
	assert := assert.T(t)
	dir := t.TempDir()
	from := filepath.Join(dir, "from")
	to := filepath.Join(dir, "to")
	assert.This(os.WriteFile(from, []byte("x"), 0600)).Is(nil)
	// a non-empty directory can't be removed to make way for the backup
	assert.This(os.MkdirAll(filepath.Join(to+".bak", "sub"), 0700)).Is(nil)
	synctest.Test(t, func(*testing.T) { // to skip the retry delays
		assert.This(func() {
			opgpFile[Value](&Thread{}, SuStr("pass"), SuStr(from), SuStr(to), symEncrypt)
		}).Panics("OpenPGP: remove")
	})
	_, err := os.Stat(to)
	assert.That(os.IsNotExist(err))
	files, err := os.ReadDir(dir)
	assert.This(err).Is(nil)
	assert.Msg("temp file should be removed").This(len(files)).Is(2)
}

// limitedWriter fails after n writes, like a full disk
type limitedWriter struct {
	n int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if w.n <= 0 {
		return 0, errors.New("disk full")
	}
	w.n--
	return len(p), nil
}

// TestOpenPGPWriteFails checks that a failure of any write is reported,
// including the final ones that are done by Close
func TestOpenPGPWriteFails(t *testing.T) {
	publicKey, _, err := openpgputil.GenerateArmoredKeyPair(
		"name", "name@example.com", "", 1024) // small key for speed
	assert.T(t).This(err).Is(nil)
	test := func(encrypt func(dst io.Writer)) {
		t.Helper()
		const lots = 1000
		w := &limitedWriter{n: lots}
		encrypt(w)
		nwrites := lots - w.n
		assert.T(t).That(0 < nwrites && nwrites < lots)
		for n := range nwrites {
			assert.T(t).Msg("write", n, "of", nwrites).
				This(func() { encrypt(&limitedWriter{n: n}) }).
				Panics("disk full")
		}
	}
	test(func(dst io.Writer) {
		symEncrypt(SuStr("pass"), strings.NewReader("hello"), dst)
	})
	test(func(dst io.Writer) {
		asymEncrypt(publicKey, strings.NewReader("hello"), dst)
	})
}
