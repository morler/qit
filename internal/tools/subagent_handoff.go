package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

const (
	maxSubagentRefs    = 12
	maxSubagentRefPath = 512
)

type subagentRef struct {
	Path   string `json:"path"`
	Offset int    `json:"offset,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

func subagentRefsNote(cwd string, refs []subagentRef) (string, error) {
	if len(refs) == 0 {
		return "", nil
	}
	if len(refs) > maxSubagentRefs {
		return "", fmt.Errorf("refs: at most %d references are allowed", maxSubagentRefs)
	}
	root := realPath(cwd)
	for i, ref := range refs {
		path, err := cleanSubagentRefPath(ref.Path)
		if err != nil {
			return "", fmt.Errorf("refs[%d]: %w", i, err)
		}
		if err := checkSubagentRefPath(filepath.Join(root, path), root); err != nil {
			return "", fmt.Errorf("refs[%d]: %w", i, err)
		}
		if ref.Offset < 0 || ref.Limit < 0 {
			return "", fmt.Errorf("refs[%d]: offset and limit must be non-negative integers", i)
		}
		refs[i].Path = path
	}
	data, err := json.Marshal(refs)
	if err != nil {
		return "", err
	}
	return "File references (paths and optional read offsets/limits; no file contents):\n" + string(data), nil
}

func cleanSubagentRefPath(raw string) (string, error) {
	badPath := fmt.Errorf("expected a workdir-relative file path of at most %d bytes without control characters", maxSubagentRefPath)
	if len(raw) > maxSubagentRefPath {
		return "", badPath
	}
	if strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", badPath
	}
	if strings.HasPrefix(raw, EmbeddedPrefix) {
		return "", badPath
	}
	if !filepath.IsLocal(raw) {
		return "", badPath
	}
	path := filepath.Clean(raw)
	if path == "." || path == "~" || strings.HasPrefix(path, "~/") {
		return "", badPath
	}
	return path, nil
}

func checkSubagentRefPath(path, root string) error {
	for {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return errors.New("cannot validate reference path")
			}
			break
		}
		if path == root {
			return errors.New("cannot validate reference path")
		}
		path = filepath.Dir(path)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return errors.New("cannot resolve reference path")
	}
	if !within(real, root) {
		return errors.New("path points outside the working directory")
	}
	return nil
}

type subagentReport struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Report string `json:"report,omitempty"`
	Error  string `json:"error,omitempty"`
}

func structuredResult(r subagentReport, id string) Result {
	r.ID = id
	data, marshalErr := json.Marshal(r)
	if marshalErr != nil {
		return errResult("encode subagent report: %v", marshalErr)
	}
	return Result{Text: string(data), Value: data, IsError: r.Status != "completed", Summary: r.Status}
}
