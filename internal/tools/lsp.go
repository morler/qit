package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/paul-nameless/qit/internal/config"
	"github.com/paul-nameless/qit/internal/proc"
	"github.com/paul-nameless/qit/internal/strutil"
)

const (
	lspInitTimeout    = 30 * time.Second
	lspQueryTimeout   = 30 * time.Second
	lspCloseGrace     = 500 * time.Millisecond
	lspNotifyWait     = 2 * time.Second
	lspMaxItems       = 100
	lspTailBytes      = 4096
	lspTailLines      = 5
	lspQueue          = 64
	lspMaxHeaderBytes = 8 << 10
	lspMaxBodyBytes   = 16 << 20
)

type lspArgs struct {
	Action   string `json:"action"`
	FilePath string `json:"file_path"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
}

type lspPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type lspRange struct {
	Start lspPosition `json:"start"`
	End   lspPosition `json:"end"`
}

type lspLocation struct {
	URI   string   `json:"uri"`
	Range lspRange `json:"range"`
}

type lspDocID struct {
	URI string `json:"uri"`
}

type lspRefCtx struct {
	IncludeDeclaration bool `json:"includeDeclaration"`
}

type lspPosParams struct {
	TextDocument lspDocID    `json:"textDocument"`
	Position     lspPosition `json:"position"`
	Context      *lspRefCtx  `json:"context,omitempty"`
}

type lspDocItem struct {
	URI        string `json:"uri"`
	LanguageID string `json:"languageId"`
	Version    int    `json:"version"`
	Text       string `json:"text"`
}

type lspDidOpen struct {
	TextDocument lspDocItem `json:"textDocument"`
}

type lspNotify struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type lspChangeVersion struct {
	URI     string `json:"uri"`
	Version int    `json:"version"`
}

type lspContentChange struct {
	Text string `json:"text"`
}

type lspDidChange struct {
	TextDocument   lspChangeVersion   `json:"textDocument"`
	ContentChanges []lspContentChange `json:"contentChanges"`
}

type lspMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *lspRPCError    `json:"error,omitempty"`
}

type lspRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type lspTail struct {
	mu  sync.Mutex
	buf []byte
}

func (w *lspTail) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	if over := len(w.buf) - lspTailBytes; over > 0 {
		w.buf = append(w.buf[:0], w.buf[over:]...)
	}
	return len(p), nil
}

func (w *lspTail) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(strings.ToValidUTF8(string(w.buf), "")), "\n")
	if len(lines) > lspTailLines {
		lines = lines[len(lines)-lspTailLines:]
	}
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	return strings.TrimSpace(strings.Join(lines, " | "))
}

type lspFrame struct {
	data []byte
	err  chan error
}

type lspClient struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	stderr    *lspTail
	out       chan lspFrame
	quit      chan struct{}
	mu        sync.Mutex
	orderMu   sync.Mutex
	nextID    atomic.Int64
	pending   map[int64]chan lspMsg
	done      chan struct{}
	readErr   error
	wait      chan struct{}
	wfail     chan struct{}
	write     sync.Once
	docs      map[string]string
	version   map[string]int
	grace     time.Duration
	closing   sync.Once
	dirty     atomic.Bool
	queryGate func()
	syncHook  func()
}

func (c *lspClient) exited() bool {
	select {
	case <-c.done:
		return true
	case <-c.wait:
		return true
	default:
		return false
	}
}

type lspKey struct {
	mode     config.Mode
	cwd      string
	writable []string
	allow    []string
	scratch  string
}

func (k lspKey) equal(o lspKey) bool {
	return k.mode == o.mode && k.cwd == o.cwd && k.scratch == o.scratch && slices.Equal(k.writable, o.writable) && slices.Equal(k.allow, o.allow)
}

type LSPManager struct {
	mu          sync.Mutex
	startMu     sync.Mutex
	spawnMu     sync.Mutex
	closed      bool
	enabled     bool
	client      *lspClient
	key         lspKey
	cfg         config.LSPConfig
	gen         int
	startCtx    context.Context
	cancelInit  context.CancelFunc
	second      func(time.Duration) time.Duration
	query       time.Duration
	beforeStart func()
	afterCheck  func()
	onStart     func(*exec.Cmd)
}

func NewLSPManager(cfg config.LSPConfig) *LSPManager {
	ctx, cancel := context.WithCancel(context.Background())
	return &LSPManager{
		cfg: cfg, enabled: true, startCtx: ctx, cancelInit: cancel,
		second: func(d time.Duration) time.Duration { return d }, query: lspQueryTimeout,
	}
}

func (m *LSPManager) bumpLocked() {
	m.gen++
	m.cancelInit()
	m.startCtx, m.cancelInit = context.WithCancel(context.Background())
}

func (m *LSPManager) Close() {
	m.stop(true, nil)
}

func (m *LSPManager) Reset() {
	m.stop(false, nil)
}

func (m *LSPManager) SetMode(store func()) {
	m.stop(false, store)
}

func (m *LSPManager) stop(closed bool, store func()) {
	m.mu.Lock()
	if closed {
		m.closed = true
	}
	m.bumpLocked()
	m.mu.Unlock()
	m.spawnMu.Lock()
	if store != nil {
		store()
	}
	m.mu.Lock()
	m.bumpLocked()
	c := m.client
	m.client = nil
	m.mu.Unlock()
	m.spawnMu.Unlock()
	if c != nil {
		c.close()
	}
}

func (m *LSPManager) evict(c *lspClient) {
	m.mu.Lock()
	if m.client == c {
		m.client = nil
	}
	m.mu.Unlock()
	c.close()
}

func (m *LSPManager) Configure(cfg config.LSPConfig, enabled bool, allow, writable []string) func() {
	m.spawnMu.Lock()
	defer m.spawnMu.Unlock()
	m.mu.Lock()
	changed := m.cfg.Command != cfg.Command || !slices.Equal(m.cfg.Args, cfg.Args) || m.enabled != enabled
	permsChanged := m.client != nil && (!slices.Equal(m.key.allow, allow) || !slices.Equal(m.key.writable, writable))
	m.cfg, m.enabled = cfg, enabled
	if !changed && !permsChanged {
		m.mu.Unlock()
		return nil
	}
	m.bumpLocked()
	c := m.client
	m.client = nil
	m.mu.Unlock()
	if c == nil {
		return nil
	}
	return func() {
		c.close()
	}
}

func (m *LSPManager) keyFor(env *Env, mode config.Mode) lspKey {
	return lspKey{
		mode:     mode,
		cwd:      env.Cwd,
		writable: append([]string(nil), env.Writable...),
		allow:    append([]string(nil), env.Allow...),
		scratch:  env.scratch(),
	}
}

type lspFailure struct {
	status string
	err    error
}

func (e lspFailure) Error() string { return e.err.Error() }

func lspAllowedMode(mode config.Mode) error {
	switch mode {
	case config.ModeReadOnly:
		return lspFailure{status: "denied", err: errors.New("read-only mode: lsp starts a language server process")}
	case config.ModeProject:
		if !HasSandbox() {
			return lspFailure{status: "denied", err: errors.New("project mode: lsp needs an OS sandbox and none is usable here (on Linux install bubblewrap)")}
		}
	}
	return nil
}

func lspAllowed(env *Env) error { return lspAllowedMode(env.mode()) }

func (m *LSPManager) get(ctx context.Context, env *Env) (*lspClient, error) {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	mode := env.mode()
	if err := lspAllowedMode(mode); err != nil {
		return nil, err
	}
	key := m.keyFor(env, mode)
	var stale *lspClient
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, lspFailure{status: "unavailable", err: errors.New("lsp manager is closed")}
	}
	if !m.enabled {
		m.mu.Unlock()
		return nil, lspFailure{status: "unavailable", err: errors.New("lsp is disabled by the active config")}
	}
	if m.client != nil {
		if m.key.equal(key) && !m.client.exited() && !m.client.dirty.Load() {
			c := m.client
			m.mu.Unlock()
			return c, nil
		}
		stale = m.client
		m.client = nil
	}
	gen := m.gen
	startCtx := m.startCtx
	cfg := m.cfg
	m.mu.Unlock()
	if stale != nil {
		stale.close()
	}
	if err := lspAllowedMode(mode); err != nil {
		return nil, err
	}
	check := func() error {
		if err := startCtx.Err(); err != nil {
			return lspFailure{status: "unavailable", err: errors.New("language server start was cancelled")}
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.closed || !m.enabled || m.gen != gen || env.mode() != mode || lspAllowedMode(mode) != nil {
			return lspFailure{status: "unavailable", err: errors.New("mode, config or permissions changed while the language server started")}
		}
		return nil
	}
	c, err := startLSP(ctx, startCtx, env, mode, cfg, m.second, &m.spawnMu, m.beforeStart, m.afterCheck, m.onStart, check)
	if err != nil {
		if errors.Is(err, errLSPExited) {
			return nil, lspFailure{status: "unavailable", err: err}
		}
		return nil, err
	}
	m.mu.Lock()
	if m.closed || !m.enabled || m.gen != gen || env.mode() != mode || lspAllowedMode(mode) != nil {
		m.mu.Unlock()
		c.close()
		return nil, lspFailure{status: "unavailable", err: errors.New("mode, config or permissions changed while the language server started")}
	}
	m.client, m.key = c, key
	m.mu.Unlock()
	return c, nil
}

func lspCacheDir(env *Env) (string, error) {
	base := env.scratch()
	if base == "" {
		base = filepath.Join(os.TempDir(), fmt.Sprintf("qit-%d", os.Getuid()))
	}
	d := filepath.Join(base, "gopls-cache")
	if err := os.MkdirAll(d, 0o700); err != nil {
		return "", err
	}
	return d, nil
}

func lspEnvVars(env *Env, mode config.Mode) ([]string, error) {
	if mode != config.ModeProject {
		return nil, nil
	}
	cache, err := lspCacheDir(env)
	if err != nil {
		return nil, err
	}
	vars := []string{"XDG_CACHE_HOME=" + cache}
	if gocache := os.Getenv("GOCACHE"); gocache != "" {
		vars = append(vars, "GOCACHE="+gocache)
	}
	return vars, nil
}

func startLSP(ctx, startCtx context.Context, env *Env, mode config.Mode, cfg config.LSPConfig, second func(time.Duration) time.Duration, spawnMu *sync.Mutex, beforeStart, afterCheck func(), onStart func(*exec.Cmd), check func() error) (*lspClient, error) {
	if err := lspAllowedMode(mode); err != nil {
		return nil, err
	}
	if err := startCtx.Err(); err != nil {
		return nil, lspFailure{status: "unavailable", err: errors.New("language server start was cancelled")}
	}
	bin, err := exec.LookPath(cfg.Command)
	if err != nil {
		return nil, lspFailure{status: "not_installed", err: fmt.Errorf("%s not found in PATH", cfg.Command)}
	}
	extra, err := lspEnvVars(env, mode)
	if err != nil {
		return nil, lspFailure{status: "unavailable", err: err}
	}
	var cmd *exec.Cmd
	if mode == config.ModeProject {
		cmd = projectSandboxProgram(startCtx, bin, cfg.Args, env.projectSpec())
	} else {
		cmd = exec.CommandContext(startCtx, bin, cfg.Args...)
	}
	cmd.Dir = env.Cwd
	cmd.Env = append(os.Environ(), "PAGER=cat", "GIT_PAGER=cat", "GIT_TERMINAL_PROMPT=0", "TERM=dumb", "NO_COLOR=1", "CLICOLOR=0")
	if mode == config.ModeProject {
		cmd.Env = append(cmd.Env, env.projectEnv()...)
	}
	cmd.Env = append(cmd.Env, extra...)
	proc.Setup(cmd, proc.Session, proc.Grace)
	stderr := &lspTail{}
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, lspFailure{status: "unavailable", err: err}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, lspFailure{status: "unavailable", err: err}
	}
	abort := func(err error) (*lspClient, error) {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	spawnMu.Lock()
	released := false
	release := func() {
		if !released {
			released = true
			spawnMu.Unlock()
		}
	}
	defer release()
	if beforeStart != nil {
		beforeStart()
	}
	if check != nil {
		if err := check(); err != nil {
			return abort(err)
		}
	}
	if err := startCtx.Err(); err != nil {
		return abort(lspFailure{status: "unavailable", err: errors.New("language server start was cancelled")})
	}
	if err := cmd.Start(); err != nil {
		return abort(lspFailure{status: "unavailable", err: fmt.Errorf("start %s: %w", cfg.Command, err)})
	}
	if onStart != nil {
		onStart(cmd)
	}
	if afterCheck != nil {
		afterCheck()
	}
	release()
	c := &lspClient{
		cmd: cmd, stdin: stdin, stderr: stderr, out: make(chan lspFrame, lspQueue), quit: make(chan struct{}),
		pending: map[int64]chan lspMsg{}, docs: map[string]string{}, version: map[string]int{},
		done: make(chan struct{}), wait: make(chan struct{}), wfail: make(chan struct{}), grace: second(lspCloseGrace),
	}
	go c.writeLoop()
	go c.readLoop(stdout)
	go func() { _ = cmd.Wait(); close(c.wait) }()
	initCtx, cancel := context.WithTimeout(startCtx, second(lspInitTimeout))
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	root := fileURI(env.Cwd)
	params := map[string]any{
		"processId":        os.Getpid(),
		"rootUri":          root,
		"workspaceFolders": []map[string]string{{"uri": root, "name": filepath.Base(env.Cwd)}},
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"definition": map[string]any{"linkSupport": false},
				"references": map[string]any{},
			},
			"workspace": map[string]any{"applyEdit": false},
		},
		"clientInfo": map[string]string{"name": "qit", "version": "1"},
	}
	if _, err := c.request(initCtx, "initialize", params); err != nil {
		c.close()
		status := "not_ready"
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			status = "timeout"
		case errors.Is(err, errLSPExited) || errors.Is(err, context.Canceled):
			status = "unavailable"
		}
		msg := err.Error()
		if tail := c.stderr.String(); tail != "" {
			msg += "; stderr: " + OneLine(tail, 300)
		}
		return nil, lspFailure{status: status, err: errors.New(msg)}
	}
	if err := c.post("initialized", nil); err != nil {
		c.close()
		return nil, lspFailure{status: "unavailable", err: err}
	}
	return c, nil
}

var errLSPExited = errors.New("language server exited")

func (c *lspClient) writeLoop() {
	for {
		select {
		case f := <-c.out:
			_, err := c.stdin.Write(f.data)
			if err != nil {
				c.write.Do(func() { close(c.wfail) })
			}
			f.err <- err
			if err != nil {
				return
			}
		case <-c.quit:
			return
		}
	}
}

func (c *lspClient) readLoop(r io.Reader) {
	defer close(c.done)
	br := bufio.NewReaderSize(r, lspMaxHeaderBytes)
	for {
		body, err := readLSPFrame(br)
		if err != nil {
			c.readErr = errLSPExited
			if err != io.EOF {
				c.readErr = fmt.Errorf("%w: %v", errLSPExited, err)
			}
			return
		}
		var m lspMsg
		if json.Unmarshal(body, &m) != nil {
			continue
		}
		if len(m.ID) > 0 && m.Method != "" {
			nctx, cancel := context.WithTimeout(context.Background(), lspNotifyWait)
			_ = c.send(nctx, replyUnsupported(m.ID))
			cancel()
			continue
		}
		if len(m.ID) == 0 {
			continue
		}
		id, err := strconv.ParseInt(string(m.ID), 10, 64)
		if err != nil {
			continue
		}
		c.mu.Lock()
		ch := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if ch != nil {
			ch <- m
		}
	}
}

type lspReply struct {
	raw json.RawMessage
}

func replyUnsupported(id json.RawMessage) lspReply {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32601, "message": "method not supported"}})
	return lspReply{raw: b}
}

func readLSPHeader(r *bufio.Reader) (int, error) {
	remaining, length := lspMaxHeaderBytes, -1
	for {
		line, err := r.ReadSlice('\n')
		if len(line) > remaining || errors.Is(err, bufio.ErrBufferFull) {
			return 0, fmt.Errorf("LSP header exceeds %d bytes", lspMaxHeaderBytes)
		}
		if err != nil {
			if err == io.EOF && len(line) == 0 && remaining == lspMaxHeaderBytes {
				return 0, io.EOF
			}
			return 0, fmt.Errorf("reading LSP header: %w", err)
		}
		remaining -= len(line)
		value := strings.TrimRight(string(line), "\r\n")
		if value == "" {
			break
		}
		if v, ok := strings.CutPrefix(value, "Content-Length:"); ok {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil || n < 0 {
				return 0, errors.New("bad Content-Length")
			}
			if n > lspMaxBodyBytes {
				return 0, fmt.Errorf("LSP body exceeds %d bytes (Content-Length: %d)", lspMaxBodyBytes, n)
			}
			length = n
		}
		if remaining == 0 {
			return 0, fmt.Errorf("LSP header exceeds %d bytes", lspMaxHeaderBytes)
		}
	}
	if length < 0 {
		return 0, errors.New("missing Content-Length")
	}
	return length, nil
}

func readLSPFrame(r *bufio.Reader) ([]byte, error) {
	length, err := readLSPHeader(r)
	if err != nil {
		return nil, err
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, fmt.Errorf("reading LSP body (%d bytes): %w", length, err)
	}
	return body, nil
}

func (c *lspClient) send(ctx context.Context, v any) error {
	select {
	case <-c.done:
		return c.readErr
	default:
	}
	var frame []byte
	if r, ok := v.(lspReply); ok {
		frame = append([]byte(fmt.Sprintf("Content-Length: %d\r\n\r\n", len(r.raw))), r.raw...)
	} else {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		frame = append([]byte(fmt.Sprintf("Content-Length: %d\r\n\r\n", len(data))), data...)
	}
	f := lspFrame{data: frame, err: make(chan error, 1)}
	select {
	case c.out <- f:
	case <-c.done:
		return c.readErr
	case <-c.wfail:
		return errLSPExited
	case <-c.quit:
		return errLSPExited
	case <-ctx.Done():
		c.dirty.Store(true)
		return ctx.Err()
	}
	select {
	case err := <-f.err:
		if err != nil {
			return errLSPExited
		}
		return nil
	case <-c.done:
		return c.readErr
	case <-c.wfail:
		return errLSPExited
	case <-c.quit:
		return errLSPExited
	case <-ctx.Done():
		c.dirty.Store(true)
		return ctx.Err()
	}
}

func (c *lspClient) post(method string, params any) error {
	ctx, cancel := context.WithTimeout(context.Background(), lspNotifyWait)
	defer cancel()
	return c.send(ctx, map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (c *lspClient) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	msg := map[string]any{"method": method}
	if params != nil {
		msg["params"] = params
	}
	id, ch, err := c.sendRequest(ctx, msg)
	if err != nil {
		return nil, err
	}
	return c.waitReply(ctx, id, ch)
}

func (c *lspClient) sendRequest(ctx context.Context, msg map[string]any) (int64, <-chan lspMsg, error) {
	id := c.nextID.Add(1)
	ch := make(chan lspMsg, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()
	msg["jsonrpc"], msg["id"] = "2.0", id
	if err := c.send(ctx, msg); err != nil {
		c.removePending(id)
		return 0, nil, err
	}
	return id, ch, nil
}

func (c *lspClient) removePending(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func (c *lspClient) waitReply(ctx context.Context, id int64, ch <-chan lspMsg) (json.RawMessage, error) {
	defer c.removePending(id)
	select {
	case m := <-ch:
		return m.reply()
	case <-c.done:
		select {
		case m := <-ch:
			return m.reply()
		default:
			return nil, c.readErr
		}
	case <-c.wfail:
		return nil, errLSPExited
	case <-ctx.Done():
		go func() {
			nctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			_ = c.send(nctx, map[string]any{"jsonrpc": "2.0", "method": "$/cancelRequest", "params": map[string]any{"id": id}})
		}()
		return nil, ctx.Err()
	}
}

func (m lspMsg) reply() (json.RawMessage, error) {
	if m.Error != nil {
		return nil, errors.New(m.Error.Message)
	}
	return m.Result, nil
}

func (c *lspClient) query(ctx context.Context, uri, text, method string, params any) (json.RawMessage, error) {
	if c.queryGate != nil {
		c.queryGate()
	}
	c.orderMu.Lock()
	if c.dirty.Load() {
		c.orderMu.Unlock()
		return nil, errLSPExited
	}
	if err := c.syncDocument(ctx, uri, text); err != nil {
		c.orderMu.Unlock()
		return nil, err
	}
	id, ch, err := c.sendRequest(ctx, map[string]any{"method": method, "params": params})
	c.orderMu.Unlock()
	if err != nil {
		return nil, err
	}
	return c.waitReply(ctx, id, ch)
}

func (c *lspClient) close() {
	c.closing.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), c.grace)
		defer cancel()
		_, _ = c.request(ctx, "shutdown", nil)
		nctx, ncancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		_ = c.send(nctx, map[string]any{"jsonrpc": "2.0", "method": "exit"})
		ncancel()
		_ = c.stdin.Close()
		select {
		case <-c.wait:
		case <-time.After(c.grace):
			if c.cmd.Process != nil {
				_ = proc.Terminate(c.cmd.Process.Pid, c.grace)
			}
			select {
			case <-c.wait:
			case <-time.After(proc.Grace + time.Second):
			}
		}
		close(c.quit)
	})
}

func (c *lspClient) syncDocument(ctx context.Context, uri, text string) error {
	if c.syncHook != nil {
		c.syncHook()
	}
	c.mu.Lock()
	old, ok := c.docs[uri]
	ver := c.version[uri] + 1
	c.mu.Unlock()
	var err error
	if !ok {
		err = c.send(ctx, lspNotify{JSONRPC: "2.0", Method: "textDocument/didOpen", Params: lspDidOpen{TextDocument: lspDocItem{URI: uri, LanguageID: "go", Version: ver, Text: text}}})
	} else if old != text {
		err = c.send(ctx, lspNotify{JSONRPC: "2.0", Method: "textDocument/didChange", Params: lspDidChange{
			TextDocument:   lspChangeVersion{URI: uri, Version: ver},
			ContentChanges: []lspContentChange{{Text: text}},
		}})
	}
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.docs[uri] = text
	c.version[uri] = ver
	c.mu.Unlock()
	return nil
}

func fileURI(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return "file://" + (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath()
}

func uriPath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return uri
	}
	return u.Path
}

type lspOutPos struct {
	Line   int `json:"line"`
	Column int `json:"column"`
}

type lspOutRange struct {
	Start lspOutPos `json:"start"`
	End   lspOutPos `json:"end"`
}

type lspOutLoc struct {
	File  string      `json:"file"`
	Range lspOutRange `json:"range"`
}

type lspResult struct {
	Locations []lspOutLoc `json:"locations"`
	Truncated bool        `json:"truncated"`
	Total     *int        `json:"total,omitempty"`
}

func LSP() *Function {
	return &Function{
		Name: "lsp",
		Label: func(_ *Env, in json.RawMessage) string {
			a, err := decode[lspArgs](in)
			if err != nil || a.FilePath == "" {
				return "lsp"
			}
			return "lsp " + a.Action + " " + filepath.Base(a.FilePath) + ":" + strconv.Itoa(max(a.Line, 1)) + ":" + strconv.Itoa(max(a.Column, 1))
		},
		Run: func(ctx context.Context, env *Env, in json.RawMessage, _ func(string)) Result {
			if env.LSP == nil {
				return errResult("lsp: not enabled")
			}
			return runLSP(ctx, env, env.LSP, in)
		},
		Code: CodeSpec{
			Name:     "lsp",
			Params:   []string{"action", "file_path", "line", "column"},
			Required: 4,
			Doc:      fmt.Sprintf("lsp(action, file_path, line, column) → {locations, truncated, total?} — Go semantic lookup through the configured language server (gopls) on the saved file contents; action is \"definition\" or \"references\"; line and column are 1-based (column in UTF-16 code units like editors). Reads the file from disk and syncs it before every query. Refused in read-only mode; in project mode the server runs in the same sandbox. Results are capped at %d locations (truncated and total say so); a failure returns status \"not_installed\", \"not_ready\", \"timeout\" or \"unavailable\" and you can fall back to rg.", lspMaxItems),
		},
	}
}

func runLSP(ctx context.Context, env *Env, m *LSPManager, in json.RawMessage) Result {
	a, err := decode[lspArgs](in)
	if err != nil {
		return errResult("lsp: %v", err)
	}
	if a.Action != "definition" && a.Action != "references" {
		return errResult("lsp: action must be definition or references")
	}
	if a.FilePath == "" {
		return errResult("lsp: file_path is required")
	}
	if a.Line < 1 || a.Column < 1 {
		return errResult("lsp: line and column are 1-based")
	}
	if err := lspAllowed(env); err != nil {
		return deniedResult("lsp: %s", err)
	}
	path := env.resolve(a.FilePath)
	data, err := os.ReadFile(path)
	if err != nil {
		return errResult("lsp: %v", err)
	}
	if isBinary(data) || !utf8.Valid(data) {
		return errResult("lsp: %s is not UTF-8 text", a.FilePath)
	}
	text := string(data)
	pos, ok := lspPositionAt(text, a.Line, a.Column)
	if !ok {
		return errResult("lsp: line %d column %d is outside %s", a.Line, a.Column, a.FilePath)
	}
	fail := func(status string, err error) Result {
		return Result{
			Text:    "lsp " + status + ": " + err.Error(),
			IsError: true,
			Value: lspJSON(struct {
				Status  string `json:"status"`
				Message string `json:"message"`
			}{status, err.Error()}),
		}
	}
	c, err := m.get(ctx, env)
	if err != nil {
		var f lspFailure
		if errors.As(err, &f) {
			if f.status == "denied" {
				return deniedResult("lsp: %s", f.err)
			}
			if aerr := lspAllowed(env); aerr != nil {
				return deniedResult("lsp: %s", aerr)
			}
			return fail(f.status, f.err)
		}
		return fail("unavailable", err)
	}
	uri := fileURI(path)
	qctx, cancel := context.WithTimeout(ctx, m.query)
	defer cancel()
	params := lspPosParams{TextDocument: lspDocID{URI: uri}, Position: pos}
	method := "textDocument/definition"
	if a.Action == "references" {
		method = "textDocument/references"
		params.Context = &lspRefCtx{IncludeDeclaration: true}
	}
	raw, err := c.query(qctx, uri, text, method, params)
	if err != nil {
		if c.dirty.Load() || errors.Is(err, errLSPExited) {
			m.evict(c)
		}
		status := "unavailable"
		if errors.Is(err, context.DeadlineExceeded) {
			status = "timeout"
		}
		return fail(status, err)
	}
	locs, err := parseLSPLocations(raw)
	if err != nil {
		return errResult("lsp: bad result: %v", err)
	}
	out := make([]lspOutLoc, 0, len(locs))
	for _, l := range locs {
		out = append(out, lspOutLoc{File: env.rel(uriPath(l.URI)), Range: lspOutRange{
			Start: lspOutPos{Line: l.Range.Start.Line + 1, Column: l.Range.Start.Character + 1},
			End:   lspOutPos{Line: l.Range.End.Line + 1, Column: l.Range.End.Character + 1},
		}})
	}
	total := len(out)
	truncated := len(out) > lspMaxItems
	if truncated {
		out = out[:lspMaxItems]
	}
	res := lspResult{Locations: out, Truncated: truncated}
	if truncated {
		res.Total = &total
	}
	b := lspJSON(res)
	summary := strutil.Plural(total, "location")
	if total == 0 {
		return Result{Text: "no locations", Value: b, Summary: "no locations"}
	}
	lines := make([]string, 0, len(out))
	for _, l := range out {
		lines = append(lines, fmt.Sprintf("%s:%d:%d", l.File, l.Range.Start.Line, l.Range.Start.Column))
	}
	textOut := strings.Join(lines, "\n")
	if truncated {
		textOut += fmt.Sprintf("\n… %d more (truncated)", total-len(out))
		summary += " (truncated)"
	}
	return Result{Text: textOut, Value: b, Summary: summary}
}

func parseLSPLocations(raw json.RawMessage) ([]lspLocation, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var locs []lspLocation
		if err := json.Unmarshal(raw, &locs); err != nil {
			return nil, err
		}
		return locs, nil
	}
	var one lspLocation
	if err := json.Unmarshal(raw, &one); err != nil {
		return nil, err
	}
	if one.URI == "" {
		return nil, nil
	}
	return []lspLocation{one}, nil
}

func lspPositionAt(text string, line, column int) (lspPosition, bool) {
	if line < 1 || column < 1 {
		return lspPosition{}, false
	}
	lines := strings.Split(text, "\n")
	if line > len(lines) {
		return lspPosition{}, false
	}
	s := strings.TrimSuffix(lines[line-1], "\r")
	target := column - 1
	units := 0
	for _, r := range s {
		if units >= target {
			break
		}
		units += utf16.RuneLen(r)
		if units > target {
			return lspPosition{}, false
		}
	}
	if units != target {
		return lspPosition{}, false
	}
	return lspPosition{Line: line - 1, Character: target}, true
}

func lspJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
