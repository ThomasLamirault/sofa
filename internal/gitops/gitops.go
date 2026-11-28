package gitops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

type SyncSpec struct {
	RepoDir       string
	Branch        string
	BaseBranch    string
	RepositoryURL string
	CommitMessage string
	PRTitle       string
	PRBody        string
	GitHubToken   string
	GitHubAPIBase string
}

type SyncResult struct {
	Committed bool
	Pushed    bool
	PRURL     string
}

// CommitPushAndEnsureDraftPR commits local changes on the ticket branch, pushes to origin
// when a remote exists, and creates/reuses a GitHub Draft PR if a GitHubToken is supplied.
// It never merges pull requests automatically.
func CommitPushAndEnsureDraftPR(ctx context.Context, spec SyncSpec) (SyncResult, error) {
	var res SyncResult
	if spec.RepoDir == "" || spec.Branch == "" {
		return res, fmt.Errorf("repo dir and branch are required")
	}
	if spec.BaseBranch == "" {
		spec.BaseBranch = "main"
	}

	// 1. Stage and commit if there are dirty changes
	statusOut, err := gitRun(ctx, spec.RepoDir, "status", "--porcelain")
	if err != nil {
		return res, fmt.Errorf("git status: %w", err)
	}
	if strings.TrimSpace(statusOut) != "" {
		if _, err := gitRun(ctx, spec.RepoDir, "add", "-A"); err != nil {
			return res, fmt.Errorf("git add: %w", err)
		}
		msg := strings.TrimSpace(spec.CommitMessage)
		if msg == "" {
			msg = "chore: sofa stage update"
		}
		if _, err := gitRun(ctx, spec.RepoDir, "commit", "-m", msg); err != nil {
			return res, fmt.Errorf("git commit: %w", err)
		}
		res.Committed = true
	}

	// 2. Push only when a remote named origin exists and GitHubToken or local remote is configured
	if spec.GitHubToken == "" {
		return res, nil
	}

	if _, err := gitRun(ctx, spec.RepoDir, "push", "-u", "origin", spec.Branch); err != nil {
		return res, fmt.Errorf("git push: %w", err)
	}
	res.Pushed = true

	// 3. Create or reuse a GitHub Draft PR (never merge)
	owner, repo, ok := parseGitHubOwnerRepo(spec.RepositoryURL)
	if !ok {
		return res, nil
	}
	apiBase := strings.TrimRight(spec.GitHubAPIBase, "/")
	if apiBase == "" {
		apiBase = "https://api.github.com"
	}

	prURL, err := ensureDraftPR(ctx, apiBase, spec.GitHubToken, owner, repo, spec.Branch, spec.BaseBranch, spec.PRTitle, spec.PRBody)
	if err != nil {
		return res, err
	}
	res.PRURL = prURL
	return res, nil
}

func ensureDraftPR(ctx context.Context, apiBase, token, owner, repo, head, base, title, body string) (string, error) {
	client := &http.Client{Timeout: 10 * time.Second}

	// Check for an existing open PR for this branch first (idempotency)
	listURL := fmt.Sprintf("%s/repos/%s/%s/pulls?head=%s:%s&state=open",
		apiBase, url.PathEscape(owner), url.PathEscape(repo), url.QueryEscape(owner), url.QueryEscape(head))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("list github pulls: %w", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		var existing []struct {
			HTMLURL string `json:"html_url"`
		}
		if err := json.Unmarshal(raw, &existing); err == nil && len(existing) > 0 && existing[0].HTMLURL != "" {
			return existing[0].HTMLURL, nil
		}
	}

	// Create Draft PR (draft: true — never auto-merged)
	if strings.TrimSpace(title) == "" {
		title = head
	}
	payload, _ := json.Marshal(map[string]any{
		"title": title,
		"body":  body,
		"head":  head,
		"base":  base,
		"draft": true,
	})
	createURL := fmt.Sprintf("%s/repos/%s/%s/pulls", apiBase, url.PathEscape(owner), url.PathEscape(repo))
	req, err = http.NewRequestWithContext(ctx, http.MethodPost, createURL, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")

	resp, err = client.Do(req)
	if err != nil {
		return "", fmt.Errorf("create draft pr: %w", err)
	}
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("create draft pr HTTP %d: %s", resp.StatusCode, raw)
	}
	var created struct {
		HTMLURL string `json:"html_url"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		return "", err
	}
	return created.HTMLURL, nil
}

func parseGitHubOwnerRepo(repoURL string) (owner, repo string, ok bool) {
	u := strings.TrimSpace(repoURL)
	u = strings.TrimSuffix(u, ".git")
	u = strings.TrimPrefix(u, "https://github.com/")
	u = strings.TrimPrefix(u, "http://github.com/")
	u = strings.TrimPrefix(u, "git@github.com:")
	u = strings.TrimPrefix(u, "github.com/")
	parts := strings.Split(strings.Trim(u, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func gitRun(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=SoFa",
		"GIT_AUTHOR_EMAIL=sofa@local",
		"GIT_COMMITTER_NAME=SoFa",
		"GIT_COMMITTER_EMAIL=sofa@local",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}
