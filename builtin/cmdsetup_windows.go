// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"os/exec"
	"syscall"
)

func cmdSetup(cmd *exec.Cmd, command string, inherit bool) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:          command,
		CreationFlags:    0x08000000, // CREATE_NO_WINDOW
		NoInheritHandles: !inherit,
	}
}

// cmdRelease is for when we are not going to wait for the process.
// Windows does not have zombies so we only need to close the handle.
func cmdRelease(cmd *exec.Cmd) {
	cmd.Process.Release()
}
