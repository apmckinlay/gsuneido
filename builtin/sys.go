// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"runtime"
	"strings"

	. "github.com/apmckinlay/gsuneido/core"
)

var sysMem = systemMemory() // cache

var _ = builtin(SystemMemory, "() :number")

func SystemMemory() Value {
	return IntVal(sysMem)
}

var _ = builtin(MemoryArena, "() :number")

func MemoryArena() Value {
	return IntVal(HeapSys())
}

func HeapSys() uint64 {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return ms.HeapSys
}

var _ = builtin(GetCurrentDirectory, "() :string")

func GetCurrentDirectory() Value {
	dir, err := os.Getwd()
	if err != nil {
		panic("GetCurrentDirectory: " + err.Error())
	}
	return StrVal(dir)
}

// NOTE: temp file is NOT deleted automatically on exit
// (same as cSuneido, but different from jSuneido)
var _ = builtin(GetTempFileName, "(path :string, prefix :string) :string")

func GetTempFileName(th *Thread, args []Value) Value {
	tmpDir := ToStr(args[0])
	if sandboxed(th) {
		p, err := sandboxPath(th, "GetTempFileName", tmpDir)
		if err != nil {
			panic(err.Error())
		}
		tmpDir = p
	}
	f, err := os.CreateTemp(tmpDir, ToStr(args[1])+"*.tmp")
	if err != nil {
		panic("GetTempFileName: " + err.Error())
	}
	filename := f.Name()
	f.Close()
	filename = strings.ReplaceAll(filename, `\`, `/`)
	return StrVal(filename)
}

var _ = builtin(CreateDir, "(dirname :string) :string|true")

func CreateDir(th *Thread, args []Value) Value {
	path := ToStr(args[0])
	if sandboxed(th) {
		p, err := sandboxPath(th, "CreateDir", path)
		if err != nil {
			th.ReturnThrow = true
			return StrCat("CreateDir: ", err.Error())
		}
		path = p
	}
	err := os.Mkdir(path, 0755)
	if errors.Is(err, os.ErrExist) {
		if info, err2 := os.Stat(path); err2 == nil && info.Mode().IsDir() {
			// not return-throw
			return StrCat("CreateDir ", path, ": already exists")
		}
		err = errors.New(path + ": exists but is not a directory")
	}
	if err != nil {
		th.ReturnThrow = true
		return StrCat("CreateDir: ", err.Error())
	}
	return True
}

var _ = builtin(EnsureDir, "(dirname :string) :string|true")

func EnsureDir(th *Thread, args []Value) Value {
	path := ToStr(args[0])
	if sandboxed(th) {
		p, err := sandboxPath(th, "EnsureDir", path)
		if err != nil {
			th.ReturnThrow = true
			return StrCat("EnsureDir: ", err.Error())
		}
		path = p
	}
	err := os.Mkdir(path, 0755)
	if errors.Is(err, os.ErrExist) {
		if info, err2 := os.Stat(path); err2 == nil && info.Mode().IsDir() {
			return True
		}
		err = errors.New(path + ": exists but is not a directory")
	}
	if err != nil {
		th.ReturnThrow = true
		return StrCat("EnsureDir: ", err.Error())
	}
	return True
}

var _ = builtin(DeleteFileApi, "(filename :string) :string|true")

func DeleteFileApi(th *Thread, args []Value) Value {
	path := ToStr(args[0])
	if sandboxed(th) {
		p, err := sandboxPath(th, "DeleteFileApi", path)
		if err != nil {
			th.ReturnThrow = true
			return StrCat("DeleteFileApi: ", err.Error())
		}
		path = p
	}
	err := deleteFile(path) // see sys_unix.go and sys_windows.go
	if errors.Is(err, os.ErrNotExist) {
		// not return-throw
		return StrCat("DeleteFileApi: ", path, " does not exist")
		// WARNING: application code may depend on "does not exist"
	}
	if err != nil {
		th.ReturnThrow = true
		return StrCat("DeleteFileApi ", path, ": ", err.Error())
	}
	return True
}

var _ = builtin(FileExistsQ, "(filename :string) :boolean")

func FileExistsQ(th *Thread, args []Value) Value {
	path := ToStr(args[0])
	if sandboxed(th) {
		p, err := sandboxPath(th, "FileExists?", path)
		if err != nil {
			return False
		}
		path = p
	}
	info, err := os.Stat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		panic("FileExists?: " + err.Error())
	}
	return SuBool(err == nil && info.Mode().IsRegular())
}

var _ = builtin(DirExistsQ, "(filename :string) :boolean")

func DirExistsQ(th *Thread, args []Value) Value {
	path := ToStr(args[0])
	if sandboxed(th) {
		p, err := sandboxPath(th, "DirExists?", path)
		if err != nil {
			return False
		}
		path = p
	}
	info, err := os.Stat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		panic("DirExists?: " + err.Error())
	}
	return SuBool(err == nil && info.Mode().IsDir())
}

var _ = builtin(MoveFile, "(from :string, to :string) :string|true")

func MoveFile(th *Thread, args []Value) Value {
	from := ToStr(args[0])
	to := ToStr(args[1])
	if sandboxed(th) {
		fromPath, err := sandboxPath(th, "MoveFile", from)
		if err != nil {
			th.ReturnThrow = true
			return StrCat("MoveFile: ", err.Error())
		}
		toPath, err := sandboxPath(th, "MoveFile", to)
		if err != nil {
			th.ReturnThrow = true
			return StrCat("MoveFile: ", err.Error())
		}
		from = fromPath
		to = toPath
	}
	err := os.Rename(from, to)
	if err != nil {
		th.ReturnThrow = true
		return StrCat("MoveFile: ", err.Error())
	}
	return True
}

var _ = builtin(DeleteDir, "(dir :string) :string|true")

func DeleteDir(th *Thread, args []Value) Value {
	path := ToStr(args[0])
	if sandboxed(th) {
		p, err := sandboxPath(th, "DeleteDir", path)
		if err != nil {
			th.ReturnThrow = true
			return StrCat("DeleteDir: ", err.Error())
		}
		path = p
		if path == th.Sandbox() {
			th.ReturnThrow = true
			return StrVal("DeleteDir: sandbox root not allowed")
		}
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return True
	}
	th.ReturnThrow = true
	if err != nil {
		return StrCat("DeleteDir: ", err.Error())
	}
	if !info.Mode().IsDir() {
		return StrCat("DeleteDir: ", path, " not a directory")
	}
	path = strings.TrimRight(path, `/\`)
	err = os.RemoveAll(path)
	if err != nil {
		return StrCat("DeleteDir: ", err.Error())
	}
	return True
}

var _ = builtin(GetMacAddresses, "() :object")

func GetMacAddresses() Value {
	ob := &SuObject{}
	if intfcs, err := net.Interfaces(); err == nil {
		for _, intfc := range intfcs {
			if s := string(intfc.HardwareAddr); s != "" {
				ob.Add(StrVal(s))
			}
		}
	}
	return ob
}

var _ = builtin(GetTempPath, "() :string")

func GetTempPath() Value {
	s := os.TempDir()
	s = strings.ReplaceAll(s, `\`, `/`)
	if !strings.HasSuffix(s, "/") {
		s += "/"
	}
	return StrVal(s)
}

var _ = builtin(OSName, "() :string")

func OSName() Value {
	os := runtime.GOOS
	os = strings.Replace(os, "darwin", "macos", 1)
	return StrVal(os)
}

var _ = builtin(FileSize, "(file :string) :number")

func FileSize(th *Thread, args []Value) Value {
	path := ToStr(args[0])
	if sandboxed(th) {
		p, err := sandboxPath(th, "FileSize", path)
		if err != nil {
			panic(err.Error())
		}
		path = p
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			panic("FileSize: " + path + " does not exist")
			// WARNING: application code may depend on "does not exist"
		}
		panic("FileSize: " + err.Error())
	}
	return IntVal(info.Size())
}
