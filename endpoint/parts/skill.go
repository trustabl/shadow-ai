package parts

import "strings"

// Skill is the declared shape of one SKILL.md. The body is never kept.
type Skill struct {
	Name     string
	Tools    []string
	ShellAny bool
	Hooks    []Hook
}

// SkillForm is what a client makes of the head of a skill. The zero value is
// Claude Code's.
type SkillForm struct {
	NoTools bool // the head lets no tool run without asking
	NoHooks bool // the head brings no hooks
	// AnyShell reports whether an entry lets every shell command run. Nil is
	// Claude Code's rule.
	AnyShell func(entry string) bool
}

// ReadSkill reads a skill's frontmatter. The name is the frontmatter "name",
// else fallback. A file with no frontmatter is a valid skill named fallback.
// When the frontmatter is refused by the YAML reader, the top-level lines for
// name, allowed-tools and model are used, and hooks are not read. On error
// the result is Skill{Name: fallback}.
func ReadSkill(data []byte, fallback string, program ProgramFunc) (Skill, error) {
	return SkillForm{}.Read(data, fallback, program)
}

// Read is ReadSkill for a client with a form of its own.
func (f SkillForm) Read(data []byte, fallback string, program ProgramFunc) (Skill, error) {
	m, present, err := readFrontmatter(data, "name", "allowed-tools", "tools", "model")
	if err != nil {
		return Skill{Name: fallback}, err
	}
	s := Skill{Name: fallback}
	if !present {
		return s, nil
	}
	if n := strings.TrimSpace(str(m["name"])); n != "" {
		s.Name = n
	}
	if !f.NoTools {
		anyShell := f.AnyShell
		if anyShell == nil {
			anyShell = isShellAny
		}
		s.Tools, s.ShellAny = splitTools(m["allowed-tools"], anyShell)
	}
	if !f.NoHooks {
		s.Hooks = ReadHooks(m["hooks"], program)
	}
	return s, nil
}

// Subagent is the declared shape of one subagent file. The body is never kept.
type Subagent struct {
	Name  string
	Tools []string
	Model string
}

// ReadSubagent reads a subagent's frontmatter, with the same fallbacks as
// ReadSkill. On error the result is Subagent{Name: fallback}.
func ReadSubagent(data []byte, fallback string) (Subagent, error) {
	m, present, err := readFrontmatter(data, "name", "allowed-tools", "tools", "model")
	if err != nil {
		return Subagent{Name: fallback}, err
	}
	s := Subagent{Name: fallback}
	if !present {
		return s, nil
	}
	if n := strings.TrimSpace(str(m["name"])); n != "" {
		s.Name = n
	}
	s.Tools, _ = splitTools(m["tools"], isShellAny)
	s.Model = strings.TrimSpace(str(m["model"]))
	return s, nil
}
