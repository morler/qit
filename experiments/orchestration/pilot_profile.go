package orchestration

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/paul-nameless/qit/internal/config"
)

func ProfilePilot(ctx context.Context, out io.Writer, dir, profile string) error {
	if profile != "fast" && profile != "reviewer" {
		return errors.New("pilot profile must be fast or reviewer")
	}
	cfg, err := config.Load("", profile)
	if err != nil {
		return err
	}
	model, err := profilePilotModel(cfg, profile)
	if err != nil {
		return err
	}
	return runPilot(ctx, out, dir, model, profileSamplePrefix+profile, profileSamplePrefix+profile+"-")
}

func profilePilotModel(cfg config.Config, profile string) (pilotModel, error) {
	if cfg.API != "openai" {
		return pilotModel{}, errors.New("profile pilot requires Chat Completions")
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return pilotModel{}, errors.New("invalid profile pilot base URL")
	}
	local := u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	if (profile == "fast" && (!local || u.Scheme != "http")) || (profile == "reviewer" && u.Scheme != "https") {
		return pilotModel{}, errors.New("fast pilot requires HTTP loopback; reviewer pilot requires HTTPS")
	}
	key, err := cfg.ResolveAPIKey()
	if err != nil && !cfg.NoKeyOK() {
		return pilotModel{}, errors.New("could not resolve pilot profile credentials")
	}
	headers := make(http.Header)
	for k, v := range cfg.SessionHeaders() {
		headers.Set(k, v)
	}
	headers.Set("Authorization", "Bearer "+key)
	return pilotModel{
		endpoint: strings.TrimRight(u.String(), "/") + "/chat/completions",
		client:   newPilotClient(), snapshot: cfg.Model, chat: true, headers: headers, effort: cfg.ReasoningEffort,
	}, nil
}
