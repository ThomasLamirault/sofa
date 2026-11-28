package workspace_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ThomasLamirault/SoFa/internal/workspace"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=SoFa Test",
		"GIT_AUTHOR_EMAIL=test@sofa.local",
		"GIT_COMMITTER_NAME=SoFa Test",
		"GIT_COMMITTER_EMAIL=test@sofa.local",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestWorkspaceIsolationReuseCleanRepoAndArchiveCleanup(t *testing.T) {
	// Create a real local Git repository
	originRepo := t.TempDir()
	runGit(t, originRepo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(originRepo, "README.md"), []byte("# Demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, originRepo, "add", "README.md")
	runGit(t, originRepo, "commit", "-m", "initial commit")

	mgr := workspace.NewManager(t.TempDir())
	ctx := context.Background()

	// Prepare isolated workspaces for two different tickets targeting the same Repository
	ws1, err := mgr.Prepare(ctx, "ticket-1", "Add OAuth Login", originRepo, nil)
	if err != nil {
		t.Fatalf("Prepare ticket-1: %v", err)
	}
	ws2, err := mgr.Prepare(ctx, "ticket-2", "Fix Billing", originRepo, nil)
	if err != nil {
		t.Fatalf("Prepare ticket-2: %v", err)
	}

	if ws1.RepoDir == ws2.RepoDir {
		t.Fatalf("expected isolated directories, got same %s", ws1.RepoDir)
	}
	if ws1.Branch != "sofa/ticket-1-add-oauth-login" {
		t.Fatalf("unexpected branch for ticket-1: %q", ws1.Branch)
	}
	if got := runGit(t, ws1.RepoDir, "rev-parse", "--abbrev-ref", "HEAD"); got != ws1.Branch {
		t.Fatalf("expected HEAD on %q, got %q", ws1.Branch, got)
	}

	// Modify and commit on ticket-1 workspace; verify ticket-2 stays isolated
	if err := os.WriteFile(filepath.Join(ws1.RepoDir, "auth.go"), []byte("package auth\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, ws1.RepoDir, "add", "auth.go")
	runGit(t, ws1.RepoDir, "commit", "-m", "add auth")

	if _, err := os.Stat(filepath.Join(ws2.RepoDir, "auth.go")); !os.IsNotExist(err) {
		t.Fatalf("ticket-1 changes leaked into ticket-2 workspace")
	}

	// Re-preparing ticket-1 (e.g. moving Design -> Implement or reopening from Done) reuses existing workspace
	ws1Again, err := mgr.Prepare(ctx, "ticket-1", "Add OAuth Login", originRepo, nil)
	if err != nil {
		t.Fatalf("re-Prepare ticket-1: %v", err)
	}
	if ws1Again.RepoDir != ws1.RepoDir {
		t.Fatalf("expected reused repo dir %s, got %s", ws1.RepoDir, ws1Again.RepoDir)
	}
	if _, err := os.Stat(filepath.Join(ws1Again.RepoDir, "auth.go")); err != nil {
		t.Fatalf("expected prior commit file auth.go to still exist on reused workspace: %v", err)
	}

	// Artifacts live outside the target Git repo -> git status stays completely clean
	artDir, err := mgr.RunArtifactDir("ticket-1", "run-1")
	if err != nil {
		t.Fatalf("RunArtifactDir: %v", err)
	}
	designPath := filepath.Join(artDir, "design.md")
	if err := os.WriteFile(designPath, []byte("# Design Spec\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if status := runGit(t, ws1.RepoDir, "status", "--porcelain"); status != "" {
		t.Fatalf("expected clean target repo status, got:\n%s", status)
	}

	// Archiving cleans up local Git workspace while preserving Artifacts
	if err := mgr.CleanupWorkspace("ticket-1"); err != nil {
		t.Fatalf("CleanupWorkspace: %v", err)
	}
	if _, err := os.Stat(ws1.RepoDir); !os.IsNotExist(err) {
		t.Fatalf("expected workspace repo dir to be removed after cleanup")
	}
	if data, err := os.ReadFile(designPath); err != nil || string(data) != "# Design Spec\n" {
		t.Fatalf("expected artifact design.md to survive workspace cleanup, err=%v data=%q", err, string(data))
	}
}

func TestWorkspaceExpandsTildeForLocalRepoAndClonesRemoteIntoRepositoriesRoot(t *testing.T) {
	// 1. Test tilde expansion using fake HOME containing a local git repo
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)

	localRepo := filepath.Join(fakeHome, "Workspaces", "my-app")
	if err := os.MkdirAll(localRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, localRepo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(localRepo, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, localRepo, "add", "main.go")
	runGit(t, localRepo, "commit", "-m", "init")
	runGit(t, localRepo, "remote", "add", "origin", "https://github.com/ThomasLamirault/my-app.git")

	reposRoot := filepath.Join(fakeHome, "ClonedRepos")
	mgr := workspace.NewManager(t.TempDir())
	ctx := context.Background()

	wsLocal, err := mgr.PrepareWithRoot(ctx, "t-tilde", "Local tilde", "~/Workspaces/my-app", reposRoot, nil)
	if err != nil {
		t.Fatalf("PrepareWithRoot with ~/ path failed: %v", err)
	}
	if got := runGit(t, wsLocal.RepoDir, "remote", "get-url", "origin"); got != "https://github.com/ThomasLamirault/my-app.git" {
		t.Fatalf("expected local worktree to preserve GitHub origin remote, got %q", got)
	}
	if err := mgr.CleanupWorkspace("t-tilde"); err != nil {
		t.Fatalf("CleanupWorkspace local worktree: %v", err)
	}

	// 2. Test remote URL (file://...) -> cloned into repositoriesRoot/<name>, then isolated worktree per ticket
	remoteBare := filepath.Join(t.TempDir(), "remote-demo.git")
	if err := os.MkdirAll(remoteBare, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, remoteBare, "init", "--bare", "-b", "main")
	seed := t.TempDir()
	runGit(t, seed, "clone", remoteBare, ".")
	_ = os.WriteFile(filepath.Join(seed, "README.md"), []byte("# Remote\n"), 0o644)
	runGit(t, seed, "add", "README.md")
	runGit(t, seed, "commit", "-m", "seed")
	runGit(t, seed, "push", "-u", "origin", "main")

	remoteURL := "file://" + remoteBare
	wsRemote, err := mgr.PrepareWithRoot(ctx, "t-remote", "Clone remote", remoteURL, "~/ClonedRepos", nil)
	if err != nil {
		t.Fatalf("PrepareWithRoot with remote URL failed: %v", err)
	}

	expectedBaseClone := filepath.Join(reposRoot, "remote-demo")
	if _, err := os.Stat(filepath.Join(expectedBaseClone, ".git")); err != nil {
		t.Fatalf("expected remote repository to be cloned into %s: %v", expectedBaseClone, err)
	}
	if got := runGit(t, wsRemote.RepoDir, "rev-parse", "--abbrev-ref", "HEAD"); got != wsRemote.Branch {
		t.Fatalf("expected remote worktree on branch %q, got %q", wsRemote.Branch, got)
	}
}
