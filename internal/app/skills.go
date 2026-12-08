package app

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/paul-nameless/qit/internal/agent"
	"github.com/paul-nameless/qit/internal/llm"
)

const skillOpen = "<skill name="

var skillRef = regexp.MustCompile(`\$([a-zA-Z0-9_-]+)`)

func splitInvocation(text string) (name, args string) {
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		return text[:i], strings.TrimSpace(text[i:])
	}
	return text, ""
}

func findSkill(skills []agent.Skill, name string) *agent.Skill {
	for i := range skills {
		if skills[i].Name == name {
			return &skills[i]
		}
	}
	return nil
}

func renderSkill(s agent.Skill, args string) (string, error) {
	body, err := readBody(s.Path)
	if err != nil {
		return "", fmt.Errorf("skill %s: %w", s.Name, err)
	}
	return fmt.Sprintf(skillOpen+"%q>\nBase directory for this skill: %s\n\n%s\n</skill>", s.Name, filepath.Dir(s.Path), expandArgs(body, args, false)), nil
}

func skillBlocks(input string, skills []agent.Skill) ([]llm.Block, error) {
	if len(skills) == 0 {
		return nil, nil
	}
	var blocks []llm.Block
	seen := map[string]bool{}
	appendSkill := func(s *agent.Skill, args string) error {
		if s == nil || seen[s.Name] {
			return nil
		}
		body, err := renderSkill(*s, args)
		if err != nil {
			return err
		}
		seen[s.Name] = true
		blocks = append(blocks, llm.Block{Type: llm.BlockText, Text: body})
		return nil
	}
	if rest, ok := strings.CutPrefix(strings.TrimSpace(input), "/"); ok {
		name, args := splitInvocation(rest)
		if !strings.Contains(name, "/") && findCommand(name) == nil {
			if err := appendSkill(findSkill(skills, name), args); err != nil {
				return nil, err
			}
		}
	}
	for _, match := range skillRef.FindAllStringSubmatch(input, -1) {
		if err := appendSkill(findSkill(skills, match[1]), ""); err != nil {
			return nil, err
		}
	}
	return blocks, nil
}
