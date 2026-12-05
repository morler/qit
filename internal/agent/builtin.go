package agent

import (
	_ "embed"
	"strings"

	"github.com/paul-nameless/qit/internal/config"
	"github.com/paul-nameless/qit/internal/tools"
)

//go:embed builtin/qit-config/SKILL.md
var configSkill []byte

const (
	configSkillPath  = tools.EmbeddedPrefix + "skills/qit-config/SKILL.md"
	configSchemaPath = tools.EmbeddedPrefix + "skills/qit-config/schema.json"
)

func init() {
	tools.Embed(configSkillPath, configSkill)
	tools.Embed(configSchemaPath, config.Schema)
}

func BuiltinSkills() []Skill {
	meta, _ := ParseFrontmatter(string(configSkill))
	return []Skill{{Name: meta.Name, Description: strings.TrimSpace(meta.Description), Path: configSkillPath, Builtin: true}}
}
