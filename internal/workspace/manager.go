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
	return &Manager{dataDir: ExpandHome(dataDir)}
}

func (m *Manager) DataDir() string {
	return m.dataDir
}

func ExpandHome(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func IsRemoteURL(src string) bool {
	s := strings.TrimSpace(src)
	if strings.HasPrefix(s, "http://") ||
		strings.HasPrefix(s, "https://") ||
		strings.HasPrefix(s, "ssh://") ||
		strings.HasPrefix(s, "git://") ||
		strings.HasPrefix(s, "file://") ||
		strings.HasPrefix(s, "git@") {
		return true
	}
	if strings.HasPrefix(s, "github.com/") || strings.HasPrefix(s, "gitlab.com/") {
		return true
	}
	return false
}

func normalizeRemoteURL(src string) string {
	s := strings.TrimSpace(src)
	if strings.HasPrefix(s, "github.com/") || strings.HasPrefix(s, "gitlab.com/") {
		return "https://" + s
	}
	return s
}

func repoDirNameFromURL(raw string) string {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	s = strings.TrimSuffix(s, ".git")
	if idx := strings.LastIndexAny(s, "/:"); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}
	slug := nonAlnum.ReplaceAllString(strings.ToLower(s), "-")
	slug = strings.Trim(slug, "-")
	if slug == "" {
		return "repository"
	}
	return slug
}

func (m *Manager) Prepare(ctx context.Context, ticketID, title, repoSource string, extraEnv []string) (Workspace, error) {
	return m.PrepareWithRoot(ctx, ticketID, title, repoSource, "", extraEnv)
}

func (m *Manager) PrepareWithRoot(ctx context.Context, ticketID, title, repoSource, repositoriesRoot string, extraEnv []string) (Workspace, error) {
	ticketDir := filepath.Join(m.dataDir, "tickets", ticketID)
	repoDir := filepath.Join(ticketDir, "repo")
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

	var baseRepoDir string
	if IsRemoteURL(repoSource) {
		remoteURL := normalizeRemoteURL(repoSource)
		root := ExpandHome(repositoriesRoot)
		if root == "" {
			root = filepath.Join(m.dataDir, "repositories")
		}
		if err := os.MkdirAll(root, 0o755); err != nil {
			return Workspace{}, fmt.Errorf("create repositories root %q: %w", root, err)
		}
		baseRepoDir = filepath.Join(root, repoDirNameFromURL(remoteURL))
		if _, err := os.Stat(filepath.Join(baseRepoDir, ".git")); err != nil {
			if err := runGitCmd(ctx, root, extraEnv, "clone", remoteURL, baseRepoDir); err != nil {
				return Workspace{}, fmt.Errorf("clone remote repository %q into %q: %w", remoteURL, baseRepoDir, err)
			}
		} else {
			_ = runGitCmd(ctx, baseRepoDir, extraEnv, "fetch", "--all", "--prune")
		}
	} else {
		baseRepoDir = ExpandHome(repoSource)
		abs, err := filepath.Abs(baseRepoDir)
		if err == nil {
			baseRepoDir = abs
		}
		if _, err := os.Stat(baseRepoDir); err != nil {
			return Workspace{}, fmt.Errorf("local repository %q does not exist: %w", baseRepoDir, err)
		}
	}

	if err := os.MkdirAll(ticketDir, 0o755); err != nil {
		return Workspace{}, fmt.Errorf("create ticket dir: %w", err)
	}

	// Prefer git worktree add so local repo's remotes (origin -> GitHub) are preserved
	// and disk/clone overhead is near-zero; fallback to git clone if worktree fails (e.g. unborn HEAD).
	worktreeErr := runGitCmd(ctx, baseRepoDir, extraEnv, "worktree", "add", "-b", branch, repoDir)
	if worktreeErr != nil {
		worktreeErr = runGitCmd(ctx, baseRepoDir, extraEnv, "worktree", "add", repoDir, branch)
	}
	if worktreeErr == nil {
		_ = os.WriteFile(filepath.Join(ticketDir, "base-repo.txt"), []byte(baseRepoDir), 0o644)
	} else {
		if err := runGitCmd(ctx, ticketDir, extraEnv, "clone", baseRepoDir, repoDir); err != nil {
			return Workspace{}, fmt.Errorf("prepare workspace from %q: %w (worktree error: %v)", baseRepoDir, err, worktreeErr)
		}
		if err := runGitCmd(ctx, repoDir, extraEnv, "checkout", "-b", branch); err != nil {
			if err2 := runGitCmd(ctx, repoDir, extraEnv, "checkout", branch); err2 != nil {
				return Workspace{}, fmt.Errorf("checkout branch %q: %w", branch, err)
			}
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
	return m.CleanupWorkspaceWithOptions(ticketID, "", false)
}

func (m *Manager) CleanupWorkspaceWithOptions(ticketID, branchName string, deleteBranch bool) error {
	ticketDir := filepath.Join(m.dataDir, "tickets", ticketID)
	repoDir := filepath.Join(ticketDir, "repo")
	baseFile := filepath.Join(ticketDir, "base-repo.txt")

	var baseRepoDir string
	if raw, err := os.ReadFile(baseFile); err == nil {
		baseRepoDir = strings.TrimSpace(string(raw))
		if baseRepoDir != "" {
			_ = runGitCmd(context.Background(), baseRepoDir, nil, "worktree", "remove", "--force", repoDir)
			_ = runGitCmd(context.Background(), baseRepoDir, nil, "worktree", "prune")
		}
		_ = os.Remove(baseFile)
	}
	if err := os.RemoveAll(repoDir); err != nil {
		return fmt.Errorf("remove workspace %s: %w", repoDir, err)
	}
	if deleteBranch && baseRepoDir != "" && strings.TrimSpace(branchName) != "" {
		_ = m.DeleteLocalBranch(baseRepoDir, branchName)
	}
	return nil
}

func (m *Manager) DeleteLocalBranch(repoDir, branchName string) error {
	branch := strings.TrimSpace(branchName)
	if repoDir == "" || branch == "" || branch == "main" || branch == "master" {
		return fmt.Errorf("refusing to delete protected or empty branch %q", branch)
	}
	expanded := ExpandHome(repoDir)
	return runGitCmd(context.Background(), expanded, nil, "branch", "-D", branch)
}

func (m *Manager) RemoveOrphanWorktree(repoDir, worktreePath string) error {
	wt := strings.TrimSpace(worktreePath)
	if wt == "" {
		return fmt.Errorf("empty worktree path")
	}
	if repoDir != "" {
		expanded := ExpandHome(repoDir)
		_ = runGitCmd(context.Background(), expanded, nil, "worktree", "remove", "--force", wt)
		_ = runGitCmd(context.Background(), expanded, nil, "worktree", "prune")
	}
	if err := os.RemoveAll(wt); err != nil {
		return fmt.Errorf("remove worktree %s: %w", wt, err)
	}
	return nil
}

func (m *Manager) ManagerRunDir(runID string) (string, error) {
	dir := filepath.Join(m.dataDir, "manager", "runs", runID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create manager run dir: %w", err)
	}
	return dir, nil
}

func (m *Manager) ManagerSessionsDir() string {
	return filepath.Join(m.dataDir, "manager", "sessions")
}

func (m *Manager) RemoveManagerRunDir(runID string) {
	if strings.TrimSpace(runID) == "" {
		return
	}
	_ = os.RemoveAll(filepath.Join(m.dataDir, "manager", "runs", runID))
}

func (m *Manager) ResolveLocalRepoDir(repo, reposRoot string) string {
	trimmed := strings.TrimSpace(repo)
	if trimmed == "" {
		return ""
	}
	if IsRemoteURL(trimmed) {
		baseRoot := strings.TrimSpace(reposRoot)
		if baseRoot == "" {
			baseRoot = filepath.Join(m.dataDir, "repositories")
		}
		dir := filepath.Join(ExpandHome(baseRoot), repoDirNameFromURL(trimmed))
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir
		}
		return ""
	}
	dir := ExpandHome(trimmed)
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		return dir
	}
	return ""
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
