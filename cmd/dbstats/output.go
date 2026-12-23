// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package main

import (
	"fmt"
	"io"
)

// output helpers shared by the statistics

// section prints a blank line and a title
func section(w io.Writer, title string) {
	fmt.Fprintln(w)
	fmt.Fprintln(w, title)
}

// line prints a saving, before - after, as bytes and a percentage of before
func line(w io.Writer, name string, before, after int) {
	fmt.Fprintf(w, "    %-22s saves %10s  %6s\n",
		name, mb(before-after), pct(before-after, before))
}

func mb(n int) string {
	switch {
	case n >= 1_000_000_000 || n <= -1_000_000_000:
		return fmt.Sprintf("%.2f GB", float64(n)/1e9)
	case n >= 1_000_000 || n <= -1_000_000:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	case n >= 1_000 || n <= -1_000:
		return fmt.Sprintf("%.1f KB", float64(n)/1e3)
	}
	return fmt.Sprintf("%d B", n)
}

func pct(x, of int) string {
	if of == 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", 100*float64(x)/float64(of))
}

func ratio(in, out int) float64 {
	if out == 0 {
		return 0
	}
	return float64(in) / float64(out)
}

func avg(x, n int) float64 {
	if n == 0 {
		return 0
	}
	return float64(x) / float64(n)
}
