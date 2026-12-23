// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

// dbstats walks a database and reports statistics about it,
// mostly about how much space format changes could save.
// It opens the database read-only and changes nothing.
//
// Usage: dbstats [-stats a,b,...] [-sample n] [dir]
//
// dir is the directory containing suneido.db, default is the current directory.
//
// The walk over the database is in visit.go.
// Each statistic is a Visitor in its own file (stat_*.go).
// To add one, add a file that calls Register in an init function.
//
// Record sizes are compared after compaction, i.e. without deleted columns.
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strings"

	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stor"
)

var sample = flag.Int("sample", 1, "only visit every n'th record and key")
var statsList = flag.String("stats", "", "comma separated statistics to gather (default all)")
var cpuprofile = flag.String("cpuprofile", "", "write a cpu profile to this file")

func main() {
	log.SetFlags(0)
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr,
			"usage: dbstats [-stats a,b,...] [-sample n] [dir]")
		fmt.Fprintln(os.Stderr,
			"dir is the directory containing suneido.db (default \".\")")
		flag.PrintDefaults()
		fmt.Fprintln(os.Stderr, "statistics:", strings.Join(statNames(), ","))
	}
	flag.Parse()
	dir := "."
	switch flag.NArg() {
	case 0:
	case 1:
		dir = flag.Arg(0)
	default:
		flag.Usage()
		os.Exit(2)
	}
	dbfile := filepath.Join(dir, "suneido.db")
	visitors, err := selectVisitors(*statsList)
	if err != nil {
		log.Fatalln(err)
	}
	db, err := db19.OpenDb(dbfile, stor.Read, false)
	if err != nil {
		log.Fatalln(err)
	}
	defer db.Close()
	if *cpuprofile != "" {
		f, err := os.Create(*cpuprofile)
		if err != nil {
			log.Fatalln(err)
		}
		pprof.StartCPUProfile(f)
		defer pprof.StopCPUProfile()
	}
	info := walk(db, visitors, *sample, isTerminal())
	info.File = dbfile
	report(os.Stdout, info, visitors)
}

func isTerminal() bool {
	fi, err := os.Stderr.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func report(w io.Writer, db *Db, visitors []Visitor) {
	format := "gsndo004 (old format)"
	if db.NewFormat {
		format = "gsndo005 (new format)"
	}
	fmt.Fprintln(w, "dbstats", db.File)
	fmt.Fprintf(w, "  database file %s, %s\n", Mb(int(db.FileSize)), format)
	if db.Sample > 1 {
		fmt.Fprintln(w, "  sampling every", db.Sample, "records and keys")
	}
	fmt.Fprintf(w, "  tables %d, records %d, stored %s, after compaction %s\n",
		db.Ntables, db.Nrecs, Mb(db.Stored), Mb(db.Compacted))
	fmt.Fprintf(w, "  index btrees %s, keys %d\n", Mb(db.BtreeBytes), db.Nkeys)
	for _, v := range visitors {
		v.Results(w, db)
	}
}
