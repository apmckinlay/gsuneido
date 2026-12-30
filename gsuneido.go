// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/apmckinlay/gsuneido/builtin"
	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stats"
	"github.com/apmckinlay/gsuneido/db19/tools"
	"github.com/apmckinlay/gsuneido/dbms"
	"github.com/apmckinlay/gsuneido/options"
	"github.com/apmckinlay/gsuneido/util/dbg"
	"github.com/apmckinlay/gsuneido/util/exit"
	"github.com/apmckinlay/gsuneido/util/str"
	"github.com/apmckinlay/gsuneido/util/system"
	// sync "github.com/sasha-s/go-deadlock"
)

// only allow building on 64 bit systems
type _ [strconv.IntSize - 64]byte

var builtDate = "Jan 23 2023 12:34" // set by: go build -ldflags "-X main.builtDate=..."
var mode = ""                       // set by: go build -ldflags "-X main.mode=gui"

var help = `options:
	-check
	-c[lient][=ipaddress] (default 127.0.0.1)
	-compact[=old] (=old converts to the old format)
	-d[ump] [table]
	-fullcheck
	-h[elp] or -?
	-l[oad] [table] (or @filename)
	-p[ass]p[hrase]=string (for -load)
	-p[ort][=#] (default 3147)
	-repair
	-s[erver]
	-v[ersion]
	-w[eb][=#] (default -port + 1)`

var mainThread Thread

var _ = AddInfo("windows.errlog", &options.ErrorLog)

func main() {
	// Importing net/http/pprof enables heap profiling, which is about 3% of cpu.
	// Remove this to use debug/pprof/heap or allocs.
	runtime.MemProfileRate = 0

	/* view with: go tool pprof -http :8888 cpu.prof
	f, err := os.Create("cpu.prof")
	if err != nil {
		log.Fatal(err)
	}
	if err = pprof.StartCPUProfile(f); err != nil {
		log.Fatal(err)
	}
	fmt.Println("STARTED")
	exit.Add("pprof", func() {
		pprof.StopCPUProfile()
		f.Close()
		fmt.Println("STOPPED")
	}) */

	options.BuiltDate = builtDate
	options.Mode = mode
	options.Parse(getargs())
	if options.Action == "client" {
		options.ErrorLog = builtin.ErrlogDir() + "suneido" + options.Port + ".err"
	}
	Exit = exit.Exit
	if mode == "gui" {
		redirect()
	} else {
		svc, err := system.Service("gSuneido", redirect, exit.RunFuncs)
		if err != nil {
			Fatal(err)
		}
		if svc {
			Exit = system.StopService
		}
	}

	Libload = libload // dependency injection
	mainThread.Name = "main"
	mainThread.SetSviews(new(Sviews))
	MainThread = &mainThread

	switch options.Action {
	case "":
		break
	case "server":
		if mode == "gui" {
			Fatal("Please use gsport for server mode")
		}
		runServer() // does not return
	case "dump":
		t := time.Now()
		if options.Arg == "" {
			nTables, nViews, err := tools.DumpDatabase("suneido.db", "database.su")
			ck(err)
			Alert("dumped", nTables, "tables", nViews, "views in",
				time.Since(t).Round(time.Millisecond))
		} else {
			table := strings.TrimSuffix(options.Arg, ".su")
			nrecs, err := tools.DumpTable("suneido.db", table, table+".su")
			ck(err)
			Alert("dumped", nrecs, "records from", table,
				"in", time.Since(t).Round(time.Millisecond))
		}
		os.Exit(0)
	case "load":
		t := time.Now()
		privateKey := ""
		if options.Passphrase != "" {
			buf, err := io.ReadAll(os.Stdin)
			ck(err)
			privateKey = string(buf)
		}
		from := "database.su"
		table := ""
		if options.Arg != "" {
			if strings.HasPrefix(options.Arg, "@") {
				from = options.Arg[1:]
			} else {
				table = options.Arg
			}
		}
		if table == "" {
			nTables, nViews, err := tools.LoadDatabase(from, "suneido.db",
				privateKey, options.Passphrase)
			ck(err)
			Alert("loaded", nTables, "tables", nViews, "views in",
				time.Since(t).Round(time.Millisecond))
		} else {
			table = strings.TrimSuffix(table, ".su")
			n, err := tools.LoadTable(table, "suneido.db")
			ck(err)
			Alert("loaded", n, "records to", table,
				"in", time.Since(t).Round(time.Millisecond))
		}
		os.Exit(0)
	case "compact":
		t := time.Now()
		// compact writes the new format unless -compact=old
		newFormat := options.Arg != "old"
		nTables, nViews, oldSize, newSize, err := tools.Compact("suneido.db", newFormat)
		ck(err)
		oldSize /= 1024 * 1024
		newSize /= 1024 * 1024
		Alert("compacted", nTables, "tables", nViews, "views",
			"in", time.Since(t).Round(time.Millisecond),
			oldSize, "-", (int(oldSize) - int(newSize)), "=", newSize, "mb")
		os.Exit(0)
	case "check", "fullcheck":
		t := time.Now()
		ck(db19.CheckDatabase("suneido.db", options.Action == "fullcheck"))
		Alert("checked database in", time.Since(t).Round(time.Millisecond))
		os.Exit(0)
	case "repair":
		t := time.Now()
		err := db19.CheckDatabase("suneido.db", false)
		if err == nil {
			Alert("database ok")
		} else {
			msg, err := db19.Repair("suneido.db", err)
			ck(err)
			Alert(msg,
				"\nrepaired database in", time.Since(t).Round(time.Millisecond))
		}
		os.Exit(0)
	case "version":
		Alert("gSuneido " + options.BuiltStr())
		os.Exit(0)
	case "help":
		Alert(help)
		os.Exit(0)
	case "client":
		if options.WebServer {
			options.DbStatus.Store("")
			startHttpStatus(nil)
		}
		dbms.VersionMismatch = versionMismatch
		// deliberately nil to tell libload to rely on the server
		options.LibraryTags = nil
	case "printstates":
		db19.PrintStates("suneido.db", false)
		os.Exit(0)
	case "checkstates":
		db19.PrintStates("suneido.db", true)
		os.Exit(0)
	case "error":
		Fatal(options.Error)
	default:
		Alert("invalid action:", options.Action)
		os.Exit(1)
	}
	defer func() {
		if e := recover(); e != nil {
			log.Println("ERROR:", e, "(exiting)")
			dbg.PrintStack()
			Exit(1)
		}
		Exit(0)
	}()
	if options.Action == "client" {
		conn := dbms.ConnectClient(options.Arg, options.Port)
		client := dbms.NewDbmsClient(conn)
		mainThread.SetDbms(client.NewSession())
		if mode == "gui" {
			log.SetFlags(log.Ldate | log.Ltime | log.Lmsgprefix)
			sendErrorLog(mainThread.Dbms(), mainThread.SessionId(""))
		}
	} else { // standalone
		dbmsLocal := startDbms()
		mainThread.SetDbms(dbms.Unauth(dbmsLocal))
		if options.WebServer {
			options.DbStatus.Store("")
			startHttpStatus(dbmsLocal)
		}
	}
	if mode == "gui" {
		run("Init()")
		exitcode := builtin.Run()
		Exit(exitcode)
	} else {
		run("Init.Repl()")
		repl()
	}
}

func getargs() []string {
	args := os.Args[1:]
	if len(args) > 0 {
		return args
	}
	b, err := os.ReadFile("suneido.args")
	if errors.Is(err, os.ErrNotExist) {
		var path string // not := because that would shadow err
		path, err = os.Executable()
		ck(err)
		path = filepath.Dir(path) + "/suneido.args"
		b, err = os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return args
		}
	}
	ck(err)
	s := strings.TrimSpace(string(b))
	args = builtin.SplitCommand(s)
	return args
}

func redirect() {
	if err := system.Redirect(options.ErrorLog); err != nil {
		Fatal("Redirect failed:", err)
	}
}

func versionMismatch(s string) {
	defer func() {
		if err := recover(); err != nil {
			Fatal("VersionMismatch:", err)
		}
	}()
	fn := compile.NamedConstant("stdlib", "VersionMismatch", s, nil)
	mainThread.Call(fn)
	exit.Exit(0)
}

func run(src string) {
	defer func() {
		if e := recover(); e != nil {
			LogUncaught(&mainThread, src, e)
			Fatal("ERROR: from", src, e)
		}
	}()
	compile.EvalString(&mainThread, src)
}

func ck(err error) {
	if err != nil {
		Fatal(err)
	}
}

func sendErrorLog(d IDbms, sessionId string) {
	defer func() {
		recover() // ignore errors, in particular "not authorized"
	}()
	d.Cursors() // test whether authorized
	dbms.SendErrorLog(d, sessionId)
}

// runServer does not return
func runServer() {
	dbmsLocal := startDbms()
	mainThread.SetDbms(dbms.Unauth(dbmsLocal))
	startHttpStatus(dbmsLocal)
	go stats.MonitorFaults()
	run("Init()")
	options.DbStatus.Store("")
	exit.Add("stop server", stopServer)
	dbms.Server(dbmsLocal)
	log.Fatalln("FATAL: server should not return")
}

func stopServer() {
	exit.Progress("server stopping")
	httpServer.Close()
	dbms.StopServer()
	exit.Progress("server stopped")
}

// startDbms opens the database for the lifetime of the process.
// It must only be called once because it registers exit functions.
func startDbms() *dbms.DbmsLocal {
	startstop := mode != "gui" && !isTerminal(os.Stderr)
	if startstop {
		log.Println("start")
	}
	db := openDb()
	db.StartBusy()
	exit.Add("close database", func() {
		exit.Progress("database closing")
		db.CloseKeepMapped() // keep mapped to avoid errors during shutdown
		exit.Progress("database closed")
		if startstop {
			heap := builtin.HeapSys()
			log.Println("stop, heap:", heap/(1024*1024), "mb,",
				"in use:", heapInUse()/(1024*1024), "mb,",
				"goroutines:", runtime.NumGoroutine())
		}
	})
	// separate from "close database" so an error doesn't prevent closing,
	// and added after it so that it runs before it
	exit.Add("busy", db.ExitBusy)
	// go checkState()
	return dbms.NewDbmsLocal(db)
}

// openDbms is for tests and benchmarks, it can be opened and closed repeatedly
func openDbms() *dbms.DbmsLocal {
	return dbms.NewDbmsLocal(openDb())
}

func openDb() *db19.Database {
	var err error
	db, err := db19.OpenDatabase("suneido.db")
	if errors.Is(err, fs.ErrNotExist) {
		runCommandLine()
		exit.Exit(0)
	}
	if errors.Is(err, fs.ErrPermission) {
		Fatal(err)
	}
	if err != nil {
		if !AlertCancel("ERROR:", err, "\nwill try to repair") {
			Fatal("database corrupt, not repaired")
		}
		options.DbStatus.Store("repairing")
		msg, err := db19.Repair("suneido.db", err)
		if err != nil {
			Fatal("repair:", err)
		}
		Alert(msg)
		db, err = db19.OpenDatabase("suneido.db")
		if err != nil {
			Fatal("open:", err)
		}
		options.DbStatus.Store("starting")
	}
	// values written to the database must use its pack format
	SetNewPackFormat(db.NewFormat())
	db19.StartTimestamps()
	db19.StartConcur(db, persistInterval())
	return db
}

func heapInUse() uint64 {
	sample := make([]metrics.Sample, 1)
	sample[0].Name = "/gc/heap/live:bytes"
	metrics.Read(sample)
	return sample[0].Value.Uint64()
}

func runCommandLine() {
	cmd := options.CmdLine
	if len(cmd) > 1 && cmd[0] == '"' && cmd[len(cmd)-1] == '"' {
		cmd = cmd[1 : len(cmd)-1]
	}
	if cmd == "" {
		return
	}
	defer func() {
		if err := recover(); err != nil {
			Fatal("runCommandLine:", err)
		}
	}()
	if s, err := os.ReadFile(cmd); err == nil {
		fn := compile.NamedConstant("", "runCommandLine", string(s), nil)
		mainThread.Call(fn)
		return
	}
	compile.EvalString(&mainThread, cmd)
}

func persistInterval() time.Duration {
	d := 60 * time.Second
	if options.Mode == "gui" {
		d = 10 * time.Second
	}
	return d
}

// func checkState() {
// 	for {
// 		state := db.GetState()
// 		cksum := state.Meta.Cksum()
// 		// read meta to verify checksums
// 		schemaOff, infoOff := state.Meta.Offsets()
// 		if schemaOff != 0 {
// 			hamt.ReadChain[string](db.Store, schemaOff, meta.ReadSchema)
// 		}
// 		if infoOff != 0 {
// 			hamt.ReadChain[string](db.Store, infoOff, meta.ReadInfo)
// 		}
// 		time.Sleep(50 * time.Millisecond) // adjust for overhead
// 		// recalculate checksum to verify Meta hasn't been mutated
// 		assert.That(state.Meta.Cksum() == cksum)
// 	}
// }

// REPL -------------------------------------------------------------

var prompt = func(s string) { fmt.Fprintln(os.Stderr, s) }

func repl() {
	builtin.InheritHandles = true
	defer log.SetFlags(log.Flags())
	log.SetFlags(log.Ltime)
	log.SetPrefix("")

	if !isTerminal(os.Stderr) {
		prompt = func(string) {}
	}

	builtin.DefDef()
	// builtin.DefConcat()

	built := options.BuiltStr()
	if options.Action == "client" {
		built += " - client"
	}
	prompt(built)
	prompt("Press Enter twice (i.e. blank line) to execute, q to quit")
	for {
		prompt("~~~")
		src := ""
		for {
			line, err := builtin.ReadStdinLine()
			line = strings.TrimRight(line, " \t\r\n")
			if line == "q" || (err != nil && (err != io.EOF || src == "")) {
				return
			}
			if line == "" {
				break
			}
			src += line + "\n"
		}
		eval(src)
	}
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice == os.ModeCharDevice
}

func eval(src string) {
	defer func() {
		if e := recover(); e != nil {
			LogUncaught(&mainThread, "repl", e)
		}
	}()
	src = "function () {\n" + src + "\n}"
	v, results := compile.Checked(&mainThread, src)
	for _, s := range results {
		fmt.Println("(" + s + ")")
	}
	fn := v.(*SuFunc)
	// fmt.Println(DisasmMixed(fn, src))

	perms := mainThread.Perms()
	sviews := mainThread.Sviews()
	mainThread.Reset()
	mainThread.SetPerms(perms)
	mainThread.SetSviews(sviews)
	result := mainThread.Call(fn)
	if result != nil {
		fmt.Println(WithType(result)) // NOTE: doesn't use ToString
	} else if len(mainThread.ReturnMulti) > 0 {
		for _, v := range slices.Backward(mainThread.ReturnMulti) {
			fmt.Println(WithType(v))
		}
	}
}

//-------------------------------------------------------------------

// libload loads a name from the dbms
func libload(th *Thread, name string) (result Value, e any) {
	defer func() {
		if e = recover(); e != nil {
			// fmt.Println("INFO: error loading", name, e)
			// dbg.PrintStack()
			result = nil
		}
	}()
	defs := th.Dbms().LibGet(name)
	ovLib, ovSrc := LibraryOverrides.Get(name)
	for i := 0; i < len(defs); i += 2 {
		libtag := defs[i]
		lib := str.BeforeLast(libtag, "__")
		tag := libtag[len(lib):]
		src := defs[i+1]
		if lib == ovLib {
			src = ovSrc
			ovSrc = "" // only compile once
		}
		if options.LibraryTags != nil &&
			!slices.Contains(options.LibraryTags, tag) {
			continue
		}
		if src != "" {
			result = llcompile(libtag, name, src, result)
		}
	}
	if ovLib == "" && ovSrc != "" {
		result = llcompile("", name, ovSrc, result)
	}
	return result, nil
}

func llcompile(lib, name, src string, prevDef Value) Value {
	// want to pass the name from the start (rather than adding after)
	// so it propagates to nested Named values
	return compile.NamedConstant(lib, name, src, prevDef)
}
