package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// workspaceFS resolves and confines file paths to a workspace root. All fs
// tools share it so path-escape checks live in one place.
type workspaceFS struct {
	root string
}

// resolve maps a caller path into the workspace, rejecting escapes.
func (w workspaceFS) resolve(p string) (string, error) {
	if p == "" {
		return "", fmt.Errorf("path must not be empty")
	}
	target := p
	if !filepath.IsAbs(target) {
		target = filepath.Join(w.root, p)
	}
	target = filepath.Clean(target)
	rel, err := filepath.Rel(w.root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes workspace", p)
	}
	return target, nil
}

// ---- read_file ----

// ReadFile reads a UTF-8 text file within the workspace.
type ReadFile struct{ fs workspaceFS }

func NewReadFile(root string) *ReadFile { return &ReadFile{fs: workspaceFS{root}} }

func (t *ReadFile) Name() string     { return "read_file" }
func (t *ReadFile) Mutating() bool   { return false }
func (t *ReadFile) Description() string {
	return "Read a text file within the workspace and return its contents."
}
func (t *ReadFile) Schema() map[string]any {
	return objSchema(map[string]any{
		"path": strProp("Path to the file, relative to the workspace."),
	}, "path")
}

func (t *ReadFile) Execute(_ context.Context, raw json.RawMessage) (Result, error) {
	var a struct {
		Path string `json:"path"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return errResult(err), nil
	}
	abs, err := t.fs.resolve(a.Path)
	if err != nil {
		return errResult(err), nil
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return errResult(err), nil
	}
	return Result{Output: string(b), Meta: map[string]any{"bytes": len(b)}}, nil
}

// ---- write_file ----

// WriteFile creates or overwrites a file within the workspace.
type WriteFile struct{ fs workspaceFS }

func NewWriteFile(root string) *WriteFile { return &WriteFile{fs: workspaceFS{root}} }

func (t *WriteFile) Name() string   { return "write_file" }
func (t *WriteFile) Mutating() bool { return true }
func (t *WriteFile) Description() string {
	return "Create or overwrite a file within the workspace with the given content."
}
func (t *WriteFile) Schema() map[string]any {
	return objSchema(map[string]any{
		"path":    strProp("Path to the file, relative to the workspace."),
		"content": strProp("Full file content to write."),
	}, "path", "content")
}

func (t *WriteFile) Execute(_ context.Context, raw json.RawMessage) (Result, error) {
	var a struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return errResult(err), nil
	}
	abs, err := t.fs.resolve(a.Path)
	if err != nil {
		return errResult(err), nil
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return errResult(err), nil
	}
	if err := os.WriteFile(abs, []byte(a.Content), 0o644); err != nil {
		return errResult(err), nil
	}
	return Result{
		Output: fmt.Sprintf("wrote %d bytes to %s", len(a.Content), a.Path),
		Meta:   map[string]any{"bytes": len(a.Content), "path": a.Path},
	}, nil
}

// ---- edit_file ----

// EditFile replaces an exact substring occurrence within a file.
type EditFile struct{ fs workspaceFS }

func NewEditFile(root string) *EditFile { return &EditFile{fs: workspaceFS{root}} }

func (t *EditFile) Name() string   { return "edit_file" }
func (t *EditFile) Mutating() bool { return true }
func (t *EditFile) Description() string {
	return "Replace an exact unique substring in a workspace file. old_string " +
		"must match exactly once. Use for surgical edits."
}
func (t *EditFile) Schema() map[string]any {
	return objSchema(map[string]any{
		"path":       strProp("Path to the file, relative to the workspace."),
		"old_string": strProp("Exact text to replace (must appear exactly once)."),
		"new_string": strProp("Replacement text."),
	}, "path", "old_string", "new_string")
}

func (t *EditFile) Execute(_ context.Context, raw json.RawMessage) (Result, error) {
	var a struct {
		Path      string `json:"path"`
		OldString string `json:"old_string"`
		NewString string `json:"new_string"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return errResult(err), nil
	}
	abs, err := t.fs.resolve(a.Path)
	if err != nil {
		return errResult(err), nil
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return errResult(err), nil
	}
	content := string(b)
	n := strings.Count(content, a.OldString)
	if n == 0 {
		return errResult(fmt.Errorf("old_string not found in %s", a.Path)), nil
	}
	if n > 1 {
		return errResult(fmt.Errorf("old_string appears %d times in %s; make it unique", n, a.Path)), nil
	}
	updated := strings.Replace(content, a.OldString, a.NewString, 1)
	if err := os.WriteFile(abs, []byte(updated), 0o644); err != nil {
		return errResult(err), nil
	}
	return Result{Output: fmt.Sprintf("edited %s", a.Path), Meta: map[string]any{"path": a.Path}}, nil
}

// ---- list_dir ----

// ListDir lists directory entries within the workspace.
type ListDir struct{ fs workspaceFS }

func NewListDir(root string) *ListDir { return &ListDir{fs: workspaceFS{root}} }

func (t *ListDir) Name() string     { return "list_dir" }
func (t *ListDir) Mutating() bool   { return false }
func (t *ListDir) Description() string {
	return "List files and subdirectories of a directory within the workspace."
}
func (t *ListDir) Schema() map[string]any {
	return objSchema(map[string]any{
		"path": strProp("Directory path relative to the workspace (default '.')."),
	})
}

func (t *ListDir) Execute(_ context.Context, raw json.RawMessage) (Result, error) {
	var a struct {
		Path string `json:"path"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return errResult(err), nil
	}
	if a.Path == "" {
		a.Path = "."
	}
	abs, err := t.fs.resolve(a.Path)
	if err != nil {
		return errResult(err), nil
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return errResult(err), nil
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name()+"/")
		} else {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return Result{Output: strings.Join(names, "\n"), Meta: map[string]any{"count": len(names)}}, nil
}

// ---- shared schema helpers ----

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func objSchema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func errResult(err error) Result {
	return Result{IsError: true, Output: "error: " + err.Error()}
}
