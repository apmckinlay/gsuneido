// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package llm

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/apmckinlay/gsuneido/compile"
	"github.com/apmckinlay/gsuneido/core"
)

var _ = addTool(toolSpec{
	name: "suneido_create_code",
	description: "Create a new library definition. " +
		"The definition must be valid Suneido code. " +
		"Returns an error if the definition already exists.",
	params: []stringParam{
		{name: "library", description: "Name of the library (e.g. 'stdlib')", required: true, kind: paramString},
		{name: "path", description: "Folder path within the library (e.g. 'Debugging/Tests', empty string for root)", required: true, kind: paramString},
		{name: "name", description: "Name of the definition (e.g. 'Alert')", required: true, kind: paramString},
		{name: "code", description: "The source code for the definition", required: true, kind: paramString},
	},
	summarize: func(args map[string]any) string {
		code := argString(args, "code")
		return mdSummary("Create Code",
			argReqStr(args, "library"),
			argReqStr(args, "path"),
			argReqStr(args, "name")) + "\n" +
			summarizeCodeBlock(code)
	},
	handler: func(ctx context.Context, args map[string]any) (any, error) {
		library, err := requireString(args, "library")
		if err != nil {
			return nil, err
		}
		path, err := requireString(args, "path")
		if err != nil {
			return nil, err
		}
		name, err := requireString(args, "name")
		if err != nil {
			return nil, err
		}
		code, err := requireString(args, "code")
		if err != nil {
			return nil, err
		}
		code = normalizeCRLF(code)
		return createCodeTool(ctx, library, path, name, code)
	},
})

type createCodeOutput struct {
	Library  string   `json:"library" jsonschema:"Library name"`
	Name     string   `json:"name" jsonschema:"Definition name"`
	Warnings []string `json:"warnings" jsonschema:"Compiler warnings"`
}

func createCodeTool(ctx context.Context, library, path, name, code string) (result createCodeOutput, err error) {
	if !isValidName(name) {
		return createCodeOutput{}, fmt.Errorf("invalid name: %s", name)
	}
	path = normalizeFolderPath(path)

	th := toolThread(ctx)
	defer th.Close()

	if err := validateLibrary(th, library); err != nil {
		return createCodeOutput{}, err
	}

	warnings, err := validateLibCode(th, code)
	if err != nil {
		return createCodeOutput{}, err
	}
	if warnings == nil {
		warnings = []string{}
	}

	// Check if definition already exists (active or soft-deleted)
	query := fmt.Sprintf("%s where (group = -1 or group = -2) and name = %q", library, name)
	rtran := th.Dbms().Transaction(false, th.Perms())
	rq := rtran.Query(th, query, nil)
	hdr := rq.Header()
	row, _, _ := rq.Get(th, core.Next)
	if !row.Eof() {
		st := core.NewSuTran(rtran, false)
		groupVal := row.GetVal(hdr, "group", th, st)
		group, _ := groupVal.IfInt()
		if group == -1 {
			rtran.Complete()
			return createCodeOutput{}, fmt.Errorf("definition already exists: %s", name)
		}
		vals := make(map[string]string, len(hdr.Fields[0]))
		for _, f := range hdr.Fields[0] {
			vals[f] = row.GetRawVal(hdr, f, th, st)
		}
		rtran.Complete()
		if err := restoreCode(ctx, th, query, library, name, code, hdr, vals); err != nil {
			return createCodeOutput{}, err
		}
		return createCodeOutput{
			Library:  library,
			Name:     name,
			Warnings: warnings,
		}, nil
	}
	rtran.Complete()

	if err := requireApproval(ctx, "createCodeTool", "", code); err != nil {
		return createCodeOutput{}, err
	}

	parent, err := ensurePathParent(th, library, path)
	if err != nil {
		return createCodeOutput{}, err
	}

	now := core.Now()

	// Get max num to assign a unique num to the new record
	utran := th.Dbms().Transaction(true, th.Perms())
	defer utran.Abort() // does nothing if completed
	maxNum := maxLibNum(th, utran, library)
	iq := utran.Query(th, library, nil)
	ihdr := iq.Header()
	rec := buildRecord(ihdr, map[string]string{
		"name":         core.PackValue(core.StrVal(name)),
		"text":         core.PackValue(core.StrVal(code)),
		"lib_modified": core.PackValue(now),
		"group":        core.PackValue(core.SuInt16(-1)),
		"num":          core.PackValue(core.IntVal(maxNum + 1)),
		"parent":       core.PackValue(core.IntVal(parent)),
	})
	iq.Output(th, rec)
	if conflict := utran.Complete(); conflict != "" {
		return createCodeOutput{}, fmt.Errorf("transaction conflict: %s", conflict)
	}

	result = createCodeOutput{
		Library:  library,
		Name:     name,
		Warnings: warnings,
	}
	return result, nil
}

// restoreCode replaces a soft-deleted definition by updating its record in place
// (like edit), which keeps its num, lib_committed, etc.
// vals holds the raw values of the existing record, by field name. It is modified.
func restoreCode(ctx context.Context, th *core.Thread, query, library, name, code string,
	hdr *core.Header, vals map[string]string) error {
	oldText := core.ToStr(core.Unpack(vals["text"]))
	if err := requireApproval(ctx, "createCodeTool", oldText, code); err != nil {
		return err
	}

	utran := th.Dbms().Transaction(true, th.Perms())
	defer utran.Abort() // does nothing if completed
	off, err := rereadForUpdate(th, utran, query, library, name, hdr, vals)
	if err != nil {
		return err
	}

	vals["group"] = core.PackValue(core.SuInt16(-1))
	vals["text"] = core.PackValue(core.StrVal(code))
	vals["lib_modified"] = core.PackValue(core.Now())
	if slices.Contains(hdr.Fields[0], "lib_before_text") {
		if v := vals["lib_before_text"]; v == "" {
			vals["lib_before_text"] = core.PackValue(core.StrVal(oldText))
		}
	}

	newRec := buildRecord(hdr, vals)
	utran.Update(th, library, off, newRec)
	if conflict := utran.Complete(); conflict != "" {
		return fmt.Errorf("transaction conflict: %s", conflict)
	}

	core.Global.Unload(name)
	return nil
}

func ensurePathParent(th *core.Thread, library, path string) (int, error) {
	if path == "" {
		return 0, nil
	}

	utran := th.Dbms().Transaction(true, th.Perms())
	defer utran.Abort() // does nothing if completed
	parent := 0
	nextNum := maxLibNum(th, utran, library) + 1

	for segment := range strings.SplitSeq(path, "/") {
		if segment == "" {
			continue
		}
		num, exists, leaf, err := lookupFolder(th, utran, library, parent, segment)
		if err != nil {
			return 0, err
		}
		if leaf {
			return 0, fmt.Errorf("path segment is not a folder: %s", segment)
		}
		if exists {
			parent = num
			continue
		}

		iq := utran.Query(th, library, nil)
		ihdr := iq.Header()
		rec := buildRecord(ihdr, map[string]string{
			"name":         core.PackValue(core.StrVal(segment)),
			"lib_modified": core.PackValue(core.Now()),
			"group":        core.PackValue(core.IntVal(parent)),
			"num":          core.PackValue(core.IntVal(nextNum)),
			"parent":       core.PackValue(core.IntVal(parent)),
		})
		iq.Output(th, rec)
		parent = nextNum
		nextNum++
	}

	if conflict := utran.Complete(); conflict != "" {
		return 0, fmt.Errorf("transaction conflict: %s", conflict)
	}
	return parent, nil
}

func lookupFolder(th *core.Thread, tran core.ITran, library string, parent int, name string) (int, bool, bool, error) {
	folderArgs := core.SuObjectOf(core.StrVal(library))
	folderArgs.Set(core.StrVal("group"), core.IntVal(parent))
	folderArgs.Set(core.StrVal("name"), core.StrVal(name))
	row, hdr, _, _ := tran.Get(th, folderArgs, core.Only)
	if !row.Eof() {
		num, err := intValue(row.GetVal(hdr, "num", th, nil), "num")
		if err != nil {
			return 0, false, false, err
		}
		return num, true, false, nil
	}

	leafArgs := core.SuObjectOf(core.StrVal(library))
	leafArgs.Set(core.StrVal("group"), core.IntVal(-1))
	leafArgs.Set(core.StrVal("parent"), core.IntVal(parent))
	leafArgs.Set(core.StrVal("name"), core.StrVal(name))
	leaf, _, _, _ := tran.Get(th, leafArgs, core.Only)
	return 0, false, !leaf.Eof(), nil
}

// maxLibNum returns the maximum num value in the library, or 0 if none.
func maxLibNum(th *core.Thread, tran core.ITran, library string) int {
	q := tran.Query(th, library+" summarize max num", nil)
	hdr := q.Header()
	st := core.NewSuTran(tran, false)
	row, _, _ := q.Get(th, core.Next)
	if row.Eof() {
		return 0
	}
	v := row.GetVal(hdr, "max_num", th, st)
	if n, ok := v.IfInt(); ok {
		return n
	}
	return 0
}

// rereadForUpdate re-reads the record in the update transaction, after
// approval, and checks that it has not changed since it was first read
// (orig holds the raw values read then, by field name).
// The stored field layout must also be the same as hdr
// because callers use hdr to build the new record, and fields are positional.
// It returns the record's current offset.
// Updating by the offset from the earlier read transaction, without this,
// could silently overwrite a concurrent change or corrupt an index.
// Reading it in the update transaction also means a change made before
// this transaction commits will be a conflict.
// The caller must abort utran if this returns an error or panics
// e.g. because the library no longer exists.
func rereadForUpdate(th *core.Thread, utran core.ITran, query, library, name string,
	hdr *core.Header, orig map[string]string) (uint64, error) {
	q := utran.Query(th, query, nil)
	defer q.Close()
	// check the layout first because reading a field that no longer exists
	// could run a rule
	qhdr := q.Header()
	if !slices.Equal(qhdr.Fields[0], hdr.Fields[0]) {
		return 0, fmt.Errorf("the fields of %s were changed since %s was read, nothing was saved, retry the same call",
			library, name)
	}
	row, _, off := q.Get(th, core.Next)
	same := !row.Eof()
	if same {
		st := core.NewSuTran(utran, true)
		for _, f := range hdr.Fields[0] {
			if f != "-" && row.GetRawVal(qhdr, f, th, st) != orig[f] {
				same = false
				break
			}
		}
	}
	if !same {
		return 0, fmt.Errorf("%s in %s was changed since it was read, nothing was saved, "+
			"use suneido_read_code to get the current version before retrying",
			name, library)
	}
	return off, nil
}

// buildRecord builds a Record from a map of packed field values, using the
// header's field order.
func buildRecord(hdr *core.Header, vals map[string]string) core.Record {
	fields := hdr.Fields[0]
	rb := core.RecordBuilder{}
	for _, f := range fields {
		if f == "-" {
			rb.AddRaw("") // deleted/dropped column placeholder
			continue
		}
		v, ok := vals[f]
		if !ok {
			rb.AddRaw("")
		} else {
			rb.AddRaw(v)
		}
	}
	return rb.Trim().Build()
}

// validateLibCode compiles the code as a library definition to check for errors.
func validateLibCode(th *core.Thread, text string) (warnings []string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("invalid code: %v", r)
		}
	}()
	_, warnings = compile.Checked(th, text)
	return warnings, nil
}
