package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paul-nameless/qit/internal/config"
	"github.com/paul-nameless/qit/internal/proc"
	"github.com/paul-nameless/qit/internal/tools/lsptest"
	"golang.org/x/sys/unix"
)

func lspKit(t *testing.T, cfg config.LSPConfig) (*cellKit, *LSPManager) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	m := NewLSPManager(cfg)
	m.second = func(d time.Duration) time.Duration {
		if d > 500*time.Millisecond {
			return 500 * time.Millisecond
		}
		return d
	}
	t.Cleanup(m.Close)
	k := newCellKit(t, LSP())
	k.env.LSP = m
	k.ctx = ctx
	return k, m
}

func fakeConfig(t *testing.T, mode, extraEnv string) config.LSPConfig {
	t.Helper()
	cfg, err := lsptest.Script(t.TempDir(), mode, extraEnv)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestLSPDefinitionAndReferences(t *testing.T) {
	t.Parallel()
	k, _ := lspKit(t, fakeConfig(t, "", "QIT_FAKE_LSP_REFS=3"))
	k.file("main.go", "package main\n\nfunc main() { foo() }\n\nfunc foo() {}\n")
	res := k.cell("const r = await lsp(\"definition\", \"main.go\", 3, 16); return r.locations[0].file + \":\" + r.locations[0].range.start.line + \":\" + r.locations[0].range.start.column + \" truncated=\" + r.truncated")
	if res.IsError || res.Text != "main.go:3:16 truncated=false" {
		t.Fatalf("definition: %+v", res)
	}
	res = k.cell("const r = await lsp(\"references\", \"main.go\", 5, 6); return r.locations.length + \" \" + r.locations[2].range.start.line + \" \" + r.truncated")
	if res.IsError || res.Text != "3 3 false" {
		t.Fatalf("references: %+v", res)
	}
}

func TestLSPTruncatesLongReferenceList(t *testing.T) {
	t.Parallel()
	k, _ := lspKit(t, fakeConfig(t, "", "QIT_FAKE_LSP_REFS=150"))
	k.file("main.go", "package main\nfunc main() {}\n")
	res := k.cell("const r = await lsp(\"references\", \"main.go\", 2, 1); return [r.locations.length, r.truncated, r.total].join(\" \")")
	if res.IsError || res.Text != "100 true 150" {
		t.Fatalf("references: %+v", res)
	}
}

func TestLSPNoResultIsNotAnError(t *testing.T) {
	t.Parallel()
	k, _ := lspKit(t, fakeConfig(t, "", ""))
	k.file("main.go", "package main // NO_RESULT\n")
	res := k.cell("const r = await lsp(\"definition\", \"main.go\", 1, 1); return r.locations.length + \" \" + r.truncated")
	if res.IsError || res.Text != "0 false" {
		t.Fatalf("no result: %+v", res)
	}
}

func TestLSPUTF16Column(t *testing.T) {
	t.Parallel()
	if _, ok := lspPositionAt("abc😀x\n", 1, 6); !ok {
		t.Fatal("column after a non-BMP rune was rejected")
	}
	if pos, ok := lspPositionAt("abc😀x\n", 1, 6); ok && pos.Character != 5 {
		t.Errorf("non-BMP character = %d, want 5", pos.Character)
	}
	if _, ok := lspPositionAt("abc😀x\n", 1, 5); ok {
		t.Error("a column inside a surrogate pair was accepted")
	}
	k, _ := lspKit(t, fakeConfig(t, "", ""))
	k.file("main.go", "package main\nconst 日本 = foo\n")
	res := k.cell("const r = await lsp(\"definition\", \"main.go\", 2, 9); return r.locations[0].range.start.column")
	if res.IsError || res.Text != "9" {
		t.Fatalf("utf16: %+v", res)
	}
	if res := k.cell("await lsp(\"definition\", \"main.go\", 99, 1)"); !res.IsError || !strings.Contains(res.Text, "outside") {
		t.Errorf("line out of range: %+v", res)
	}
}

func TestLSPUsesSavedContentAndSyncsChanges(t *testing.T) {
	t.Parallel()
	k, _ := lspKit(t, fakeConfig(t, "", ""))
	k.file("main.go", "package main\n// REPORT\n")
	res := k.cell("const r = await lsp(\"definition\", \"main.go\", 2, 4); return r.locations[0].range.start.column")
	if res.IsError || res.Text != "101" {
		t.Fatalf("first open: %+v", res)
	}
	res = k.cell("const r = await lsp(\"definition\", \"main.go\", 2, 4); return r.locations[0].range.start.column")
	if res.IsError || res.Text != "101" {
		t.Fatalf("unchanged file sent a notification: %+v", res)
	}
	k.file("main.go", "package main\n// REPORT CHANGED\n")
	res = k.cell("const r = await lsp(\"definition\", \"main.go\", 2, 4); return r.locations[0].range.start.column")
	if res.IsError || withoutNudges(res.Text) != "102" {
		t.Fatalf("changed file was not synced: %+v", res)
	}
}

func parseResultColumn(raw json.RawMessage) (int, error) {
	var one lspLocation
	if err := json.Unmarshal(raw, &one); err != nil {
		return 0, err
	}
	return one.Range.Start.Character, nil
}

func TestLSPConcurrentFirstQueryKeepsOrder(t *testing.T) {
	t.Parallel()
	k, m := lspKit(t, fakeConfig(t, "", ""))
	k.file("main.go", "package main\n// REPORT\n")
	c, err := m.get(k.ctx, k.env)
	if err != nil {
		t.Fatal(err)
	}
	text := "package main\n// REPORT\n"
	uri := fileURI(filepath.Join(k.dir, "main.go"))
	params := lspPosParams{TextDocument: lspDocID{URI: uri}, Position: lspPosition{Line: 1, Character: 4}}
	var barrier sync.WaitGroup
	barrier.Add(4)
	c.queryGate = func() {
		barrier.Done()
		barrier.Wait()
	}
	var violations atomic.Int32
	c.syncHook = func() {
		if c.orderMu.TryLock() {
			c.orderMu.Unlock()
			violations.Add(1)
		}
	}
	var wg sync.WaitGroup
	results := make(chan json.RawMessage, 4)
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			raw, err := c.query(k.ctx, uri, text, "textDocument/definition", params)
			if err != nil {
				errs <- err
				return
			}
			results <- raw
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for e := range errs {
		t.Errorf("concurrent query: %v", e)
	}
	for raw := range results {
		col, err := parseResultColumn(raw)
		if err != nil || col != 100 {
			t.Errorf("concurrent query result = %s (err=%v), want column 100", raw, err)
		}
	}
	if n := violations.Load(); n != 0 {
		t.Errorf("%d syncDocument calls ran without orderMu held", n)
	}
}

func TestLSPRefusedAndUnavailable(t *testing.T) {
	t.Parallel()
	k, _ := lspKit(t, fakeConfig(t, "init-exit", ""))
	k.file("main.go", "package main\n")
	k.env.Mode = readOnlyMode
	res := k.cell("await lsp(\"definition\", \"main.go\", 1, 1)")
	if !res.IsError || !strings.Contains(res.Text, "read-only") {
		t.Errorf("read-only: %+v", res)
	}
	k.env.Mode = nil
	res = k.cell("const r = await lsp(\"definition\", \"main.go\", 1, 1); return [r.status, r.message].join(\" \")")
	if res.IsError || !strings.Contains(res.Text, "unavailable") || !strings.Contains(res.Text, "crashed") {
		t.Errorf("crash: %+v", res)
	}
	k2, _ := lspKit(t, config.LSPConfig{Command: filepath.Join(t.TempDir(), "missing-gopls"), Args: []string{"serve"}})
	k2.file("main.go", "package main\n")
	res = k2.cell("return (await lsp(\"definition\", \"main.go\", 1, 1)).status")
	if res.IsError || res.Text != "not_installed" {
		t.Errorf("missing: %+v", res)
	}
}

func TestLSPTimeoutAndCancel(t *testing.T) {
	t.Parallel()
	k, _ := lspKit(t, fakeConfig(t, "query-hang", ""))
	k.file("main.go", "package main\n")
	k.env.LSP.query = 100 * time.Millisecond
	res := k.cell("const r = await lsp(\"definition\", \"main.go\", 1, 1); return r.status")
	if res.IsError || res.Text != "timeout" {
		t.Errorf("timeout: %+v", res)
	}
	k.env.LSP.query = time.Minute
	k.env.NewTurn()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	res = k.cellCtx(ctx, "await lsp(\"definition\", \"main.go\", 1, 2)", 0)
	if !res.IsError || !strings.Contains(res.Text, "interrupted") {
		t.Errorf("cancel: %+v", res)
	}
}

func TestLSPBlockedWriteIsCancellable(t *testing.T) {
	t.Parallel()
	pidlog := filepath.Join(t.TempDir(), "pids")
	gate := fifoFile(t, filepath.Join(t.TempDir(), "gate"))
	k, m := lspKit(t, fakeConfig(t, "no-read", "QIT_FAKE_LSP_PIDLOG="+pidlog+" "+lsptest.GateEnv+"="+gate.Name()))
	big := "package main\n// " + strings.Repeat("x", 4<<20) + "\n"
	k.file("big.go", big)
	m.query = 200 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res := k.cellCtx(ctx, "const r = await lsp(\"definition\", \"big.go\", 1, 1); return r.status", 0)
	if res.IsError || res.Text != "timeout" {
		t.Errorf("blocked write: %+v", res)
	}
	m.mu.Lock()
	c := m.client
	m.mu.Unlock()
	if c != nil {
		t.Errorf("dirty client was kept in manager: %+v", c)
	}
	data, err := os.ReadFile(pidlog)
	if err != nil {
		t.Fatal(err)
	}
	if len(strings.Fields(string(data))) != 1 {
		t.Fatalf("pid log = %q, want one process", string(data))
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	if pid <= 0 || procAlive(pid) {
		t.Errorf("blocked language server process %d is still alive", pid)
	}
}

func TestLSPDirtySyncEvictsClient(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gate := filepath.Join(dir, "gate")
	if err := unix.Mkfifo(gate, 0o600); err != nil {
		t.Fatal(err)
	}
	pidlog := filepath.Join(dir, "pids")
	cfg := fakeConfig(t, "", "QIT_FAKE_LSP_GATE="+gate+" QIT_FAKE_LSP_PIDLOG="+pidlog)
	k, m := lspKit(t, cfg)
	big := "package main\n// " + strings.Repeat("x", 4<<20) + "\n"
	k.file("big.go", big)
	m.query = 150 * time.Millisecond
	res := k.cell("const r = await lsp(\"definition\", \"big.go\", 1, 1); return r.status")
	if res.IsError || res.Text != "timeout" {
		t.Fatalf("blocked first query: %+v", res)
	}
	m.mu.Lock()
	first := m.client
	m.mu.Unlock()
	if first != nil {
		t.Fatalf("dirty client was kept after sync timeout: %+v", first)
	}
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	k.file("small.go", "package main\nvar a = 1\n")
	m.query = 5 * time.Second
	res = k.cell("const r = await lsp(\"definition\", \"small.go\", 2, 5); return r.locations[0].range.start.column")
	if res.IsError || res.Text != "5" {
		t.Fatalf("second query after dirty eviction: %+v", res)
	}
	data, err := os.ReadFile(pidlog)
	if err != nil {
		t.Fatal(err)
	}
	pids := strings.Fields(string(data))
	if len(pids) != 2 {
		t.Fatalf("pids logged = %q, want a fresh process after eviction", string(data))
	}
	firstPid, _ := strconv.Atoi(pids[0])
	if firstPid <= 0 || procAlive(firstPid) {
		t.Errorf("evicted language server process %d is still alive", firstPid)
	}
}

func TestLSPModeChangeDuringStartClosesProcess(t *testing.T) {
	if !HasSandbox() {
		t.Skip("no usable sandbox on this machine")
	}
	t.Parallel()
	dir := t.TempDir()
	pidlog := filepath.Join(dir, "pids")
	k, m := lspKit(t, fakeConfig(t, "", "QIT_FAKE_LSP_PIDLOG="+pidlog))
	k.env.Scratch = func() string { return filepath.Join(k.dir, "scratch") }
	if err := os.MkdirAll(k.env.Scratch(), 0o700); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	cur := config.ModeProject
	var unlocked, armed atomic.Bool
	k.env.Mode = func() config.Mode {
		if armed.Load() && m.spawnMu.TryLock() {
			m.spawnMu.Unlock()
			unlocked.Store(true)
		}
		mu.Lock()
		defer mu.Unlock()
		return cur
	}
	store := func() {
		mu.Lock()
		cur = config.ModeReadOnly
		mu.Unlock()
	}
	k.file("main.go", "package main\n")
	spawned := make(chan *exec.Cmd, 1)
	started := make(chan struct{})
	m.beforeStart = func() { armed.Store(true) }
	m.onStart = func(cmd *exec.Cmd) { spawned <- cmd }
	m.afterCheck = func() {
		armed.Store(false)
		close(started)
	}
	done := make(chan Result, 1)
	go func() { done <- k.cell("await lsp(\"definition\", \"main.go\", 1, 1)") }()
	cmd := <-spawned
	<-started
	setDone := make(chan struct{})
	go func() {
		m.SetMode(store)
		close(setDone)
	}()
	<-setDone
	res := <-done
	if !res.IsError {
		t.Errorf("query succeeded across a mode change at start: %+v", res)
	}
	m.mu.Lock()
	c := m.client
	m.mu.Unlock()
	if c != nil {
		t.Errorf("client installed after mode changed during start: %+v", c)
	}
	if cmd.ProcessState == nil {
		t.Error("spawned language server was not exited and reaped after the mode change")
	}
	if cmd.Path != sandbox().path {
		t.Errorf("project mode did not use the sandbox wrapper: path=%q", cmd.Path)
	}
	if unlocked.Load() {
		t.Error("startLSP checked the mode without holding spawnMu, so SetMode could interleave")
	}
}

func TestLSPSendTimeoutMarksDirty(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gate := fifoFile(t, filepath.Join(dir, "gate"))
	k, m := lspKit(t, fakeConfig(t, "", lsptest.GateEnv+"="+gate.Name()))
	k.file("main.go", "package main\n")
	c, err := m.get(k.ctx, k.env)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := c.send(ctx, strings.Repeat("x", 4<<20)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked send err = %v, want deadline exceeded", err)
	}
	if !c.dirty.Load() {
		t.Fatal("client not marked dirty after send timeout")
	}
}

func TestLSPGetSkipsDirtyClient(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gate := fifoFile(t, filepath.Join(dir, "gate"))
	pidlog := filepath.Join(dir, "pids")
	cfg := fakeConfig(t, "", "QIT_FAKE_LSP_PIDLOG="+pidlog+" "+lsptest.GateEnv+"="+gate.Name())
	k, m := lspKit(t, cfg)
	big := "package main\n// " + strings.Repeat("x", 4<<20) + "\n"
	k.file("big.go", big)
	c, err := m.get(k.ctx, k.env)
	if err != nil {
		t.Fatal(err)
	}
	uri := fileURI(filepath.Join(k.dir, "big.go"))
	qctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := c.query(qctx, uri, big, "textDocument/definition", lspPosParams{TextDocument: lspDocID{URI: uri}, Position: lspPosition{}}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked query err = %v, want deadline exceeded", err)
	}
	if !c.dirty.Load() {
		t.Fatal("client not marked dirty after sync timeout")
	}
	if err := os.Remove(gate.Name()); err != nil {
		t.Fatal(err)
	}
	c2, err := m.get(k.ctx, k.env)
	if err != nil {
		t.Fatal(err)
	}
	if c2 == c {
		t.Fatal("get reused a dirty client")
	}
	select {
	case <-c.wait:
	case <-time.After(3 * time.Second):
		t.Fatal("dirty client process did not exit")
	}
	if procAlive(c.cmd.Process.Pid) {
		t.Errorf("dirty client process %d is still alive", c.cmd.Process.Pid)
	}
}

func TestLSPModeChangeBeforeStartDoesNotStartProcess(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pidlog := filepath.Join(dir, "pids")
	k, m := lspKit(t, fakeConfig(t, "", "QIT_FAKE_LSP_PIDLOG="+pidlog))
	k.file("main.go", "package main\n")
	m.beforeStart = func() { k.env.Mode = readOnlyMode }
	res := k.cell("const r = await lsp(\"definition\", \"main.go\", 1, 1); return r.status")
	if !res.IsError || !strings.Contains(res.Text, "read-only") {
		t.Errorf("mode change before start: %+v", res)
	}
	if _, err := os.Stat(pidlog); err == nil {
		if data, _ := os.ReadFile(pidlog); strings.TrimSpace(string(data)) != "" {
			t.Errorf("language server started after mode changed to read-only: %q", string(data))
		}
	}
	m.mu.Lock()
	c := m.client
	m.mu.Unlock()
	if c != nil {
		t.Error("client installed after mode changed to read-only")
	}
}

func TestLSPInitCancelDoesNotInstallClient(t *testing.T) {
	t.Parallel()
	fifo := fifoFile(t, filepath.Join(t.TempDir(), "started"))
	k, m := lspKit(t, fakeConfig(t, "init-hang", "QIT_FAKE_LSP_MARK="+fifo.Name()))
	k.file("main.go", "package main\n")
	done := make(chan Result, 1)
	go func() { done <- k.cell("await lsp(\"definition\", \"main.go\", 1, 1)") }()
	readFIFO(t, fifo)
	m.Reset()
	res := <-done
	if res.IsError || !strings.Contains(res.Text, "unavailable") {
		t.Errorf("reset during init: %+v", res)
	}
	m.mu.Lock()
	c := m.client
	m.mu.Unlock()
	if c != nil {
		t.Error("a client installed after Reset during startup")
	}
	m.Close()
}

func TestLSPManagerRestartsOnModeAndReusesProcess(t *testing.T) {
	t.Parallel()
	k, m := lspKit(t, fakeConfig(t, "", ""))
	k.file("main.go", "package main\nfunc a() {}\n")
	res := k.cell("await lsp(\"definition\", \"main.go\", 2, 1); await lsp(\"definition\", \"main.go\", 2, 2)")
	if res.IsError {
		t.Fatalf("queries: %+v", res)
	}
	m.mu.Lock()
	c1 := m.client
	m.mu.Unlock()
	if c1 == nil {
		t.Fatal("no client after queries")
	}
	k.env.Writable = []string{"/tmp/one"}
	k.env.NewTurn()
	res = k.cell("await lsp(\"definition\", \"main.go\", 2, 1)")
	if res.IsError {
		t.Errorf("after writable change: %+v", res)
	}
	m.mu.Lock()
	c2 := m.client
	m.mu.Unlock()
	if c2 == c1 || c2 == nil {
		t.Errorf("writable change reused the old process")
	}
	k.env.Mode = readOnlyMode
	res = k.cell("await lsp(\"definition\", \"main.go\", 2, 1)")
	if !res.IsError || !strings.Contains(res.Text, "read-only") {
		t.Errorf("read-only should refuse: %+v", res)
	}
	m.Reset()
	m.mu.Lock()
	c3 := m.client
	m.mu.Unlock()
	if c3 != nil {
		t.Errorf("Reset did not drop the client")
	}
}

func TestLSPCloseStopsProcess(t *testing.T) {
	t.Parallel()
	k, m := lspKit(t, fakeConfig(t, "", ""))
	k.file("main.go", "package main\n")
	if res := k.cell("await lsp(\"definition\", \"main.go\", 1, 1)"); res.IsError {
		t.Fatalf("query: %+v", res)
	}
	m.mu.Lock()
	c := m.client
	m.mu.Unlock()
	if c == nil || c.cmd.Process == nil {
		t.Fatal("no process started")
	}
	m.Close()
	select {
	case <-c.wait:
	case <-time.After(3 * time.Second):
		t.Fatal("process did not exit after Close")
	}
	if procAlive(c.cmd.Process.Pid) {
		t.Errorf("language server process %d is still alive after Close", c.cmd.Process.Pid)
	}
}

func TestLSPCrashRecoversOnNextQuery(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	crash := filepath.Join(dir, "crash")
	k, m := lspKit(t, fakeConfig(t, "crash-once", "QIT_FAKE_LSP_CRASHMARK="+crash))
	k.file("main.go", "package main\nvar a = 1\n")
	res := k.cell("const r = await lsp(\"definition\", \"main.go\", 2, 5); return r.status")
	if res.IsError || res.Text != "unavailable" {
		t.Fatalf("first query after crash: %+v", res)
	}
	k.env.NewTurn()
	res = k.cell("const r = await lsp(\"definition\", \"main.go\", 2, 5); return r.locations[0].range.start.column")
	if res.IsError || res.Text != "5" {
		t.Fatalf("restart after crash: %+v", res)
	}
	m.mu.Lock()
	c := m.client
	m.mu.Unlock()
	if c == nil || c.exited() {
		t.Error("no live client after recovery")
	}
}

func TestLSPRejectsServerApplyEdit(t *testing.T) {
	t.Parallel()
	k, _ := lspKit(t, fakeConfig(t, "apply-edit", ""))
	k.file("main.go", "package main\n")
	res := k.cell("const r = await lsp(\"definition\", \"main.go\", 1, 1); return r.locations[0].range.start.column")
	if res.IsError || withoutNudges(res.Text) != "51" {
		t.Fatalf("applyEdit was not rejected: %+v", res)
	}
}

func TestLSPProjectModeRunsInSandboxWithCache(t *testing.T) {
	if !HasSandbox() {
		t.Skip("no usable sandbox on this machine")
	}
	t.Parallel()
	dir := t.TempDir()
	cfg := fakeConfig(t, "project-check", "")
	k, m := lspKit(t, cfg)
	k.env.Cwd = dir
	k.env.Mode = func() config.Mode { return config.ModeProject }
	k.env.Scratch = func() string { return filepath.Join(dir, "scratch") }
	if err := os.MkdirAll(k.env.Scratch(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := k.cell("const r = await lsp(\"definition\", \"main.go\", 1, 1); return r.locations[0].range.start.column")
	if res.IsError || res.Text != "78" {
		t.Fatalf("project query: %+v", res)
	}
	m.mu.Lock()
	c := m.client
	m.mu.Unlock()
	if c == nil || c.cmd == nil {
		t.Fatal("no client started")
	}
	sb := sandbox()
	if c.cmd.Path != sb.path {
		t.Errorf("project mode ran without the sandbox wrapper: path=%q want %q args=%v", c.cmd.Path, sb.path, c.cmd.Args)
	}
	if !strings.Contains(strings.Join(c.cmd.Args, " "), "--ro-bind / /") && runtime.GOOS == "linux" {
		t.Errorf("project mode bwrap args lack read-only root: %v", c.cmd.Args)
	}
}

func TestLSPErrorStatus(t *testing.T) {
	t.Parallel()
	k, _ := lspKit(t, fakeConfig(t, "query-error", ""))
	k.file("main.go", "package main\n")
	res := k.cell("const r = await lsp(\"definition\", \"main.go\", 1, 1); return r.message")
	if res.IsError || !strings.Contains(res.Text, "boom") {
		t.Errorf("query error: %+v", res)
	}
	res = k.cell("await lsp(\"bad\", \"main.go\", 1, 1)")
	if !res.IsError || !strings.Contains(res.Text, "action") {
		t.Errorf("bad action: %+v", res)
	}
}

func TestReadLSPFrameConsecutiveFrames(t *testing.T) {
	t.Parallel()
	first := []byte(`{"jsonrpc":"2.0","id":1,"result":{}}`)
	second := []byte(`{"jsonrpc":"2.0","id":2,"result":{"ok":true}}`)
	var wire []byte
	wire = append(wire, "Content-Length: "+strconv.Itoa(len(first))+"\r\nContent-Type: application/vscode-jsonrpc; charset=utf-8\r\nX-Extra: 1\r\n\r\n"...)
	wire = append(wire, first...)
	wire = append(wire, "Content-Length: "+strconv.Itoa(len(second))+"\r\n\r\n"...)
	wire = append(wire, second...)
	br := bufio.NewReaderSize(bytes.NewReader(wire), lspMaxHeaderBytes)
	for i, want := range [][]byte{first, second} {
		got, err := readLSPFrame(br)
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("frame %d = %q, want %q", i, got, want)
		}
	}
	if n, err := readLSPHeader(br); !errors.Is(err, io.EOF) || n != 0 {
		t.Fatalf("after frames: n=%d err=%v, want 0, io.EOF", n, err)
	}
}

func TestReadLSPHeaderExactLimit(t *testing.T) {
	t.Parallel()
	prefix := "Content-Length: 1\r\nX-Pad: "
	const suffix = "\r\n\r\n"
	header := prefix + strings.Repeat("a", lspMaxHeaderBytes-len(prefix)-len(suffix)) + suffix
	body, err := readLSPFrame(bufio.NewReaderSize(strings.NewReader(header+"x"), lspMaxHeaderBytes))
	if err != nil || string(body) != "x" {
		t.Fatalf("exact header frame: body=%q err=%v, want \"x\", nil", body, err)
	}
}

func TestReadLSPHeaderOverLimit(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		header string
	}{
		{
			name:   "total header bytes",
			header: "Content-Length: 1\r\n" + strings.Repeat("X: "+strings.Repeat("a", 123)+"\r\n", lspMaxHeaderBytes/128) + "\r\n",
		},
		{
			name:   "single long line",
			header: "Content-Length: 1\r\nX-Pad: " + strings.Repeat("a", lspMaxHeaderBytes) + "\r\n\r\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			br := bufio.NewReaderSize(strings.NewReader(tc.header), lspMaxHeaderBytes)
			if _, err := readLSPFrame(br); err == nil || !strings.Contains(err.Error(), "header exceeds") {
				t.Fatalf("readLSPFrame err = %v, want header exceeds", err)
			}
		})
	}
}

func TestReadLSPBodyLimit(t *testing.T) {
	t.Parallel()
	atLimit := "Content-Length: " + strconv.Itoa(lspMaxBodyBytes) + "\r\n\r\n"
	br := bufio.NewReaderSize(strings.NewReader(atLimit), lspMaxHeaderBytes)
	n, err := readLSPHeader(br)
	if err != nil || n != lspMaxBodyBytes {
		t.Fatalf("body at limit: n=%d err=%v, want %d, nil", n, err, lspMaxBodyBytes)
	}
	over := "Content-Length: " + strconv.Itoa(lspMaxBodyBytes+1) + "\r\n\r\n"
	br.Reset(strings.NewReader(over))
	if _, err := readLSPFrame(br); err == nil || !strings.Contains(err.Error(), "body exceeds") {
		t.Fatalf("body over limit err = %v, want body exceeds", err)
	}
}

func TestReadLSPFrameTruncated(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		wire string
		want string
	}{
		{
			name: "header",
			wire: "Content-Length: 5\r\nX-Pad: partial",
			want: "reading LSP header",
		},
		{
			name: "body",
			wire: "Content-Length: 5\r\n\r\nabc",
			want: "reading LSP body",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			br := bufio.NewReaderSize(strings.NewReader(tc.wire), lspMaxHeaderBytes)
			_, err := readLSPFrame(br)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("truncated %s err = %v, want %q", tc.name, err, tc.want)
			}
		})
	}
}

func TestReadLSPFrameEmptyStreamIsEOF(t *testing.T) {
	t.Parallel()
	br := bufio.NewReaderSize(strings.NewReader(""), lspMaxHeaderBytes)
	if _, err := readLSPFrame(br); !errors.Is(err, io.EOF) {
		t.Fatalf("empty stream err = %v, want io.EOF", err)
	}
}

func fifoFile(t *testing.T, path string) *os.File {
	t.Helper()
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func readFIFO(t *testing.T, f *os.File) string {
	t.Helper()
	if err := f.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil {
		t.Fatalf("no marker: %v", err)
	}
	return line
}

func procAlive(pid int) bool {
	return proc.Alive(pid)
}
