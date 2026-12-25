package tools

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestLSPFrameErrorRestartsClient(t *testing.T) {
	t.Parallel()
	marker := filepath.Join(t.TempDir(), "invalid-frame")
	k, m := lspKit(t, fakeConfig(t, "frame-error-once", "QIT_FAKE_LSP_CRASHMARK="+marker))
	k.file("main.go", "package main\n")
	const query = `lsp("definition", "main.go", 1, 1)`
	res := k.cell("const r = await " + query + "; return r.status + ': ' + r.message")
	if res.IsError || !strings.Contains(res.Text, "unavailable:") || !strings.Contains(res.Text, "LSP body exceeds") {
		t.Fatalf("invalid frame: %+v", res)
	}
	m.mu.Lock()
	failed := m.client
	m.mu.Unlock()
	if failed != nil {
		t.Fatal("client with invalid frame was not evicted")
	}
	k.env.NewTurn()
	res = k.cell("const r = await " + query + "; return r.locations.length")
	if res.IsError || res.Text != "1" {
		t.Fatalf("query after restart: %+v", res)
	}
}
