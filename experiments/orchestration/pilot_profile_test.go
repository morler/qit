package orchestration

import (
	"net/http"
	"testing"

	"github.com/paul-nameless/qit/internal/config"
)

func TestProfilePilotModel(t *testing.T) {
	t.Parallel()
	cfg := config.Config{API: "openai", BaseURL: "https://example.test/inference/v1/", APIKey: "synthetic", Model: "example", ReasoningEffort: "high", Headers: map[string]string{"X-Session": "{session_id}"}}
	m, err := profilePilotModel(cfg, "reviewer")
	if err != nil {
		t.Fatal(err)
	}
	if m.endpoint != "https://example.test/inference/v1/chat/completions" || !m.chat || m.snapshot != "example" || m.effort != "high" || m.headers.Get("Authorization") != "Bearer synthetic" || m.headers.Get("X-Session") == "" || m.headers.Get("X-Session") == "{session_id}" {
		t.Fatal("profile settings were not applied")
	}
	if err := m.client.CheckRedirect(nil, nil); err != http.ErrUseLastResponse {
		t.Fatal("redirects must not forward credentials")
	}
	if _, err := profilePilotModel(cfg, "fast"); err == nil {
		t.Fatal("fast accepted a remote endpoint")
	}
	cfg.BaseURL = "http://127.0.0.1:8009/v1"
	if _, err := profilePilotModel(cfg, "reviewer"); err == nil {
		t.Fatal("reviewer accepted a cleartext endpoint")
	}
	if _, err := profilePilotModel(cfg, "fast"); err != nil {
		t.Fatal(err)
	}
}
