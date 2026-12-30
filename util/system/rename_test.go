// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package system

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestRenameBak(t *testing.T) {
	dir := t.TempDir()
	from := filepath.Join(dir, "from")
	to := filepath.Join(dir, "to")
	check := func(file, expected string) {
		t.Helper()
		s, err := os.ReadFile(file)
		assert.T(t).This(err).Is(nil)
		assert.T(t).This(string(s)).Is(expected)
	}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		rename := func(content string) {
			t.Helper()
			assert.T(t).This(os.WriteFile(from, []byte(content), 0600)).Is(nil)
			assert.T(t).This(RenameBak(from, to)).Is(nil)
			check(to, content)
		}
		rename("one") // no to or bak
		rename("two") // no bak
		check(to+".bak", "one")
		rename("three")
		check(to+".bak", "two")
		// missing files should not cause retries
		assert.T(t).This(time.Since(start)).Is(time.Duration(0))

		// a missing from is an error
		assert.T(t).That(os.IsNotExist(RenameBak(from, to)))
	})
}

func TestRetry(t *testing.T) {
	test := func(nfail, ncalls int, expected error) {
		t.Helper()
		synctest.Test(t, func(t *testing.T) {
			n := 0
			err := Retry(func() error {
				n++
				if n <= nfail {
					return errFail
				}
				return nil
			})
			assert.T(t).This(err).Is(expected)
			assert.T(t).This(n).Is(ncalls)
		})
	}
	test(0, 1, nil)
	test(2, 3, nil)
	test(4, 5, nil)
	test(99, 5, errFail)
}

var errFail = errors.New("fail")
