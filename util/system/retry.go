// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package system

import (
	"math/rand/v2"
	"time"
)

// Retry calls fn until it succeeds, up to 5 times, with increasing delays.
// It returns the last error.
func Retry(fn func() error) error {
	for i := 8; i <= 64; i *= 2 {
		if fn() == nil {
			return nil
		}
		time.Sleep(time.Millisecond * time.Duration(i+rand.IntN(i)))
	}
	return fn() // so the last delay is not wasted
}
