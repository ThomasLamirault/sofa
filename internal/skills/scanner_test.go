package skills_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ThomasLamirault/SoFa/internal/skills"
)

func TestScanLibraryHandlesNestedCategoriesSymlinksAndSingleSkillDir(t *testing.T) {
	root := t.TempDir()

	// 1. Nested category layout: root/pm/spec/SKILL.md & root/dev/tdd/SKILL.md
	pmSkillDir := filepath.Join(root, "pm", "spec")
	devSkillDir := filepath.Join(root, "dev", "tdd")
	for _, d := range []string{pmSkillDir, devSkillDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(pmSkillDir, "SKILL.md"), []byte("---\nname: pm-spec\ndescription: Product spec\n---\n"), 0o644)
	_ = os.WriteFile(filepath.Join(devSkillDir, "SKILL.md"), []byte("---\nname: dev-tdd\ndescription: Test-driven dev\n---\n"), 0o644)

	// 2. Symlinked skill directory
	extSkill := filepath.Join(t.TempDir(), "sre-deploy")
	if err := os.MkdirAll(extSkill, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(extSkill, "SKILL.md"), []byte("---\nname: sre-deploy\ndescription: Deploy checks\n---\n"), 0o644)
	if err := os.Symlink(extSkill, filepath.Join(root, "sre-link")); err != nil {
		t.Fatal(err)
	}

	found, err := skills.ScanLibrary(skills.Library{ID: "lib-1", Label: "All", Path: root})
	if err != nil {
		t.Fatalf("ScanLibrary failed: %v", err)
	}
	if len(found) != 3 {
		t.Fatalf("expected 3 skills (nested + symlinked), got %d: %+v", len(found), found)
	}
	names := map[string]bool{}
	for _, s := range found {
		names[s.Name] = true
	}
	for _, want := range []string{"pm-spec", "dev-tdd", "sre-deploy"} {
		if !names[want] {
			t.Fatalf("missing expected skill %q in %+v", want, found)
		}
	}

	// 3. Pointing directly at a single skill directory
	single, err := skills.ScanLibrary(skills.Library{ID: "lib-2", Label: "Single", Path: extSkill})
	if err != nil || len(single) != 1 || single[0].Name != "sre-deploy" {
		t.Fatalf("expected single skill discovery, got %+v (err=%v)", single, err)
	}
}

func TestBuildActiveSkillsPromptEmbedsSkillInstructionsAndHandlesMissingPaths(t *testing.T) {
	grillDir := filepath.Join(t.TempDir(), "grilling")
	if err := os.MkdirAll(grillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillContent := "---\nname: grilling\ndescription: Grill the user relentlessly\n---\n\nInterview the user in rounds before writing design.md.\n"
	if err := os.WriteFile(filepath.Join(grillDir, "SKILL.md"), []byte(skillContent), 0o644); err != nil {
		t.Fatal(err)
	}

	section, names := skills.BuildActiveSkillsPrompt([]string{grillDir, "/nonexistent/custom-skill"})
	if len(names) != 2 || names[0] != "grilling" || names[1] != "custom-skill" {
		t.Fatalf("unexpected skill names: %v", names)
	}
	for _, want := range []string{
		"## Active Skills (MANDATORY)",
		"### Skill: grilling",
		"Interview the user in rounds before writing design.md.",
		"### Skill: custom-skill",
		"--skill /nonexistent/custom-skill",
	} {
		if !strings.Contains(section, want) {
			t.Fatalf("expected %q in active skills prompt:\n%s", want, section)
		}
	}
}
