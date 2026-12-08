package jsvm

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

var updateTest262 = flag.Bool("test262-update", false, "refresh the test262 subset baseline")

const test262Baseline = "testdata/test262.json"

const (
	test262Pass = "pass"
	test262Skip = "unsupported"
	test262Fail = "fail"
)

type test262Manifest struct {
	Revision string        `json:"revision"`
	Cases    []test262Case `json:"cases"`
}

type test262Case struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

func TestTest262Subset(t *testing.T) {
	t.Parallel()
	root := os.Getenv("TEST262_DIR")
	if root == "" {
		t.Skip("set TEST262_DIR to a local test262 checkout")
	}
	if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
		t.Skipf("no local test262 suite at %s", root)
	} else if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(test262Baseline)
	if err != nil {
		t.Fatal(err)
	}
	var manifest test262Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Revision == "" || len(manifest.Cases) == 0 {
		t.Fatal("test262 baseline needs an upstream revision and at least one case")
	}
	suite := os.DirFS(root)
	counts := map[string]int{}
	previous := ""
	for i, want := range manifest.Cases {
		if !fs.ValidPath(want.Path) || !strings.HasPrefix(want.Path, "test/") || want.Path <= previous {
			t.Fatalf("invalid, duplicate or unsorted test262 path: %q", want.Path)
		}
		previous = want.Path
		got, err := runTest262(suite, want.Path)
		if err != nil {
			t.Fatalf("%s: %v", want.Path, err)
		}
		counts[got.Status]++
		if got != want && !*updateTest262 {
			t.Errorf("%s: got %s (%s), baseline %s (%s)", want.Path, got.Status, got.Reason, want.Status, want.Reason)
		}
		manifest.Cases[i] = got
	}
	t.Logf("test262 strict subset: %d passed, %d unsupported, %d failed (baseline revision %s)",
		counts[test262Pass], counts[test262Skip], counts[test262Fail], manifest.Revision)
	if *updateTest262 {
		data, err := json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(test262Baseline, append(data, '\n'), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

type test262Meta struct {
	flags, features, includes []string
	phase, errorType          string
}

func parseTest262Meta(src string) (test262Meta, error) {
	var m test262Meta
	_, front, ok := strings.Cut(src, "/*---")
	front, _, end := strings.Cut(front, "---*/")
	if !ok || !end {
		return m, errors.New("missing test262 frontmatter")
	}
	var list *[]string
	negative := false
	for line := range strings.SplitSeq(front, "\n") {
		text := strings.TrimSpace(line)
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			list, negative = nil, false
			key, value, _ := strings.Cut(text, ":")
			switch key {
			case "flags":
				list = &m.flags
			case "features":
				list = &m.features
			case "includes":
				list = &m.includes
			case "negative":
				if strings.TrimSpace(value) != "" {
					return m, errors.New("expected a test262 negative block")
				}
				negative = true
				m.phase = "?"
			}
			if list != nil && strings.TrimSpace(value) != "" {
				value = strings.TrimSpace(value)
				if !strings.HasPrefix(value, "[") || !strings.HasSuffix(value, "]") {
					return m, fmt.Errorf("expected a test262 list for %s", key)
				}
				for item := range strings.SplitSeq(value[1:len(value)-1], ",") {
					if item = strings.TrimSpace(item); item != "" {
						*list = append(*list, item)
					}
				}
				list = nil
			}
		} else if list != nil {
			item, ok := strings.CutPrefix(text, "- ")
			if !ok || strings.TrimSpace(item) == "" {
				return m, fmt.Errorf("unsupported test262 list entry %q", text)
			}
			*list = append(*list, strings.TrimSpace(item))
		} else if negative {
			key, value, _ := strings.Cut(text, ":")
			switch key {
			case "phase":
				m.phase = strings.TrimSpace(value)
			case "type":
				m.errorType = strings.TrimSpace(value)
			}
		}
	}
	if m.phase == "?" || (m.phase == "") != (m.errorType == "") {
		return m, errors.New("test262 negative requires both phase and type")
	}
	return m, nil
}

func (m test262Meta) unsupported() (string, error) {
	for _, f := range m.flags {
		switch f {
		case "onlyStrict", "generated":
		case "noStrict", "raw", "module", "async", "CanBlockIsFalse", "CanBlockIsTrue", "non-deterministic":
			return "flag: " + f, nil
		default:
			return "", fmt.Errorf("unrecognized test262 flag %q", f)
		}
	}
	for _, f := range m.includes {
		if f == "propertyHelper.js" {
			return "harness: propertyHelper.js (arguments)", nil
		}
	}
	for _, f := range m.features {
		switch f {
		case "class", "generators", "async-iteration", "async-generators", "BigInt", "Symbol.iterator", "Proxy", "Reflect", "TypedArray", "WeakMap", "dynamic-import":
			return "feature: " + f, nil
		}
	}
	switch m.phase {
	case "", "parse", "runtime":
		return "", nil
	case "resolution":
		return "negative phase: " + m.phase, nil
	default:
		return "", fmt.Errorf("unrecognized test262 negative phase %q", m.phase)
	}
}

func runTest262(suite fs.FS, name string) (test262Case, error) {
	result := test262Case{Path: name, Status: test262Pass}
	src, err := fs.ReadFile(suite, name)
	if err != nil {
		return result, err
	}
	meta, err := parseTest262Meta(string(src))
	if err != nil {
		return result, err
	}
	if reason, err := meta.unsupported(); err != nil {
		return result, err
	} else if reason != "" {
		result.Status, result.Reason = test262Skip, reason
		return result, nil
	}

	vm := New(Options{MemoryLimit: 256 << 20})
	defer vm.Close()
	stop := vm.InterruptAfter(2 * time.Second)
	defer stop()
	script := "\"use strict\";\n" + string(src)
	if meta.phase == "parse" {
		_, err = vm.compile(name, script)
		var ex *Exception
		if errors.As(err, &ex) && ex.Name == meta.errorType && !strings.HasPrefix(ex.Message, "unsupported:") {
			return result, nil
		}
		result.Status, result.Reason = test262Fail, fmt.Sprintf("parse: want %s, got %s", meta.errorType, test262Error(err))
		return result, nil
	}

	for _, file := range slices.Concat([]string{"sta.js", "assert.js"}, meta.includes) {
		if path.Base(file) != file || !strings.HasSuffix(file, ".js") {
			return result, fmt.Errorf("invalid test262 include %q", file)
		}
		file = "harness/" + file
		body, err := fs.ReadFile(suite, file)
		if err != nil {
			return result, err
		}
		_, cellErr := vm.RunCell(file, string(body))
		if err := errors.Join(cellErr, vm.RunJobs()); err != nil {
			return result, fmt.Errorf("harness %s: %w", file, err)
		}
	}

	wantError, _ := vm.safeGet(vm.global, meta.errorType).r.(*object)
	_, cellErr := vm.RunCell(name, script)
	jobsErr := vm.RunJobs()
	if meta.phase == "runtime" && jobsErr == nil {
		var ex *Exception
		if errors.As(cellErr, &ex) {
			if obj := ex.Value.obj(); obj != nil && wantError != nil && vm.safeGet(obj, "constructor").obj() == wantError {
				return result, nil
			}
		}
		result.Status, result.Reason = test262Fail, fmt.Sprintf("runtime: want %s, got %s", meta.errorType, test262Error(cellErr))
	} else if err := errors.Join(cellErr, jobsErr); err != nil {
		result.Status, result.Reason = test262Fail, test262Error(err)
	}
	return result, nil
}

func test262Error(err error) string {
	if err == nil {
		return "no error"
	}
	summary, _, _ := strings.Cut(err.Error(), "\n")
	return summary
}

func TestTest262Harness(t *testing.T) {
	t.Parallel()
	const filename = "test/example.js"
	cases := []struct {
		name, metadata, source, status, reason string
	}{
		{"harness order", "flags: [onlyStrict]\nincludes:\n  - extra.js", "check(sta + extra);", test262Pass, ""},
		{"strict subset", "flags: [noStrict]", "with({}){}", test262Skip, "flag: noStrict"},
		{"partial Symbol support", "features: [Symbol.iterator]", "", test262Skip, "feature: Symbol.iterator"},
		{"unsupported negative", "features: [class]\nnegative:\n  phase: parse\n  type: SyntaxError", "class X {", test262Skip, "feature: class"},
		{"negative parse", "negative:\n  phase: parse\n  type: SyntaxError", "let = ;", test262Pass, ""},
		{"runtime cannot satisfy parse", "negative:\n  phase: parse\n  type: SyntaxError", "throw new SyntaxError();", test262Fail, "parse: want SyntaxError, got no error"},
		{"unsupported syntax cannot satisfy parse", "negative:\n  phase: parse\n  type: SyntaxError", "class X {}", test262Fail, "parse: want SyntaxError, got SyntaxError: unsupported:"},
		{"negative runtime", "negative:\n  phase: runtime\n  type: TypeError", "throw new TypeError();", test262Pass, ""},
		{"parse cannot satisfy runtime", "negative:\n  phase: runtime\n  type: SyntaxError", "let = ;", test262Fail, "runtime: want SyntaxError, got SyntaxError:"},
		{"runtime checks constructor", "negative:\n  phase: runtime\n  type: TypeError", "throw {name: 'TypeError', message: 'fake'};", test262Fail, "runtime: want TypeError, got TypeError: fake"},
		{"missing include", "includes: [missing.js]", "", "", "harness/missing.js"},
		{"unknown flag", "flags: [unknown]", "", "", "unrecognized test262 flag"},
		{"bad negative", "negative:\n  type: TypeError", "", "", "negative requires both phase and type"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			suite := fstest.MapFS{
				filename:            {Data: []byte("/*---\n" + tc.metadata + "\n---*/\n" + tc.source)},
				"harness/sta.js":    {Data: []byte("var sta = 1;")},
				"harness/assert.js": {Data: []byte("function check(n) { if (n !== 2) throw new Error('wrong'); }")},
				"harness/extra.js":  {Data: []byte("check(sta + 1); var extra = 1;")},
			}
			got, err := runTest262(suite, filename)
			if tc.status == "" {
				if err == nil || !strings.Contains(err.Error(), tc.reason) {
					t.Fatalf("want harness error containing %q, got %v", tc.reason, err)
				}
				return
			}
			if err != nil || got.Status != tc.status || !strings.HasPrefix(got.Reason, tc.reason) {
				t.Fatalf("want %s (%s), got %+v, err %v", tc.status, tc.reason, got, err)
			}
		})
	}
}
