package workspace

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

type Workspace struct {
	TicketID string
	RepoDir  string
	Branch   string
}

type Manager struct {
	dataDir string
}

func NewManager(dataDir string) *Manager {
	if strings.TrimSpace(dataDir) == "" {
		home, _ := os.UserHomeDir()
		dataDir = filepath.Join(home, ".sofa")
	}
	return &Manager{dataDir: dataDir}
}

func (m *Manager) DataDir() string {
	return m.dataDir
}

func (m *Manager) Prepare(ctx context.Context, ticketID, title, repoSource string, extraEnv []string) (Workspace, error) {
	repoDir := filepath.Join(m.dataDir, "tickets", ticketID, "repo")
	branch := BranchName(ticketID, title)

	repoSource = strings.TrimSpace(repoSource)
	if repoSource == "" {
		if err := os.MkdirAll(repoDir, 0o755); err != nil {
			return Workspace{}, fmt.Errorf("create empty workspace dir: %w", err)
		}
		return Workspace{TicketID: ticketID, RepoDir: repoDir, Branch: branch}, nil
	}

	// Reuse existing isolated workspace if already prepared (across stages or reopen from Done).
	if _, err := os.Stat(filepath.Join(repoDir, ".git")); err == nil {
		return Workspace{TicketID: ticketID, RepoDir: repoDir, Branch: branch}, nil
	}

	if err := os.MkdirAll(filepath.Dir(repoDir), 0o755); err != nil {
		return Workspace{}, fmt.Errorf("create ticket dir: %w", err)
	}

	if err := runGitCmd(ctx, filepath.Dir(repoDir), extraEnv, "clone", repoSource, repoDir); err != nil {
		return Workspace{}, fmt.Errorf("clone repository %q: %w", repoSource, err)
	}

	// Create dedicated ticket branch (or checkout if it already exists on remote).
	if err := runGitCmd(ctx, repoDir, extraEnv, "checkout", "-b", branch); err != nil {
		if err2 := runGitCmd(ctx, repoDir, extraEnv, "checkout", branch); err2 != nil {
			return Workspace{}, fmt.Errorf("checkout branch %q: %w", branch, err)
		}
	}

	return Workspace{
		TicketID: ticketID,
		RepoDir:  repoDir,
		Branch:   branch,
	}, nil
}

func (m *Manager) RunArtifactDir(ticketID, runID string) (string, error) {
	dir := filepath.Join(m.dataDir, "tickets", ticketID, "runs", runID, "artifacts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create artifact dir: %w", err)
	}
	return dir, nil
}

func (m *Manager) SessionsDir(ticketID string) string {
	return filepath.Join(m.dataDir, "tickets", ticketID, "sessions")
}

func (m *Manager) CleanupWorkspace(ticketID string) error {
	repoDir := filepath.Join(m.dataDir, "tickets", ticketID, "repo")
	if err := os.RemoveAll(repoDir); err != nil {
		return fmt.Errorf("remove workspace %s: %w", repoDir, err)
	}
	return nil
}

func BranchName(ticketID, title string) string {
	idPart := strings.ToLower(strings.TrimSpace(ticketID))
	if len(idPart) > 12 {
		idPart = idPart[:12]
	}
	slug := nonAlnum.ReplaceAllString(strings.ToLower(strings.TrimSpace(title)), "-")
	slug = strings.Trim(slug, "-")
	if len(slug) > 36 {
		slug = strings.TrimRight(slug[:36], "-")
	}
	if slug == "" {
		return "sofa/" + idPart
	}
	return fmt.Sprintf("sofa/%s-%s", idPart, slug)
}

func runGitCmd(ctx context.Context, dir string, extraEnv []string, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), extraEnv...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
