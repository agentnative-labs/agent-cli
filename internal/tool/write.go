package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

const dirMode = 0o755

type Write struct {
	Cwd string
}

type writeArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func (Write) Name() string { return WriteName }

func (Write) Description() string {
	return "Create or overwrite a file with the given content. Creates parent directories."
}

func (Write) Schema() Schema {
	return Schema{
		Properties: map[string]Property{ArgPath: {Type: TypeString}, ArgContent: {Type: TypeString}},
		Required:   []string{ArgPath, ArgContent},
	}
}

func (t Write) Run(_ context.Context, call Call) Result {
	var a writeArgs
	if err := json.Unmarshal(call.Args, &a); err != nil {
		return errorf("invalid arguments: %v", err)
	}
	path := resolvePath(t.Cwd, a.Path)
	defer lockPath(path)()
	if err := checkRegular(path, a.Path, true); err != nil {
		return errorf("%v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return errorf("%v", err)
	}
	if err := writeAtomic(path, []byte(a.Content)); err != nil {
		return errorf("%v", err)
	}
	return Result{Text: "wrote " + a.Path}
}

type Edit struct {
	Cwd string
}

type editArgs struct {
	Path       string `json:"path"`
	OldString  string `json:"old_string"`
	NewString  string `json:"new_string"`
	ReplaceAll bool   `json:"replace_all"`
}

func (Edit) Name() string { return EditName }

func (Edit) Description() string {
	return "Replace old_string with new_string in a file. old_string must match exactly and be unique unless replace_all is true."
}

func (Edit) Schema() Schema {
	return Schema{
		Properties: map[string]Property{
			ArgPath:       {Type: TypeString},
			ArgOldString:  {Type: TypeString},
			ArgNewString:  {Type: TypeString},
			ArgReplaceAll: {Type: TypeBoolean},
		},
		Required: []string{ArgPath, ArgOldString, ArgNewString},
	}
}

func (t Edit) Run(_ context.Context, call Call) Result {
	var a editArgs
	if err := json.Unmarshal(call.Args, &a); err != nil {
		return errorf("invalid arguments: %v", err)
	}
	if a.OldString == "" {
		return errorf("old_string must not be empty")
	}
	if a.OldString == a.NewString {
		return errorf("old_string and new_string are identical")
	}
	path := resolvePath(t.Cwd, a.Path)
	defer lockPath(path)()
	if err := checkRegular(path, a.Path, false); err != nil {
		return errorf("%v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return errorf("%v", err)
	}
	content := string(data)
	n := strings.Count(content, a.OldString)
	switch {
	case n == 0:
		return errorf("old_string not found in %s", a.Path)
	case n > 1 && !a.ReplaceAll:
		return errorf("old_string matches %d times in %s; add surrounding context to make it unique or set replace_all", n, a.Path)
	case !a.ReplaceAll:
		content = strings.Replace(content, a.OldString, a.NewString, 1)
	default:
		content = strings.ReplaceAll(content, a.OldString, a.NewString)
	}
	if err := writeAtomic(path, []byte(content)); err != nil {
		return errorf("%v", err)
	}
	return Result{Text: "edited " + a.Path}
}
