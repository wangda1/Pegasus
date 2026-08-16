package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// skipDirs are never descended into during search.
var skipDirs = map[string]bool{".git": true, "node_modules": true, ".pegasus": true, "vendor": true}

// Grep searches file contents for a regular expression within the workspace.
type Grep struct{ fs workspaceFS }

func NewGrep(root string) *Grep { return &Grep{fs: workspaceFS{root}} }

func (t *Grep) Name() string     { return "grep" }
func (t *Grep) Mutating() bool   { return false }
func (t *Grep) Description() string {
	return "Search file contents for a regular expression across the workspace " +
		"and return matching file:line: text entries."
}
func (t *Grep) Schema() map[string]any {
	return objSchema(map[string]any{
		"pattern": strProp("Regular expression to search for (RE2 syntax)."),
		"path":    strProp("Optional subdirectory to limit the search to."),
	}, "pattern")
}

func (t *Grep) Execute(_ context.Context, raw json.RawMessage) (Result, error) {
	var a struct {
		Pattern string `json:"pattern"`
		Path    string `json:"path"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return errResult(err), nil
	}
	re, err := regexp.Compile(a.Pattern)
	if err != nil {
		return errResult(fmt.Errorf("bad pattern: %w", err)), nil
	}
	base := t.fs.root
	if a.Path != "" {
		if base, err = t.fs.resolve(a.Path); err != nil {
			return errResult(err), nil
		}
	}

	var matches []string
	const maxMatches = 200
	walkErr := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if len(matches) >= maxMatches {
			return filepath.SkipAll
		}
		content, err := os.ReadFile(path)
		if err != nil || isBinary(content) {
			return nil
		}
		rel, _ := filepath.Rel(t.fs.root, path)
		for i, line := range strings.Split(string(content), "\n") {
			if re.MatchString(line) {
				matches = append(matches, fmt.Sprintf("%s:%d: %s", rel, i+1, strings.TrimSpace(line)))
				if len(matches) >= maxMatches {
					break
				}
			}
		}
		return nil
	})
	if walkErr != nil {
		return errResult(walkErr), nil
	}
	if len(matches) == 0 {
		return Result{Output: "no matches"}, nil
	}
	return Result{Output: strings.Join(matches, "\n"), Meta: map[string]any{"count": len(matches)}}, nil
}

// Glob finds files by name pattern within the workspace.
type Glob struct{ fs workspaceFS }

func NewGlob(root string) *Glob { return &Glob{fs: workspaceFS{root}} }

func (t *Glob) Name() string     { return "glob" }
func (t *Glob) Mutating() bool   { return false }
func (t *Glob) Description() string {
	return "Find files whose base name matches a glob pattern (e.g. *.go) " +
		"across the workspace."
}
func (t *Glob) Schema() map[string]any {
	return objSchema(map[string]any{
		"pattern": strProp("Glob pattern applied to file base names, e.g. *.go."),
	}, "pattern")
}

func (t *Glob) Execute(_ context.Context, raw json.RawMessage) (Result, error) {
	var a struct {
		Pattern string `json:"pattern"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return errResult(err), nil
	}
	var found []string
	const maxFound = 500
	_ = filepath.WalkDir(t.fs.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if ok, _ := filepath.Match(a.Pattern, d.Name()); ok {
			rel, _ := filepath.Rel(t.fs.root, path)
			found = append(found, rel)
			if len(found) >= maxFound {
				return filepath.SkipAll
			}
		}
		return nil
	})
	sort.Strings(found)
	if len(found) == 0 {
		return Result{Output: "no files matched"}, nil
	}
	return Result{Output: strings.Join(found, "\n"), Meta: map[string]any{"count": len(found)}}, nil
}

func isBinary(b []byte) bool {
	n := len(b)
	if n > 8000 {
		n = 8000
	}
	for i := 0; i < n; i++ {
		if b[i] == 0 {
			return true
		}
	}
	return false
}
