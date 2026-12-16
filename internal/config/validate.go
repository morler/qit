package config

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
)

var (
	apis             = []string{"openai", "responses", "anthropic", "gemini"}
	Efforts          = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}
	cacheTTLs        = []string{"5m", "1h"}
	SubagentPolicies = []string{"off", "proactive"}
)

const subagentHardLimitMax = 86400

func (c Config) validate() error {
	checks := []error{
		oneOf("api", c.API, apis),
		oneOf("cache_ttl", c.CacheTTL, cacheTTLs),
		oneOf("reasoning_effort", c.ReasoningEffort, Efforts),
		oneOf("mode", c.Mode, modeNames),
		oneOf("subagent_policy", c.SubagentPolicy, SubagentPolicies),
		atLeast("max_tokens", c.MaxTokens, 1),
		atLeast("bash_timeout", c.BashTimeout, 1),
		atLeast("max_rounds", c.MaxRounds, 0),
		atLeast("subagent_concurrency", c.SubagentConcurrency, 0),
		atLeast("subagent_stall_after", c.SubagentStallAfter, 1),
		within("subagent_hard_limit", c.SubagentHardLimit, 0, subagentHardLimitMax),
	}
	checks = append(checks, c.checkWritable(), checkProviderHeaders(c.Headers), c.checkJev())
	for _, name := range sortedKeys(c.MCP) {
		checks = append(checks, c.MCP[name].validate("mcp."+name))
	}
	for _, err := range checks {
		if err != nil {
			return err
		}
	}
	return nil
}

func (c Config) checkWritable() error {
	for i, p := range c.ProjectWritable {
		if !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~/") {
			return fmt.Errorf("key \"project_writable.%d\": %q must be an absolute path or start with ~/", i, p)
		}
	}
	return nil
}

func (c Config) checkJev() error {
	if c.Jev == nil || c.Jev.Endpoint == "" {
		return nil
	}
	u, err := url.Parse(c.Jev.Endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("key \"jev.endpoint\": %q must be an http or https URL with a host", c.Jev.Endpoint)
	}
	return nil
}

func (c Config) checkSubagentProfiles() error {
	for i, name := range c.SubagentProfiles {
		if _, ok := c.Profiles[name]; !ok {
			return fmt.Errorf("key \"subagent_profiles.%d\": %w", i, c.unknownProfile(name))
		}
		if slices.Index(c.SubagentProfiles, name) < i {
			return fmt.Errorf("key \"subagent_profiles.%d\": %q is listed twice", i, name)
		}
	}
	return nil
}

// reservedHeaders are managed by the HTTP layer; a provider may not override them.
var reservedHeaders = []string{"authorization", "content-type", "content-length", "host"}

func checkProviderHeaders(headers map[string]string) error {
	for _, name := range sortedKeys(headers) {
		key := "providers.headers." + name
		if !validHeaderToken(name) {
			return fmt.Errorf("key %q: %q is not a valid header name", key, name)
		}
		if slices.Contains(reservedHeaders, strings.ToLower(name)) {
			return fmt.Errorf("key %q: %q is managed by qit; set api_key instead of Authorization", key, name)
		}
		if value := headers[name]; strings.ContainsAny(value, "\r\n") {
			return fmt.Errorf("key %q: value must not contain CR or LF", key)
		}
	}
	return nil
}
func validHeaderToken(s string) bool {
	if s == "" {
		return false
	}
	token := "!#$%&'*+-.0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ^_`abcdefghijklmnopqrstuvwxyz|~"
	for _, r := range s {
		if r <= ' ' || r >= 127 || !strings.ContainsRune(token, r) {
			return false
		}
	}
	return true
}

func oneOf(key, value string, allowed []string) error {
	if value == "" || slices.Contains(allowed, value) {
		return nil
	}
	return fmt.Errorf("key %q: %q is not one of %s", key, value, strings.Join(allowed, ", "))
}

func atLeast(key string, value, minimum int) error {
	if value >= minimum {
		return nil
	}
	return fmt.Errorf("key %q: must be at least %d, got %d", key, minimum, value)
}

func within(key string, value, minimum, maximum int) error {
	if value >= minimum && value <= maximum {
		return nil
	}
	return fmt.Errorf("key %q: must be between %d and %d, got %d", key, minimum, maximum, value)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
