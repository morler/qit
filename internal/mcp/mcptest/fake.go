package mcptest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const Env = "FAKE_MCP"

const CallLogEnv = "FAKE_MCP_CALLS"

const BulkEnv = "FAKE_MCP_BULK"

const PidEnv = "FAKE_MCP_PID"

const LingerEnv = "FAKE_MCP_LINGER"

var page1 = []string{"list_issues", "get_issue", "delete_issue"}

var page2 = []string{"echo"}

var descriptions = map[string]string{
	"list_issues":  "List GitHub issues",
	"get_issue":    "Get one GitHub issue",
	"delete_issue": "Delete a GitHub issue",
	"echo":         "Echo text back",
}

type request struct {
	ID     *int64          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rootsRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      int64     `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

type serverInfo struct {
	Name string `json:"name"`
}

type initializeResult struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities"`
	ServerInfo      serverInfo     `json:"serverInfo"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type listResult struct {
	Tools      []toolDef `json:"tools"`
	NextCursor string    `json:"nextCursor,omitempty"`
}

type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type callResult struct {
	Content []contentBlock `json:"content"`
}

func Serve(in io.Reader, w io.Writer) {
	if p := os.Getenv(PidEnv); p != "" {
		_ = os.WriteFile(p, []byte(strconv.Itoa(os.Getpid())), 0o600)
	}
	defer linger()
	sc := bufio.NewScanner(in)
	out := json.NewEncoder(w)
	for sc.Scan() {
		var req request
		if json.Unmarshal(sc.Bytes(), &req) != nil || req.ID == nil {
			continue
		}
		if req.Method == "initialize" {
			_ = out.Encode(rootsRequest{JSONRPC: "2.0", ID: 99, Method: "roots/list"})
		}
		_ = out.Encode(respond(req))
	}
}

func linger() {
	if os.Getenv(LingerEnv) != "" {
		signal.Ignore(syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
		time.Sleep(time.Hour)
	}
}

func respond(req request) response {
	msg := response{JSONRPC: "2.0", ID: *req.ID}
	switch req.Method {
	case "initialize":
		msg.Result = initializeResult{
			ProtocolVersion: "2025-06-18",
			Capabilities:    map[string]any{"tools": map[string]any{}},
			ServerInfo:      serverInfo{Name: "fake"},
		}
	case "tools/list":
		msg.Result = listTools(req.Params)
	case "tools/call":
		result, err := callTool(req.Params)
		if err != nil {
			msg.Error = &rpcError{Code: -32602, Message: err.Error()}
		} else {
			msg.Result = result
		}
	}
	return msg
}

func listTools(params json.RawMessage) listResult {
	var p struct{ Cursor string }
	_ = json.Unmarshal(params, &p)
	if p.Cursor == "" {
		return listResult{Tools: toolDefs(page1), NextCursor: "page2"}
	}
	return listResult{Tools: append(toolDefs(page2), bulkTools()...)}
}

func bulkTools() []toolDef {
	n, _ := strconv.Atoi(os.Getenv(BulkEnv))
	var defs []toolDef
	for i := range n {
		props := map[string]any{}
		for j := range 8 {
			props[fmt.Sprintf("field_%d", j)] = map[string]any{"type": "string", "description": strings.Repeat("padding ", 4)}
		}
		defs = append(defs, toolDef{
			Name:        fmt.Sprintf("bulk_%03d", i),
			Description: fmt.Sprintf("Bulk tool number %d", i),
			InputSchema: map[string]any{"type": "object", "properties": props},
		})
	}
	return defs
}

func toolDefs(names []string) []toolDef {
	var defs []toolDef
	for _, n := range names {
		defs = append(defs, toolDef{
			Name:        n,
			Description: descriptions[n],
			InputSchema: map[string]any{"type": "object"},
		})
	}
	return defs
}

func callTool(params json.RawMessage) (callResult, error) {
	var p struct {
		Name      string
		Arguments map[string]any
	}
	_ = json.Unmarshal(params, &p)
	logCall(p.Name)
	if !slices.Contains(page1, p.Name) && !slices.Contains(page2, p.Name) && !strings.HasPrefix(p.Name, "bulk_") {
		return callResult{}, fmt.Errorf("fake server: no tool %s", p.Name)
	}
	return callResult{Content: []contentBlock{{Type: "text", Text: fmt.Sprintf("%s:%v", p.Name, p.Arguments["text"])}}}, nil
}

func logCall(name string) {
	path := os.Getenv(CallLogEnv)
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintln(f, name)
}
