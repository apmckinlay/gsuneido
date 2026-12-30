// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestSpawnNoWait checks that Spawn with NOWAIT does not wait for the process
// and does not leave a zombie
func TestSpawnNoWait(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh, and Windows does not have zombie processes")
	}
	assert := assert.T(t)
	file := filepath.Join(t.TempDir(), "test.txt")
	fn := compile.Constant(`function (file) {
		return Spawn(1, "sh", "-c", "` + waitForGo + `; echo hello >'" $ file $ "'", file)
		}`)
	pid := ToInt((&Thread{}).Call(fn, StrVal(file)))
	assert.That(pid > 0)
	_, err := os.Stat(file)
	assert.Msg("should not wait").That(os.IsNotExist(err))
	letGo(t, file)
	checkReaped(t, pid)
	s, err := os.ReadFile(file)
	assert.This(err).Is(nil)
	assert.This(string(s)).Is("hello\n")
}
