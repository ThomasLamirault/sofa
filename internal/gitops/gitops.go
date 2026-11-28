package gitops

import (
	"bytes"
	"context"
	"encoding/base64"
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
	RepositoryDir string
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

type draftPRParams struct {
	apiBase string
	token   string
	owner   string
	name    string
	head    string
	base    string
	title   string
	body    string
}

// GitHubAuthEnv returns temporary git config env vars authenticating HTTPS github.com
// operations without persisting the secret token in .git/config or process argv.
func GitHubAuthEnv(token string) []string {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil
	}
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	return []string{
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=http.https://github.com/.extraheader",
		"GIT_CONFIG_VALUE_0=AUTHORIZATION: basic " + basic,
	}
}

// CommitPushAndEnsureDraftPR commits local changes on the ticket branch, pushes to origin
// using temporary GitHub token auth when configured, and creates/reuses a GitHub Draft PR.
// It never merges pull requests automatically.
func CommitPushAndEnsureDraftPR(ctx context.Context, spec SyncSpec) (SyncResult, error) {
	var res SyncResult
	if spec.RepositoryDir == "" || spec.Branch == "" {
		return res, fmt.Errorf("repository dir and branch are required")
	}
	if spec.BaseBranch == "" {
		spec.BaseBranch = "main"
	}

	statusOut, err := gitRun(ctx, spec.RepositoryDir, nil, "status", "--porcelain")
	if err != nil {
		return res, fmt.Errorf("git status: %w", err)
	}
	if strings.TrimSpace(statusOut) != "" {
		if _, err := gitRun(ctx, spec.RepositoryDir, nil, "add", "-A"); err != nil {
			return res, fmt.Errorf("git add: %w", err)
		}
		msg := strings.TrimSpace(spec.CommitMessage)
		if msg == "" {
			msg = "chore: sofa stage update"
		}
		if _, err := gitRun(ctx, spec.RepositoryDir, nil, "commit", "-m", msg); err != nil {
			return res, fmt.Errorf("git commit: %w", err)
		}
		res.Committed = true
	}

	if spec.GitHubToken == "" {
		return res, nil
	}

	authEnv := GitHubAuthEnv(spec.GitHubToken)
	if _, err := gitRun(ctx, spec.RepositoryDir, authEnv, "push", "-u", "origin", spec.Branch); err != nil {
		return res, fmt.Errorf("git push: %w", err)
	}
	res.Pushed = true

	owner, name, ok := parseGitHubRepository(spec.RepositoryURL)
	if !ok {
		return res, nil
	}
	apiBase := strings.TrimRight(spec.GitHubAPIBase, "/")
	if apiBase == "" {
		apiBase = "https://api.github.com"
	}

	prURL, err := ensureDraftPR(ctx, draftPRParams{
		apiBase: apiBase,
		token:   spec.GitHubToken,
		owner:   owner,
		name:    name,
		head:    spec.Branch,
		base:    spec.BaseBranch,
		title:   spec.PRTitle,
		body:    spec.PRBody,
	})
	if err != nil {
		return res, err
	}
	res.PRURL = prURL
	return res, nil
}

func ensureDraftPR(ctx context.Context, p draftPRParams) (string, error) {
	client := &http.Client{Timeout: 10 * time.Second}

	listURL := fmt.Sprintf("%s/repos/%s/%s/pulls?head=%s:%s&state=open",
		p.apiBase, url.PathEscape(p.owner), url.PathEscape(p.name), url.QueryEscape(p.owner), url.QueryEscape(p.head))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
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

	title := strings.TrimSpace(p.title)
	if title == "" {
		title = p.head
	}
	payload, _ := json.Marshal(map[string]any{
		"title": title,
		"body":  p.body,
		"head":  p.head,
		"base":  p.base,
		"draft": true,
	})
	createURL := fmt.Sprintf("%s/repos/%s/%s/pulls", p.apiBase, url.PathEscape(p.owner), url.PathEscape(p.name))
	req, err = http.NewRequestWithContext(ctx, http.MethodPost, createURL, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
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

func parseGitHubRepository(repositoryURL string) (owner, name string, ok bool) {
	u := strings.TrimSpace(repositoryURL)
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

func gitRun(ctx context.Context, dir string, extraEnv []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=SoFa",
		"GIT_AUTHOR_EMAIL=sofa@local",
		"GIT_COMMITTER_NAME=SoFa",
		"GIT_COMMITTER_EMAIL=sofa@local",
	)
	cmd.Env = append(cmd.Env, extraEnv...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}
