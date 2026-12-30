// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package system

import (
	"errors"
	"io/fs"
	"os"
)

// RenameBak renames from to to, keeping any existing to as to.bak
func RenameBak(from string, to string) error {
	err := Retry(func() error { return ignoreNotExist(os.Remove(to + ".bak")) })
	if err != nil {
		return err
	}
	err = Retry(func() error { return ignoreNotExist(os.Rename(to, to+".bak")) })
	if err != nil {
		return err
	}
	return Retry(func() error { return os.Rename(from, to) })
}

// ignoreNotExist is used inside Retry because
// there is no point waiting for a file that does not exist
func ignoreNotExist(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
