package skills

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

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
