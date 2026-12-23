package config

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
)

type Provider struct {
	API          string `json:"api"`
	BaseURL      string `json:"base_url"`
	APIKey       string `json:"api_key"`
	APIKeyShell  string `json:"api_key_shell"`
	CacheControl *bool  `json:"cache_control"`
	// Headers are extra HTTP headers sent on every request to this provider.
	// Values may contain the {session_id} placeholder, replaced with a stable
	// per-run identifier: OpenCode Go answers 400 MissingSessionID without
	// x-opencode-session.
	Headers map[string]string `json:"headers"`
}

type JevConfig struct {
	Endpoint    string `json:"endpoint"`
	Model       string `json:"model"`
	APIKey      string `json:"api_key"`
	APIKeyShell string `json:"api_key_shell"`
}

type LSPConfig struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

type MCPServer struct {
	Command      string            `json:"command"`
	Args         []string          `json:"args"`
	Env          map[string]string `json:"env"`
	Description  string            `json:"description"`
	Tools        []string          `json:"tools"`
	ExcludeTools []string          `json:"exclude_tools"`
}

const (
	DefaultPicker      = "builtin"
	DefaultJevEndpoint = "https://api.typesafe.ai/v1/systemone"
	DefaultJevModel    = "jev-latest"
	JevKeyEnv          = "TYPESAFE_API_KEY"
)

type Config struct {
	Schema           string            `json:"$schema"`
	Model            string            `json:"model"`
	API              string            `json:"api"`
	Provider         string            `json:"provider"`
	BaseURL          string            `json:"base_url"`
	APIKey           string            `json:"api_key"`
	APIKeyShell      string            `json:"api_key_shell"`
	Headers          map[string]string `json:"headers"`
	ReasoningEffort  string            `json:"reasoning_effort"`
	MaxTokens        int               `json:"max_tokens"`
	CacheControl     *bool             `json:"cache_control"`
	CacheTTL         string            `json:"cache_ttl"`
	RequestReduction bool              `json:"request_reduction"`
	CompactAt        Threshold         `json:"compact_at"`
	CompactIdleAt    Threshold         `json:"compact_idle_at"`
	ContextWindow    Tokens            `json:"context_window"`
	MaxRounds        int               `json:"max_rounds"`
	ShowReasoning    *bool             `json:"show_reasoning"`
	TerminalImages   *bool             `json:"terminal_images"`
	RunCode          *bool             `json:"run_code"`
	ReadOnly         bool              `json:"read_only"`
	ReadOnlyAllow    []string          `json:"read_only_allow"`
	ProjectWritable  []string          `json:"project_writable"`
	Mode             string            `json:"mode"`
	BashTimeout      int               `json:"bash_timeout"`
	SystemPromptFile string            `json:"system_prompt_file"`
	SystemPrompt     string            `json:"-"`
	NoTools          bool              `json:"-"`
	systemPromptPath string
	SubagentProfiles []string                  `json:"subagent_profiles"`
	SubagentPolicy   string                    `json:"subagent_policy"`
	UseFor           string                    `json:"use_for"`
	InstructionFile  []string                  `json:"instruction_files"`
	SkillDirs        []string                  `json:"skill_dirs"`
	HookFiles        []string                  `json:"hook_files"`
	MCP              map[string]MCPServer      `json:"mcp"`
	Jev              *JevConfig                `json:"jev"`
	LSP              *LSPConfig                `json:"lsp"`
	Picker           string                    `json:"picker"`
	NotifyCmd        string                    `json:"notify_cmd"`
	FilePicker       string                    `json:"file_picker"`
	HistoryPicker    string                    `json:"history_picker"`
	SessionPicker    string                    `json:"session_picker"`
	Pager            string                    `json:"pager"`
	CopyCmd          string                    `json:"copy_cmd"`
	BuiltinSkills    *bool                     `json:"builtin_skills"`
	Providers        map[string]Provider       `json:"providers"`
	Profiles         map[string]jsontext.Value `json:"profiles"`
	DefaultProfile   string                    `json:"default_profile"`
	Profile          string                    `json:"-"`
	profileRaw       []byte
	globalMCP        map[string]MCPServer
	source           string
	subagents        []SubagentChoice

	SubagentConcurrency int `json:"subagent_concurrency"`
	SubagentStallAfter  int `json:"subagent_stall_after"`
	SubagentHardLimit   int `json:"subagent_hard_limit"`
}

func Dir() string {
	if d := os.Getenv("QI_CONFIG_DIR"); d != "" {
		return d
	}
	return filepath.Join(xdgDir("XDG_CONFIG_HOME", ".config"), "qit")
}

func DataDir() string {
	return filepath.Join(xdgDir("XDG_DATA_HOME", filepath.Join(".local", "share")), "qit")
}

func xdgDir(env, fallback string) string {
	if d := os.Getenv(env); filepath.IsAbs(d) {
		return d
	}
	return filepath.Join(Home(), fallback)
}

func Home() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

func ExpandHome(p string) string {
	if p == "~" {
		return Home()
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(Home(), p[2:])
	}
	return p
}

func ShortHome(p string) string {
	if rel, err := filepath.Rel(Home(), p); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.Join("~", rel)
	}
	return p
}

type Options struct {
	Path             string
	Profile          string
	Provider         string
	Model            string
	Effort           string
	SystemPromptFile string
	NoTools          bool
	Subagent         bool
}

func Load(path, profile string) (Config, error) {
	return Resolve(Options{Path: path, Profile: profile})
}

func DefaultPath() string {
	return filepath.Join(Dir(), "config.json")
}

func Resolve(o Options) (Config, error) {
	var c Config
	path, profile := o.Path, o.Profile
	if path == "" {
		path = DefaultPath()
	}
	path = ExpandHome(path)
	c.source = "config " + path
	if err := mergeFile(&c, path, path != DefaultPath()); err != nil {
		return c, err
	}
	c.globalMCP = c.MCP
	if err := c.validateGlobal(); err != nil {
		return c, fmt.Errorf("%s: %w", c.source, err)
	}
	if profile == "" {
		profile = c.DefaultProfile
	}
	base := c
	if err := c.useProfile(profile); err != nil {
		return c, err
	}
	profileEffort := c.ReasoningEffort
	if o.Provider != "" {
		if err := c.UseProvider(o.Provider); err != nil {
			return c, fmt.Errorf("-provider: %w", err)
		}
	}
	if o.Model != "" {
		c.SetModel(o.Model)
	}
	if o.Effort != "" {
		c.ReasoningEffort = o.Effort
	}
	where := c.source + `: key "system_prompt_file"`
	switch {
	case o.SystemPromptFile != "":
		c.SystemPromptFile, where = o.SystemPromptFile, "-system-prompt-file"
	case o.NoTools:
		c.SystemPromptFile = ""
	}
	if err := c.loadSystemPrompt(filepath.Dir(path)); err != nil {
		return c, fmt.Errorf("%s: %w", where, err)
	}
	c.NoTools = o.NoTools
	c.applyDefaults()
	if err := c.validate(); err != nil {
		return c, fmt.Errorf("%s: %w", c.source, err)
	}
	if o.Subagent || o.NoTools {
		return c, nil
	}
	if err := c.checkSubagentProfiles(); err != nil {
		return c, fmt.Errorf("%s: %w", c.source, err)
	}
	self := SubagentChoice{Name: SelfChoice, Model: c.Model, Effort: profileEffort, UseFor: c.UseFor, Self: true, Concurrency: c.SubagentConcurrency}
	subagents, err := base.subagentChoices(c.SubagentProfiles, self, filepath.Dir(path), o.SystemPromptFile == "")
	if err != nil {
		return c, fmt.Errorf("%s: %w", c.source, err)
	}
	c.subagents = subagents
	return c, nil
}

func (c *Config) useProfile(name string) error {
	source := c.source
	if name != "" {
		if _, ok := c.Profiles[name]; !ok {
			return fmt.Errorf("%s: %w", source, c.unknownProfile(name))
		}
		source = fmt.Sprintf("%s: profile %q", source, name)
	}
	if err := c.enterProfile(name); err != nil {
		return fmt.Errorf("%s: %w", source, err)
	}
	c.source = source
	return nil
}

func (c *Config) enterProfile(name string) error {
	if name != "" {
		raw := c.Profiles[name]
		if err := c.overlay(raw); err != nil {
			return err
		}
		c.Profile, c.profileRaw = name, raw
	}
	if err := c.loadProvider(c.Provider); err != nil {
		return fmt.Errorf("key \"provider\": %w", err)
	}
	if c.profileRaw != nil {
		return c.overlay(c.profileRaw)
	}
	return nil
}

func Check(path, profile string) error {
	c, err := Load(path, profile)
	if err != nil {
		return err
	}
	for _, name := range c.ProfileNames() {
		if _, err := Load(path, name); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) overlay(raw []byte) error {
	if err := clearKeys(c, raw); err != nil {
		return err
	}
	if err := decodeStrict(raw, c); err != nil {
		return err
	}
	return c.mergeMCP(raw)
}

var builtinProviders = map[string]Provider{
	"claude":    {API: "anthropic"},
	"anthropic": {API: "anthropic"},
	"openai":    {API: "openai"},
	"gemini":    {API: "gemini"},
}

func (c *Config) UseProvider(name string) error {
	if name == "" || (name == c.Provider && c.API != "") {
		return nil
	}
	p, err := c.provider(name)
	if err != nil {
		return err
	}
	c.Provider = name
	c.API, c.BaseURL, c.APIKey, c.APIKeyShell, c.CacheControl = p.API, p.BaseURL, p.APIKey, p.APIKeyShell, p.CacheControl
	c.Headers = p.Headers
	return nil
}

func (c *Config) loadProvider(name string) error {
	if name == "" {
		return nil
	}
	if _, named := c.Providers[name]; named {
		c.API = ""
		return c.UseProvider(name)
	}
	p, err := c.provider(name)
	if err != nil {
		return err
	}
	c.API = p.API
	return nil
}

func (c *Config) provider(name string) (Provider, error) {
	if p, ok := c.Providers[name]; ok {
		return p, nil
	}
	if p, ok := builtinProviders[strings.ToLower(name)]; ok {
		return p, nil
	}
	return Provider{}, fmt.Errorf("unknown provider %q", name)
}

func (c Config) unknownProfile(name string) error {
	known := "none defined"
	if names := c.ProfileNames(); len(names) > 0 {
		known = strings.Join(names, ", ")
	}
	return fmt.Errorf("unknown profile %q (profiles: %s)", name, known)
}

func (c Config) ProfileNames() []string {
	var names []string
	for n := range c.Profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func mergeFile(c *Config, path string, required bool) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && !required {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read config %s: %w", path, err)
	}
	if err := decodeStrict(data, c); err != nil {
		return fmt.Errorf("%s: %w", c.source, err)
	}
	if err := rejectMCPNulls(data); err != nil {
		return fmt.Errorf("%s: %w", c.source, err)
	}
	for _, name := range c.ProfileNames() {
		if err := checkProfile(c.Profiles[name]); err != nil {
			return fmt.Errorf("%s: profile %q: %w", c.source, name, err)
		}
	}
	return nil
}

func (c Config) validateGlobal() error {
	c.applyDefaults()
	return c.validate()
}

func (c *Config) applyDefaults() {
	if c.API == "" {
		c.API = "openai"
	}
	if c.API == "openai" && c.BaseURL == "" {
		if os.Getenv("OPENAI_API_KEY") == "" && os.Getenv("OPENROUTER_API_KEY") != "" {
			c.BaseURL = "https://openrouter.ai/api/v1"
		}
	}
	if c.SubagentPolicy == "" {
		c.SubagentPolicy = "off"
	}
	if c.Model == "" {
		switch {
		case c.API == "anthropic":
			c.Model = "claude-sonnet-5-5"
		case c.API == "gemini":
			c.Model = "gemini-3-flash"
		case strings.Contains(c.BaseURL, "openrouter"):
			c.Model = "openai/gpt-6-luna"
		default:
			c.Model = "gpt-6-luna"
		}
	}
	if c.MaxTokens == 0 {
		c.MaxTokens = 32000
	}
	if c.CompactAt == (Threshold{}) {
		c.CompactAt = Threshold{Tokens: 150000}
	}
	if c.CompactIdleAt == (Threshold{}) {
		c.CompactIdleAt = Threshold{Tokens: 100000}
	}
	if c.Picker == "" {
		c.Picker = DefaultPicker
	}
	c.toolDefaults()
	if c.BashTimeout == 0 {
		c.BashTimeout = 120
	}
	if c.SubagentStallAfter == 0 {
		c.SubagentStallAfter = 300
	}
	if len(c.InstructionFile) == 0 {
		c.InstructionFile = []string{"~/.agents/AGENTS.md", "AGENTS.md"}
	}
	if len(c.SkillDirs) == 0 {
		c.SkillDirs = []string{"~/.agents/skills", ".claude/skills", filepath.Join(Dir(), "skills")}
	}
	if len(c.HookFiles) == 0 {
		c.HookFiles = []string{"~/.agents/settings.json", ".claude/settings.json", ".claude/settings.local.json", filepath.Join(Dir(), "settings.json")}
	}
}

func (c *Config) toolDefaults() {
	mac := runtime.GOOS == "darwin"
	setDefault(&c.NotifyCmd, pick(mac, "terminal-notifier -title {title} -message {msg}", "notify-send {title} {msg}"))
	setDefault(&c.HistoryPicker, "{picker}")
	setDefault(&c.SessionPicker, pick(c.Picker == DefaultPicker, "{picker}", `{picker} --with-nth=2.. --nth=.. --preview '"$QI_BIN" -show {1}' --preview-window=right,60%`))
	setDefault(&c.Pager, os.Getenv("PAGER"))
	setDefault(&c.Pager, "less -R")
	setDefault(&c.CopyCmd, pick(mac, "pbcopy", firstOnPath("wl-copy", "xclip -selection clipboard")))
	setDefault(&c.FilePicker, "{picker}")
}

func firstOnPath(commands ...string) string {
	for _, c := range commands {
		if _, err := exec.LookPath(strings.Fields(c)[0]); err == nil {
			return c
		}
	}
	return commands[0]
}

func setDefault(field *string, value string) {
	if *field == "" {
		*field = value
	}
}

func pick(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}

func (c Config) ShowReasoningOn() bool {
	return c.ShowReasoning == nil || *c.ShowReasoning
}

func (c Config) TerminalImagesOn() bool {
	return c.TerminalImages == nil || *c.TerminalImages
}

func (c Config) RunCodeOn() bool {
	return c.RunCode == nil || *c.RunCode
}

func (c Config) BuiltinSkillsOn() bool {
	return c.BuiltinSkills == nil || *c.BuiltinSkills
}

func (c Config) SubagentPolicyOn() bool { return c.SubagentPolicy == "proactive" }

func PolicyValue(on bool) string {
	if on {
		return "proactive"
	}
	return "off"
}

func (c Config) ResolveAPIKey() (string, error) {
	if c.APIKey != "" {
		return c.APIKey, nil
	}
	if c.APIKeyShell != "" {
		return shellKey(c.APIKeyShell)
	}
	env := c.keyEnv()
	if v := os.Getenv(env); v != "" {
		return v, nil
	}
	return "", fmt.Errorf("no API key: set api_key_shell in %s or %s", ShortHome(DefaultPath()), env)
}

func shellKey(command string) (string, error) {
	cmd := exec.Command("sh", "-c", command)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	msg := strings.TrimSpace(stderr.String())
	if msg != "" {
		msg = ": " + msg
	}
	if err != nil {
		return "", fmt.Errorf("api_key_shell failed: %w%s", err, msg)
	}
	key := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	if key == "" {
		return "", errors.New("api_key_shell returned an empty key" + msg)
	}
	return key, nil
}

func (c Config) JevOn() bool {
	return c.Jev != nil || os.Getenv(JevKeyEnv) != ""
}

func (c Config) LSPOn() bool {
	return c.LSP != nil
}

func (c Config) LSPSettings() LSPConfig {
	var l LSPConfig
	if c.LSP != nil {
		l = *c.LSP
	}
	if l.Command == "" {
		l.Command = "gopls"
	}
	if l.Args == nil {
		l.Args = []string{"serve"}
	}
	return l
}

func (c Config) JevSettings() JevConfig {
	var j JevConfig
	if c.Jev != nil {
		j = *c.Jev
	}
	if j.Endpoint == "" {
		j.Endpoint = DefaultJevEndpoint
	}
	if j.Model == "" {
		j.Model = DefaultJevModel
	}
	return j
}

func (j JevConfig) ResolveAPIKey() (string, error) {
	if j.APIKey != "" {
		return j.APIKey, nil
	}
	if j.APIKeyShell != "" {
		return shellKey(j.APIKeyShell)
	}
	return os.Getenv(JevKeyEnv), nil
}

// NoKeyOK reports whether the config can run without an API key: providers
// that declare headers but no api_key or api_key_shell are usually local or
// gateway endpoints that authenticate elsewhere (for example an OpenCode Go
// endpoint that only needs x-opencode-session).
func (c Config) NoKeyOK() bool {
	if c.APIKey != "" || c.APIKeyShell != "" {
		return false
	}
	return len(c.Headers) > 0
}

// SessionHeaders returns a copy of the configured provider headers with the
// {session_id} placeholder replaced by a stable per-process identifier.
// OpenCode Go uses it to route a conversation to the same backend.
func (c Config) SessionHeaders() map[string]string {
	if len(c.Headers) == 0 {
		return nil
	}
	out := make(map[string]string, len(c.Headers))
	for k, v := range c.Headers {
		out[k] = strings.ReplaceAll(v, SessionIDPlaceholder, sessionID())
	}
	return out
}

// SessionIDPlaceholder is replaced in header values with a stable identifier.
const SessionIDPlaceholder = "{session_id}"

func sessionID() string {
	sessionOnce.Do(func() {
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err != nil {
			// A random id is a routing hint, not a security token. Falling back
			// to the PID keeps the header present and non-empty.
			generatedSessionID = "qit-" + strconv.Itoa(os.Getpid())
			return
		}
		generatedSessionID = "qit-" + hex.EncodeToString(raw[:])
	})
	return generatedSessionID
}

var (
	sessionOnce        sync.Once
	generatedSessionID string
)

func (c Config) keyEnv() string {
	switch {
	case c.API == "anthropic":
		return "ANTHROPIC_API_KEY"
	case c.API == "gemini":
		return "GOOGLE_API_KEY"
	case isOpenRouter(c.BaseURL):
		return "OPENROUTER_API_KEY"
	}
	return "OPENAI_API_KEY"
}

func isOpenRouter(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "openrouter.ai" || strings.HasSuffix(host, ".openrouter.ai")
}

func (c Config) ProfileSetsMode() bool {
	if c.profileRaw == nil {
		return false
	}
	var p struct {
		Mode     string `json:"mode"`
		ReadOnly bool   `json:"read_only"`
	}
	if json.Unmarshal(c.profileRaw, &p) != nil {
		return false
	}
	return p.ReadOnly || p.Mode != ""
}

func (c Config) StartMode() Mode {
	if c.ReadOnly {
		return ModeReadOnly
	}
	return ParseMode(c.Mode)
}

func (c *Config) DefaultCacheTTL(headless bool) {
	switch {
	case c.CacheTTL != "":
	case headless:
		c.CacheTTL = "5m"
	default:
		c.CacheTTL = "1h"
	}
}

func (c *Config) loadSystemPrompt(dir string) error {
	c.systemPromptPath = ""
	if c.SystemPromptFile == "" {
		return nil
	}
	c.systemPromptPath = ExpandHome(c.SystemPromptFile)
	if !filepath.IsAbs(c.systemPromptPath) {
		c.systemPromptPath = filepath.Join(dir, c.systemPromptPath)
	}
	return c.ReadSystemPrompt()
}

func (c *Config) ReadSystemPrompt() error {
	if c.systemPromptPath == "" {
		return nil
	}
	data, err := os.ReadFile(c.systemPromptPath)
	if err != nil {
		return err
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return fmt.Errorf("%s is empty", c.systemPromptPath)
	}
	c.SystemPrompt = text
	return nil
}
