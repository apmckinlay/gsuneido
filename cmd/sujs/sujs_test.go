// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package main

import (
	"io"
	"strings"
	"testing"

	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestPrefixWriter(t *testing.T) {
	r, w := io.Pipe()
	go func() {
		for _, s := range []string{"one\n", "two\nthree\n", "four\n"} {
			io.WriteString(w, s) // separate writes, so separate reads
		}
		w.Close()
	}()
	var sb strings.Builder
	_, err := io.Copy(&prefixWriter{prefix: "> ", w: &sb}, r)
	assert.T(t).This(err).Is(nil)
	assert.T(t).This(sb.String()).Is("> one\n> two\n> three\n> four\n")
}
