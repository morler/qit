package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/paul-nameless/qit/internal/config"
	"github.com/paul-nameless/qit/internal/llm"
	"github.com/paul-nameless/qit/internal/tools"
)

func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", "")
	return home
}

func TestDefaultAgentResources(t *testing.T) {
	home := isolateHome(t)
	project := t.TempDir()
	for path, body := range map[string]string{
		filepath.Join(home, ".agents", "AGENTS.md"):               "global agent instructions",
		filepath.Join(project, "AGENTS.md"):                       "project agent instructions",
		filepath.Join(project, "CLAUDE.md"):                       "legacy project instructions",
		filepath.Join(home, ".agents", "skills", "s", "SKILL.md"): "---\nname: s\ndescription: global skill\n---\nbody",
		filepath.Join(home, ".agents", "commands", "hello.md"):    "global command",
		filepath.Join(home, ".agents", "settings.json"):           "{}",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load("", "")
	if err != nil {
		t.Fatal(err)
	}
	skills, sys := LoadPrompt(project, cfg, "")
	if !strings.Contains(sys.Text[:sys.Static], "global agent instructions") ||
		!strings.Contains(sys.Text[sys.Static:sys.Session], "project agent instructions") ||
		strings.Contains(sys.Text, "legacy project instructions") {
		t.Errorf("unexpected instruction blocks: %q", sys.Text)
	}
	if !slices.ContainsFunc(skills, func(s Skill) bool { return s.Name == "s" }) {
		t.Errorf("global skill missing: %v", skills)
	}
	want := Command{Name: "hello", Path: filepath.Join(home, ".agents", "commands", "hello.md")}
	if got := LoadCommands(ProjectRoots(project)); !slices.Contains(got, want) {
		t.Errorf("global command missing: %v", got)
	}
	hooks, _ := SplitHookFiles(ExpandPaths([]string{project}, cfg.HookFiles))
	if !slices.Contains(hooks, filepath.Join(home, ".agents", "settings.json")) {
		t.Errorf("global hooks missing: %v", hooks)
	}
}

func TestBuiltinSkillInStaticPrompt(t *testing.T) {
	isolateHome(t)
	cfg := config.Config{SkillDirs: []string{".claude/skills"}}
	projA, projB := t.TempDir(), t.TempDir()
	skills, a := LoadPrompt(projA, cfg, "")
	_, b := LoadPrompt(projB, cfg, "")
	if len(skills) != 1 || skills[0].Name != "qit-config" || !skills[0].Builtin {
		t.Fatalf("skills %+v", skills)
	}
	static := a.Text[:a.Static]
	if !strings.Contains(static, "- [qit-config]("+skills[0].Path+") - Read and change qit's own settings") || !strings.Contains(static, skills[0].Path) {
		t.Errorf("built-in skill missing from the static part: %q", static)
	}
	if static != b.Text[:b.Static] || strings.Contains(static, projA) {
		t.Error("static part depends on the directory")
	}
	if skills[0].Path != "qit://skills/qit-config/SKILL.md" {
		t.Errorf("built-in skill path %q", skills[0].Path)
	}
	for path, want := range map[string][]byte{configSkillPath: configSkill, configSchemaPath: config.Schema} {
		if got, ok := tools.Embedded(path); !ok || !bytes.Equal(got, want) {
			t.Errorf("%s not served from memory", path)
		}
	}
	if cache, err := os.UserCacheDir(); err == nil {
		if entries, _ := os.ReadDir(cache); len(entries) != 0 {
			t.Errorf("nothing should be written to the cache dir: %v", entries)
		}
	}
	env := &tools.Env{Cwd: t.TempDir()}
	run := tools.Run(tools.Read(), tools.Write())
	res := run.Execute(context.Background(), env, []llm.Block{{ID: "r", Name: "run", Input: json.RawMessage(`{"code":"const s = await read('qit://skills/qit-config/SKILL.md'); const j = JSON.parse(await read('qit://skills/qit-config/schema.json')); let w = ''; try { await write('qit://skills/qit-config/SKILL.md', 'x') } catch (e) { w = e.message } return [s.includes('qit-config'), typeof j.properties, w].join('|')"}`)}}, nopDisplay{})
	if len(res) != 1 || !strings.Contains(res[0].Text, "true|object|") || !strings.Contains(res[0].Text, "read-only") {
		t.Errorf("reading the real built-in paths: %+v", res)
	}
	meta, body := ParseFrontmatter(string(configSkill))
	if meta.Name != "qit-config" || !strings.Contains(body, "schema.json") || !strings.Contains(body, "builtin_skills") {
		t.Errorf("skill file: %+v", meta)
	}
}

func TestBuiltinSkillsCanBeDisabled(t *testing.T) {
	isolateHome(t)
	off := false
	skills, sys := LoadPrompt(t.TempDir(), config.Config{BuiltinSkills: &off}, "")
	if len(skills) != 0 || strings.Contains(sys.Text, "qit-config") {
		t.Errorf("disabled built-in skill still listed: %+v", skills)
	}
}

func TestUserSkillOverridesBuiltin(t *testing.T) {
	home := isolateHome(t)
	own := filepath.Join(home, "skills", "qit-config", "SKILL.md")
	os.MkdirAll(filepath.Dir(own), 0o755)
	os.WriteFile(own, []byte("---\nname: qit-config\ndescription: mine\n---\n"), 0o600)
	skills, sys := LoadPrompt(t.TempDir(), config.Config{SkillDirs: []string{filepath.Join(home, "skills")}}, "")
	if len(skills) != 1 || skills[0].Path != own || !strings.Contains(sys.Text, "- [qit-config]("+own+") - mine") {
		t.Errorf("user skill should win: %+v", skills)
	}
}

func TestBuiltinSkillStaysGlobalInsideHome(t *testing.T) {
	home := isolateHome(t)
	os.MkdirAll(filepath.Join(home, ".git"), 0o755)
	skills, sys := LoadPrompt(home, config.Config{}, "")
	if len(skills) != 1 || !strings.Contains(sys.Text[:sys.Static], "- [qit-config](") {
		t.Errorf("built-in skill moved out of the static part when cwd contains the cache dir")
	}
}

func TestScratchDirNamedAndCreated(t *testing.T) {
	t.Parallel()
	scratch := filepath.Join(t.TempDir(), "qit-1", "S1")
	if err := os.Mkdir(filepath.Dir(scratch), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, sys := LoadPrompt(t.TempDir(), config.Config{}, scratch); strings.Contains(sys.Text, "Scratch directory:") {
		t.Error("scratch named under a parent other users can read")
	}
	if err := os.Chmod(filepath.Dir(scratch), 0o700); err != nil {
		t.Fatal(err)
	}
	_, sys := LoadPrompt(t.TempDir(), config.Config{}, scratch)
	if !strings.Contains(sys.Text, "Scratch directory: "+scratch+"\n") {
		t.Errorf("scratch dir missing from prompt:\n%s", sys.Text[sys.Static:])
	}
	if st, err := os.Stat(scratch); err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
		t.Errorf("scratch dir not created 0700: %v %v", st, err)
	}
	if _, sys := LoadPrompt(t.TempDir(), config.Config{}, ""); strings.Contains(sys.Text, "Scratch directory:") {
		t.Error("empty scratch still named")
	}
	if !strings.HasSuffix(sys.Text, "</env>\n") || sys.Session < sys.Static || !strings.HasPrefix(sys.Text[sys.Session:], "\n\n<env>") {
		t.Errorf("env is not the session tail: static %d session %d", sys.Static, sys.Session)
	}
	link := filepath.Join(t.TempDir(), "qit-1")
	if err := os.Symlink(filepath.Dir(scratch), link); err != nil {
		t.Fatal(err)
	}
	if got := ensureScratch(filepath.Join(link, "S2")); got != "" {
		t.Errorf("symlinked parent accepted: %s", got)
	}
	if a, b := ScratchDir("A"), ScratchDir("B"); a == b || filepath.Dir(a) != filepath.Dir(b) {
		t.Errorf("ScratchDir: %s %s", a, b)
	}
}

func TestProjectInstructionsFollowAncestorChain(t *testing.T) {
	isolateHome(t)
	repo := t.TempDir()
	os.Mkdir(filepath.Join(repo, ".git"), 0o700)
	sub := filepath.Join(repo, "packages", "worker")
	os.MkdirAll(sub, 0o700)
	for path, text := range map[string]string{
		filepath.Join(repo, "AGENTS.md"):             "root conventions",
		filepath.Join(repo, "packages", "AGENTS.md"): "package conventions",
		filepath.Join(sub, "AGENTS.md"):              "worker conventions",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	roots := ProjectAncestors(sub)
	want := []string{repo, filepath.Join(repo, "packages"), sub}
	if len(roots) != len(want) || !slices.Equal(roots, want) {
		t.Fatalf("roots %v, want %v", roots, want)
	}
	_, sys := LoadPrompt(sub, config.Config{InstructionFile: []string{"AGENTS.md"}}, "")
	static, project := sys.Text[:sys.Static], sys.Text[sys.Static:sys.Session]
	for _, part := range []string{"root conventions", "package conventions", "worker conventions"} {
		if !strings.Contains(project, part) {
			t.Errorf("%q missing from the project prompt: %s", part, project)
		}
		if strings.Contains(static, part) {
			t.Errorf("%q leaked into the static prompt: %s", part, static)
		}
	}
	rootAt := strings.Index(project, "root conventions")
	packageAt := strings.Index(project, "package conventions")
	workerAt := strings.Index(project, "worker conventions")
	if rootAt < 0 || rootAt >= packageAt || packageAt >= workerAt {
		t.Errorf("instructions not outermost first: %s", project)
	}
	// Identical files at different levels are one instruction, not two.
	os.WriteFile(filepath.Join(repo, "packages", "AGENTS.md"), []byte("root conventions"), 0o600)
	_, sys = LoadPrompt(sub, config.Config{InstructionFile: []string{"AGENTS.md"}}, "")
	if got := strings.Count(sys.Text, "# Instructions from "); got != 2 {
		t.Errorf("duplicate content produced %d instructions: %s", got, sys.Text[sys.Static:sys.Session])
	}
}

func TestProjectAncestorsWithoutRepoStaysAtCwd(t *testing.T) {
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "AGENTS.md"), []byte("foreign rules"), 0o600)
	cwd, err := os.MkdirTemp(outside, "cwd")
	if err != nil {
		t.Fatal(err)
	}
	if got := ProjectAncestors(cwd); !slices.Equal(got, []string{cwd}) {
		t.Errorf("ancestors %v", got)
	}
	_, sys := LoadPrompt(cwd, config.Config{InstructionFile: []string{"AGENTS.md"}}, "")
	if strings.Contains(sys.Text, "foreign rules") {
		t.Errorf("instruction above cwd leaked into the prompt: %s", sys.Text[sys.Static:sys.Session])
	}
}

func TestExpandPathsDeduplicates(t *testing.T) {
	repo := t.TempDir()
	sub := filepath.Join(repo, "sub")
	os.Mkdir(filepath.Join(repo, ".git"), 0o700)
	os.Mkdir(sub, 0o700)
	roots := ProjectAncestors(sub)
	abs := filepath.Join(repo, "root.md")
	got := ExpandPaths(roots, []string{"CLAUDE.md", "root.md", abs, abs})
	want := []string{filepath.Join(repo, "CLAUDE.md"), filepath.Join(sub, "CLAUDE.md"), abs, filepath.Join(sub, "root.md")}
	if !slices.Equal(got, want) {
		t.Errorf("paths %v, want %v", got, want)
	}
}

func TestStaticPromptIsDirectoryFree(t *testing.T) {
	isolateHome(t)
	cfg := config.Config{SkillDirs: []string{".claude/skills"}}
	projA, projB := t.TempDir(), t.TempDir()
	_, a := LoadPrompt(projA, cfg, "")
	_, b := LoadPrompt(projB, cfg, "")
	static := a.Text[:a.Static]
	if static != b.Text[:b.Static] || strings.Contains(static, projA) {
		t.Error("static part depends on the directory")
	}
	if !strings.HasPrefix(static, basePrompt) || !strings.Contains(static, skillsIntro) || !strings.Contains(static, "Your only tool is run") {
		t.Errorf("wrong base prompt or skills intro:\n%s", static)
	}
}

func TestNoToolsPromptHasNoSkillsOrScratch(t *testing.T) {
	isolateHome(t)
	proj := t.TempDir()
	skill := filepath.Join(proj, ".claude", "skills", "tidy")
	if err := os.MkdirAll(skill, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: tidy\ndescription: tidy things\n---\nbody"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "AGENTS.md"), []byte("house rules"), 0o600); err != nil {
		t.Fatal(err)
	}
	if skills, _ := LoadPrompt(proj, config.Config{SkillDirs: []string{".claude/skills"}}, ""); len(skills) < 2 {
		t.Fatalf("project skill not found with tools: %+v", skills)
	}
	cfg := config.Config{SkillDirs: []string{".claude/skills"}, InstructionFile: []string{"AGENTS.md"}, NoTools: true}
	scratch := filepath.Join(t.TempDir(), "s", "x")
	skills, p := LoadPrompt(proj, cfg, scratch)
	if len(skills) != 0 || strings.Contains(p.Text, "qit-config") || strings.Contains(p.Text, "tidy") || strings.Contains(p.Text, "Scratch directory") {
		t.Errorf("skills or scratch in a no-tools prompt: %d %q", len(skills), p.Text)
	}
	if p.Text != noToolsPrompt || p.Static != len(p.Text) || p.Session != len(p.Text) {
		t.Errorf("no-tools prompt must be the base prompt alone, one cached part: %q", p.Text)
	}
	if _, err := os.Stat(scratch); err == nil {
		t.Error("scratch dir created without tools")
	}
	cfg.SystemPrompt = "custom"
	if _, p := LoadPrompt(proj, cfg, ""); p.Text != "custom" {
		t.Errorf("-system-prompt-file with -no-tools: %q", p.Text)
	}
}
