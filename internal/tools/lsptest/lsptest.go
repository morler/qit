package lsptest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/paul-nameless/qit/internal/config"
)

const Env = "QIT_FAKE_LSP"

const ModeEnv = "QIT_FAKE_LSP_MODE"

const RefsEnv = "QIT_FAKE_LSP_REFS"

const MarkEnv = "QIT_FAKE_LSP_MARK"

const CrashEnv = "QIT_FAKE_LSP_CRASHMARK"

const PidLogEnv = "QIT_FAKE_LSP_PIDLOG"

const GateEnv = "QIT_FAKE_LSP_GATE"

type fakeLSP struct {
	mu       sync.Mutex
	docs     map[string]string
	opens    int
	changes  int
	errs     []string
	rejected bool
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type docItem struct {
	URI        string `json:"uri"`
	LanguageID string `json:"languageId"`
	Version    int    `json:"version"`
	Text       string `json:"text"`
}

type didOpen struct {
	TextDocument docItem `json:"textDocument"`
}

type changeVersion struct {
	URI     string `json:"uri"`
	Version int    `json:"version"`
}

type contentChange struct {
	Text string `json:"text"`
}

type didChange struct {
	TextDocument   changeVersion   `json:"textDocument"`
	ContentChanges []contentChange `json:"contentChanges"`
}

type position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type posParams struct {
	TextDocument struct {
		URI string `json:"uri"`
	} `json:"textDocument"`
	Position position `json:"position"`
}

func Serve() {
	mode := os.Getenv(ModeEnv)
	if mode == "init-exit" {
		fmt.Fprintln(os.Stderr, "fake lsp crashed at startup")
		os.Exit(2)
	}
	in := bufio.NewReader(os.Stdin)
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()
	srv := &fakeLSP{docs: map[string]string{}}
	write := func(v any) {
		data, _ := json.Marshal(v)
		fmt.Fprintf(out, "Content-Length: %d\r\n\r\n%s", len(data), data)
		out.Flush()
	}
	mark := func(value string) {
		path := os.Getenv(MarkEnv)
		if path == "" {
			return
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			return
		}
		_, _ = f.WriteString(value)
		_ = f.Close()
	}
	type message struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Error  *rpcError       `json:"error"`
	}
	readMsg := func() (message, bool) {
		var m message
		line, err := in.ReadString('\n')
		if err != nil {
			return m, false
		}
		length := 0
		for strings.HasPrefix(line, "Content-Length:") {
			length, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Content-Length:")))
			line, err = in.ReadString('\n')
			if err != nil {
				return m, false
			}
		}
		if length == 0 {
			if l := strings.TrimSpace(line); l != "" {
				length, _ = strconv.Atoi(l)
			}
		}
		body := make([]byte, length)
		if _, err := io.ReadFull(in, body); err != nil {
			return m, false
		}
		_ = json.Unmarshal(body, &m)
		return m, true
	}
	for {
		m, ok := readMsg()
		if !ok {
			return
		}
		if m.Method == "" && len(m.ID) > 0 {
			srv.mu.Lock()
			if string(m.ID) == "99" && m.Error != nil && m.Error.Code == -32601 {
				srv.rejected = true
			}
			srv.mu.Unlock()
			continue
		}
		switch m.Method {
		case "initialize":
			mark(strconv.Itoa(os.Getpid()) + "\n")
			if path := os.Getenv(PidLogEnv); path != "" {
				if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
					_, _ = f.WriteString(strconv.Itoa(os.Getpid()) + "\n")
					_ = f.Close()
				}
			}
			if mode == "init-hang" {
				continue
			}
			write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"capabilities": map[string]any{"definitionProvider": true, "referencesProvider": true}}})
			if gate := os.Getenv(GateEnv); gate != "" {
				if f, err := os.Open(gate); err == nil {
					buf := make([]byte, 1)
					_, _ = f.Read(buf)
					_ = f.Close()
				}
			}
			if mode == "no-read" {
				for {
					time.Sleep(time.Hour)
				}
			}
		case "initialized":
		case "shutdown":
			mark("shutdown\n")
			write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": nil})
		case "exit":
			mark("exit\n")
			return
		case "textDocument/didOpen":
			var p didOpen
			_ = json.Unmarshal(m.Params, &p)
			if mode == "crash-once" {
				if path := os.Getenv(CrashEnv); path != "" {
					if _, err := os.Stat(path); err != nil {
						if err := os.WriteFile(path, []byte("once"), 0o600); err == nil {
							os.Exit(3)
						}
					}
				}
			}
			srv.mu.Lock()
			if _, dup := srv.docs[p.TextDocument.URI]; dup {
				srv.errs = append(srv.errs, "duplicate didOpen")
			}
			srv.docs[p.TextDocument.URI] = p.TextDocument.Text
			srv.opens++
			srv.mu.Unlock()
		case "textDocument/didChange":
			var p didChange
			_ = json.Unmarshal(m.Params, &p)
			srv.mu.Lock()
			if _, open := srv.docs[p.TextDocument.URI]; !open {
				srv.errs = append(srv.errs, "didChange before didOpen")
			}
			if len(p.ContentChanges) > 0 {
				srv.docs[p.TextDocument.URI] = p.ContentChanges[0].Text
			}
			srv.changes++
			srv.mu.Unlock()
		case "textDocument/definition", "textDocument/references":
			var p posParams
			_ = json.Unmarshal(m.Params, &p)
			uri := p.TextDocument.URI
			srv.mu.Lock()
			text := srv.docs[uri]
			errs := strings.Join(srv.errs, "; ")
			rejected := srv.rejected
			opens, changes := srv.opens, srv.changes
			srv.mu.Unlock()
			if errs != "" {
				write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32602, "message": errs}})
				continue
			}
			if mode == "frame-error-once" {
				path := os.Getenv(CrashEnv)
				if _, err := os.Stat(path); os.IsNotExist(err) {
					if err := os.WriteFile(path, nil, 0o600); err == nil {
						fmt.Fprint(out, "Content-Length: 16777217\r\n\r\n")
						_ = out.Flush()
						continue
					}
				}
			}
			if mode == "query-hang" {
				continue
			}
			if mode == "apply-edit" {
				col := 1
				if rejected {
					col = 50
				} else {
					write(map[string]any{"jsonrpc": "2.0", "id": 99, "method": "workspace/applyEdit", "params": map[string]any{"edit": map[string]any{}}})
					for !rejected {
						next, ok := readMsg()
						if !ok {
							return
						}
						if next.Method == "" && string(next.ID) == "99" {
							rejected = next.Error != nil && next.Error.Code == -32601
							if rejected {
								col = 50
							}
							break
						}
					}
				}
				write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{
					"uri":   uri,
					"range": map[string]any{"start": map[string]any{"line": 0, "character": col}, "end": map[string]any{"line": 0, "character": col}},
				}})
				continue
			}
			if mode == "query-error" {
				write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32603, "message": "boom"}})
				continue
			}
			if strings.Contains(text, "NO_RESULT") {
				write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": nil})
				continue
			}
			if strings.Contains(text, "REPORT") {
				col := opens*100 + changes
				write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{
					"uri":   uri,
					"range": map[string]any{"start": map[string]any{"line": 0, "character": col}, "end": map[string]any{"line": 0, "character": col}},
				}})
				continue
			}
			if m.Method == "textDocument/references" {
				n, _ := strconv.Atoi(os.Getenv(RefsEnv))
				if n == 0 {
					n = 1
				}
				locs := make([]any, 0, n)
				for i := range n {
					locs = append(locs, map[string]any{
						"uri": uri,
						"range": map[string]any{
							"start": map[string]any{"line": i, "character": 0},
							"end":   map[string]any{"line": i, "character": 3},
						},
					})
				}
				write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": locs})
				continue
			}
			col := p.Position.Character
			if strings.Contains(text, "CHANGED") {
				col = 42
			}
			if mode == "project-check" {
				col = 1
				if os.Getenv("XDG_CACHE_HOME") != "" {
					col = 77
				}
			}
			write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{
				"uri": uri,
				"range": map[string]any{
					"start": map[string]any{"line": p.Position.Line, "character": col},
					"end":   map[string]any{"line": p.Position.Line, "character": col + 1},
				},
			}})
		default:
			if len(m.ID) > 0 {
				write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": nil})
			}
		}
	}
}

func Script(dir, mode, extraEnv string) (config.LSPConfig, error) {
	exe, err := os.Executable()
	if err != nil {
		return config.LSPConfig{}, err
	}
	body := fmt.Sprintf("%s %s=1 %s=%s exec %q -test.run='^$'", extraEnv, Env, ModeEnv, mode, exe)
	return config.LSPConfig{Command: "sh", Args: []string{"-c", body}}, nil
}
