// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package llm

import (
	"context"
	"fmt"
	"strings"

	"github.com/apmckinlay/gsuneido/core"
)

// code_folders
var _ = addTool(toolSpec{
	name:        "suneido_code_folders",
	description: "List folders and code items under a library path",
	params: []stringParam{
		{name: "library", description: "Name of the library (e.g. 'stdlib')", required: true, kind: paramString},
		{name: "path", description: "Folder path within the library (e.g. 'Debugging/Tests', empty string for root)", required: true, kind: paramString},
	},
	summarize: func(args map[string]any) string {
		return mdSummary("Code Folders",
			argReqStr(args, "library"),
			argReqStr(args, "path"))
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
		return codeFoldersTool(ctx, library, path)
	},
})

type codeFoldersOutput struct {
	Library  string   `json:"library" jsonschema:"Library name the folders were loaded from"`
	Path     string   `json:"path" jsonschema:"Normalized folder path"`
	Children []string `json:"children" jsonschema:"Child items at this path (folders end with '/')"`
}

const codeFolderLimit = 400

func codeFoldersTool(ctx context.Context, library, path string) (codeFoldersOutput, error) {
	th := toolThread(ctx)
	defer th.Close()
	if err := validateLibrary(th, library); err != nil {
		return codeFoldersOutput{}, err
	}
	tran := th.Dbms().Transaction(false, th.Perms())
	defer tran.Complete()
	st := core.NewSuTran(tran, false)

	normalized := normalizeFolderPath(path)
	parent, err := resolveFolderParent(th, tran, library, normalized)
	if err != nil {
		return codeFoldersOutput{}, err
	}

	children, err := codeFolderChildren(th, tran, st, library, parent)
	if err != nil {
		return codeFoldersOutput{}, err
	}
	return codeFoldersOutput{
		Library:  library,
		Path:     normalized,
		Children: children,
	}, nil
}

func normalizeFolderPath(path string) string {
	path = strings.TrimSpace(path)
	path = strings.Trim(path, "/")
	return path
}

func resolveFolderParent(th *core.Thread, tran core.ITran, library, path string) (int, error) {
	if path == "" {
		return 0, nil
	}
	segments := strings.Split(path, "/")
	parent := 0
	for _, segment := range segments {
		if segment == "" {
			continue
		}
		num, err := folderNum(th, tran, library, parent, segment)
		if err != nil {
			return 0, err
		}
		parent = num
	}
	return parent, nil
}

func folderNum(th *core.Thread, tran core.ITran, library string, parent int, name string) (int, error) {
	folderArgs := core.SuObjectOf(core.StrVal(library))
	folderArgs.Set(core.StrVal("group"), core.IntVal(parent))
	folderArgs.Set(core.StrVal("name"), core.StrVal(name))
	row, hdr, _, _ := tran.Get(th, folderArgs, core.Only)
	if row.Eof() {
		leafArgs := core.SuObjectOf(core.StrVal(library))
		leafArgs.Set(core.StrVal("group"), core.IntVal(-1))
		leafArgs.Set(core.StrVal("parent"), core.IntVal(parent))
		leafArgs.Set(core.StrVal("name"), core.StrVal(name))
		leaf, _, _, _ := tran.Get(th, leafArgs, core.Only)
		if !leaf.Eof() {
			return 0, fmt.Errorf("path segment is not a folder: %s", name)
		}
		return 0, fmt.Errorf("path not found: %s", name)
	}
	num, err := intValue(row.GetVal(hdr, "num", th, nil), "num")
	if err != nil {
		return 0, err
	}
	return num, nil
}

func codeFolderChildren(th *core.Thread, tran core.ITran, st *core.SuTran, library string, parent int) (children []string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("code folders query failed: %v", r)
		}
	}()
	children = []string{}
	query := fmt.Sprintf("%s where parent = %d and group >= -1 sort name", library, parent)
	q := tran.Query(th, query, nil)
	hdr := q.Header()
	for row, _, _ := q.Get(th, core.Next); !row.Eof(); row, _, _ = q.Get(th, core.Next) {
		if len(children) >= codeFolderLimit {
			children = append(children, "...")
			break
		}
		nameVal := row.GetVal(hdr, "name", th, st)
		name, ok := nameVal.ToStr()
		if !ok {
			continue
		}
		group, err := intValue(row.GetVal(hdr, "group", th, st), "group")
		if err != nil {
			return nil, err
		}
		if group > -1 {
			name += "/"
		}
		children = append(children, name)
	}
	return children, nil
}

func intValue(val core.Value, field string) (int, error) {
	if val == nil {
		return 0, fmt.Errorf("%s column not found or null", field)
	}
	if i, ok := val.ToInt(); ok {
		return i, nil
	}
	return 0, fmt.Errorf("%s column is not an integer", field)
}
