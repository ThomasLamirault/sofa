package skills

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type LoadedSkill struct {
	Name        string
	Description string
	Path        string
	SkillFile   string
	Content     string
}

type Library struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Path  string `json:"path"`
}

type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	LibraryID   string `json:"library_id"`
}

func ScanLibrary(lib Library) ([]Skill, error) {
	libPath := expandHome(lib.Path)
	info, err := os.Stat(libPath)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, os.ErrInvalid
	}

	var out []Skill
	seen := map[string]struct{}{}
	scanDir(lib.ID, libPath, 0, 3, seen, &out)

	sort.Slice(out, func(i, j int) bool {
		if out[i].Name == out[j].Name {
			return out[i].Path < out[j].Path
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func scanDir(libID, dir string, depth, maxDepth int, seen map[string]struct{}, out *[]Skill) {
	if depth > maxDepth {
		return
	}
	skillFile := filepath.Join(dir, "SKILL.md")
	if st, err := os.Stat(skillFile); err == nil && !st.IsDir() {
		if _, dup := seen[dir]; !dup {
			seen[dir] = struct{}{}
			name, desc := parseFrontmatter(skillFile)
			if name == "" {
				name = filepath.Base(dir)
			}
			*out = append(*out, Skill{
				Name:        name,
				Description: desc,
				Path:        dir,
				LibraryID:   libID,
			})
		}
		return
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") || entry.Name() == "node_modules" {
			continue
		}
		child := filepath.Join(dir, entry.Name())
		// Use os.Stat so symlinked skill directories are followed properly.
		st, err := os.Stat(child)
		if err != nil || !st.IsDir() {
			continue
		}
		scanDir(libID, child, depth+1, maxDepth, seen, out)
	}
}

func parseFrontmatter(path string) (name, description string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	if !scanner.Scan() || strings.TrimSpace(scanner.Text()) != "---" {
		return "", ""
	}
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "---" {
			break
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		switch key {
		case "name":
			name = val
		case "description":
			description = val
		}
	}
	return name, description
}

func expandHome(p string) string {
	p = strings.TrimSpace(p)
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// LoadSkill resolves a skill directory or SKILL.md path and parses its frontmatter and markdown body.
func LoadSkill(rawPath string) LoadedSkill {
	expanded := expandHome(rawPath)
	out := LoadedSkill{
		Path: expanded,
	}
	if expanded == "" {
		return out
	}

	var skillFile string
	if st, err := os.Stat(expanded); err == nil {
		if st.IsDir() {
			candidate := filepath.Join(expanded, "SKILL.md")
			if cst, cErr := os.Stat(candidate); cErr == nil && !cst.IsDir() {
				skillFile = candidate
			}
		} else {
			skillFile = expanded
		}
	}

	if skillFile != "" {
		out.SkillFile = skillFile
		out.Name, out.Description, out.Content = parseSkillFile(skillFile)
	}
	if out.Name == "" {
		base := filepath.Base(expanded)
		if strings.EqualFold(base, "SKILL.md") {
			base = filepath.Base(filepath.Dir(expanded))
		}
		out.Name = strings.TrimSuffix(base, filepath.Ext(base))
	}
	return out
}

func parseSkillFile(path string) (name, description, body string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", "", ""
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		endIdx := -1
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				endIdx = i
				break
			}
			key, val, ok := strings.Cut(lines[i], ":")
			if !ok {
				continue
			}
			key = strings.TrimSpace(key)
			val = strings.Trim(strings.TrimSpace(val), `"'`)
			switch key {
			case "name":
				name = val
			case "description":
				description = val
			}
		}
		if endIdx >= 0 {
			body = strings.TrimSpace(strings.Join(lines[endIdx+1:], "\n"))
			return name, description, body
		}
	}
	return name, description, strings.TrimSpace(text)
}

const maxEmbeddedSkillBytes = 24 * 1024

// BuildActiveSkillsPrompt builds a mandatory system-prompt section embedding the instructions
// of every selected skill on an Agent Profile so the agent actively executes them instead of
// treating --skill flags as optional catalog entries.
func BuildActiveSkillsPrompt(skillPaths []string) (string, []string) {
	if len(skillPaths) == 0 {
		return "", nil
	}

	var loaded []LoadedSkill
	var names []string
	seen := make(map[string]struct{}, len(skillPaths))
	for _, raw := range skillPaths {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		sk := LoadSkill(raw)
		if sk.Name == "" {
			continue
		}
		key := sk.Path
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		loaded = append(loaded, sk)
		names = append(names, sk.Name)
	}
	if len(loaded) == 0 {
		return "", nil
	}

	var b strings.Builder
	b.WriteString("## Active Skills (MANDATORY)\n")
	b.WriteString("The following Skill(s) are explicitly selected on this Agent Profile. ")
	b.WriteString("You MUST actively apply and follow them from the very first turn — do NOT treat them as optional or wait for a trigger phrase.\n")
	b.WriteString("If an active Skill defines an interactive workflow (for example, grilling/interviewing the user in rounds to resolve design decisions), ")
	b.WriteString("follow that workflow with the user first and wait for their answers before writing final stage deliverables.\n")

	for _, sk := range loaded {
		fmt.Fprintf(&b, "\n### Skill: %s\n", sk.Name)
		if sk.SkillFile != "" {
			fmt.Fprintf(&b, "Source: %s\n", sk.SkillFile)
		} else if sk.Path != "" {
			fmt.Fprintf(&b, "Source: %s\n", sk.Path)
		}
		if sk.Content != "" {
			content := sk.Content
			if len(content) > maxEmbeddedSkillBytes {
				content = content[:maxEmbeddedSkillBytes] + fmt.Sprintf("\n\n[Truncated — read full instructions at %s]", sk.SkillFile)
			}
			b.WriteString("\n")
			b.WriteString(content)
			b.WriteString("\n")
		} else {
			fmt.Fprintf(&b, "\nRead and follow the instructions of skill %q (loaded via --skill %s) before proceeding.\n", sk.Name, sk.Path)
		}
	}

	return strings.TrimSpace(b.String()), names
}
