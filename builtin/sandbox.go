// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/apmckinlay/gsuneido/core"
)

// The sandbox belongs to the thread, see core.ThreadContext.
// Child threads inherit it and it lasts as long as the thread.

// newSandbox returns the root directory for a new sandbox
func newSandbox() string {
	root, err := os.Getwd()
	if err != nil {
		panic("sandbox: " + err.Error())
	}
	return filepath.Clean(root)
}

func sandboxed(th *core.Thread) bool {
	return th.Sandbox() != ""
}

func guardSandbox(th *core.Thread, op string) {
	if sandboxed(th) {
		panic("sandbox: " + op + " disabled")
	}
}

func sandboxPath(th *core.Thread, op, name string) (string, error) {
	root := th.Sandbox()
	if root == "" {
		return name, nil
	}
	if root == core.NoFiles {
		panic("sandbox: " + op + " disabled on the server")
	}
	if filepath.IsAbs(name) {
		return "", fmt.Errorf("%s: absolute paths disabled in sandbox (%s)", op, name)
	}
	if filepath.VolumeName(name) != "" {
		return "", fmt.Errorf("%s: volume paths disabled in sandbox", op)
	}
	if strings.HasPrefix(name, string(filepath.Separator)) {
		return "", fmt.Errorf("%s: root-relative paths disabled in sandbox", op)
	}
	if hasDotDot(name) {
		return "", fmt.Errorf("%s: parent paths disabled in sandbox", op)
	}
	cleaned := filepath.Clean(name)
	full := filepath.Join(root, cleaned)
	rel, err := filepath.Rel(root, full)
	if err != nil {
		return "", fmt.Errorf("%s: invalid path", op)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s: path outside sandbox", op)
	}
	if !withinRealRoot(root, full) {
		return "", fmt.Errorf("%s: path outside sandbox", op)
	}
	return full, nil
}

// withinRealRoot checks that symlinks do not lead outside the sandbox root.
// The path may not exist yet (e.g. a file about to be created),
// so the deepest existing ancestor is resolved instead.
func withinRealRoot(root, full string) bool {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	existing := full
	for {
		real, err := filepath.EvalSymlinks(existing)
		if err == nil {
			rel, err := filepath.Rel(realRoot, real)
			return err == nil && rel != ".." &&
				!strings.HasPrefix(rel, ".."+string(filepath.Separator))
		}
		if !os.IsNotExist(err) {
			return false
		}
		// A dangling symlink must not be treated as a missing path,
		// since creating through it would write outside the root.
		if _, lerr := os.Lstat(existing); lerr == nil {
			return false
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return false
		}
		existing = parent
	}
}

func hasDotDot(name string) bool {
	path := filepath.ToSlash(name)
	parts := strings.Split(path, "/")
	for _, part := range parts {
		if part == ".." {
			return true
		}
	}
	return false
}
