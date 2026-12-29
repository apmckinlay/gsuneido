// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package index

import (
	"fmt"
	"testing"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/index/btree"
	"github.com/apmckinlay/gsuneido/db19/index/ixbuf"
	"github.com/apmckinlay/gsuneido/db19/stor"
)

// GOAMD64=v2 go test -short -run=^$ -bench=OverIter -cpu 4 ./db19/index

// benchTran does not track reads (unlike testTran)
// so the benchmarks measure just the iterator.
type benchTran struct {
	ov *Overlay
}

func (t *benchTran) GetIndexI(string, int) *Overlay   { return t.ov }
func (t *benchTran) Read(string, int, string, string) {}
func (t *benchTran) Num() int                         { return 0 }
func (t *benchTran) GetRecord(uint64) core.Record     { return "" }

const benchRows = 10000

// benchKey(i * 10) are the btree keys, leaving gaps for adds
func benchKey(i int) string {
	return fmt.Sprintf("customer%08d", i)
}

func benchBtree() *btree.T {
	b := btree.NewBuilder(stor.HeapStor(8192))
	for i := range benchRows {
		if !b.Add(benchKey(i*10), uint64(i+1)) {
			panic("duplicate")
		}
	}
	return b.Finish()
}

// benchLayers makes nlayers ixbufs and calls fn to insert into them
func benchLayers(nlayers int, fn func(layers []*ixbuf.T)) []*ixbuf.T {
	layers := make([]*ixbuf.T, nlayers)
	for i := range layers {
		layers[i] = &ixbuf.T{}
	}
	fn(layers)
	return layers
}

type benchCase struct {
	name   string
	layers []*ixbuf.T
}

func benchCases() []benchCase {
	// every returns a function that adds an entry after every n'th btree key,
	// in rotating layers. If op is not 0 it applies to the btree key instead.
	every := func(n int, op uint64) func([]*ixbuf.T) {
		return func(layers []*ixbuf.T) {
			for i, j := 0, 0; i < benchRows; i, j = i+n, j+1 {
				key, off := benchKey(i*10+5), uint64(benchRows+i+1)
				if op != 0 {
					key = benchKey(i * 10)
				}
				layers[j%len(layers)].Insert(key, off|op)
			}
		}
	}
	return []benchCase{
		// typical of an update transaction when there are no recent changes
		{"empty", benchLayers(1, func([]*ixbuf.T) {})},
		// e.g. an increasing key
		{"append", benchLayers(1, func(layers []*ixbuf.T) {
			for i := range 100 {
				layers[0].Insert(benchKey((benchRows+i)*10), uint64(benchRows+i+1))
			}
		})},
		{"add1%", benchLayers(1, every(100, 0))},
		{"add10%", benchLayers(1, every(10, 0))},
		// worst case, the winner changes on every row
		{"interleave", benchLayers(1, every(1, 0))},
		// a cluster of adds, i.e. runs from the ixbuf
		{"runs", benchLayers(1, func(layers []*ixbuf.T) {
			for i := 0; i < benchRows; i += 9 {
				for j := range 9 {
					layers[0].Insert(benchKey(i*10+j+1), uint64(benchRows+i+j+1))
				}
			}
		})},
		{"update10%", benchLayers(1, every(10, ixbuf.Update))},
		{"delete10%", benchLayers(1, every(10, ixbuf.Delete))},
		// un-merged transactions
		{"4layers10%", benchLayers(4, every(10, 0))},
	}
}

var benchModes = []struct {
	name    string
	newIter func(t OiTran) *OverIter
}{
	{"read", func(t OiTran) *OverIter { return NewReadOverIter(t, "", 0) }},
	{"update", func(OiTran) *OverIter { return NewOverIter("", 0) }},
}

// benchOverlay adds an empty mut for update transactions
func benchOverlay(bt *btree.T, layers []*ixbuf.T, mode string) *Overlay {
	ov := &Overlay{bt: bt, layers: layers}
	if mode == "update" {
		ov = ov.Mutable()
	}
	return ov
}

func perRow(b *testing.B, nrows int) {
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(nrows), "ns/row")
}

// BenchmarkOverIterScan iterates over an entire index
func BenchmarkOverIterScan(b *testing.B) {
	bt := benchBtree()
	for _, c := range benchCases() {
		for _, m := range benchModes {
			tran := &benchTran{ov: benchOverlay(bt, c.layers, m.name)}
			b.Run(c.name+"/"+m.name+"/next", func(b *testing.B) {
				b.ReportAllocs()
				n := 0
				for b.Loop() {
					it := m.newIter(tran)
					for it.Next(tran); !it.Eof(); it.Next(tran) {
						n++
					}
				}
				perRow(b, n)
			})
			b.Run(c.name+"/"+m.name+"/prev", func(b *testing.B) {
				b.ReportAllocs()
				n := 0
				for b.Loop() {
					it := m.newIter(tran)
					for it.Prev(tran); !it.Eof(); it.Prev(tran) {
						n++
					}
				}
				perRow(b, n)
			})
		}
	}
}

// BenchmarkOverIterRange reuses an iterator for many small ranges, e.g. a join
func BenchmarkOverIterRange(b *testing.B) {
	const nranges = 1000
	bt := benchBtree()
	for _, c := range benchCases() {
		switch c.name {
		case "empty", "add10%", "4layers10%":
		default:
			continue
		}
		for _, nr := range []int{1, 10} {
			ranges := make([]Range, nranges)
			for i := range ranges {
				j := (i * 7919) % (benchRows - nr)
				ranges[i] = Range{Org: benchKey(j * 10), End: benchKey((j + nr) * 10)}
			}
			for _, m := range benchModes {
				tran := &benchTran{ov: benchOverlay(bt, c.layers, m.name)}
				b.Run(fmt.Sprintf("%s/%drows/%s", c.name, nr, m.name), func(b *testing.B) {
					b.ReportAllocs()
					it := m.newIter(tran)
					i := 0
					for b.Loop() {
						it.Range(ranges[i%nranges])
						i++
						for it.Next(tran); !it.Eof(); it.Next(tran) {
						}
					}
				})
			}
		}
	}
}

// BenchmarkOverIterCursor is one row per transaction, i.e. the overlay changes.
//   - "same" has a new mut for each transaction, but the rest is unchanged
//   - "commits" also has a new layer each time i.e. a busy table
func BenchmarkOverIterCursor(b *testing.B) {
	bt := benchBtree()
	for _, c := range benchCases() {
		switch c.name {
		case "empty", "add10%", "4layers10%":
		default:
			continue
		}
		run := func(name string, next func(i int) *Overlay) {
			b.Run(c.name+"/"+name, func(b *testing.B) {
				b.ReportAllocs()
				tran := &benchTran{}
				it := NewOverIter("", 0)
				i := 0
				for b.Loop() {
					tran.ov = next(i)
					i++
					it.Next(tran)
					if it.Eof() {
						it.Rewind()
					}
				}
			})
		}
		base := &Overlay{bt: bt, layers: c.layers}
		run("same", func(int) *Overlay { return base.Mutable() })
		busy := make([]*Overlay, 16)
		for i := range busy {
			layer := &ixbuf.T{}
			layer.Insert(benchKey(i*1000+7), uint64(3*benchRows+i))
			busy[i] = &Overlay{bt: bt, layers: append(c.layers[:len(c.layers):len(c.layers)], layer)}
		}
		run("commits", func(i int) *Overlay { return busy[i%len(busy)].Mutable() })
	}
}
