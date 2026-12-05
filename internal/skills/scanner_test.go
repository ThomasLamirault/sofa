package skills_test

import (
	"os"
	"path/filepath"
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
