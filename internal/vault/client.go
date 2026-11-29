package vault

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidSecretName = errors.New("invalid secret name")
	ErrLocked            = errors.New("vault is sealed or unauthenticated")
	ErrNotFound          = errors.New("secret not found")
)

var secretNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

type Status struct {
	Initialized   bool `json:"initialized"`
	Sealed        bool `json:"sealed"`
	Authenticated bool `json:"authenticated"`
}

type InitResult struct {
	UnsealKey string `json:"unseal_key"`
	RootToken string `json:"root_token"`
}

type Client struct {
	addr string
	http *http.Client

	mu    sync.RWMutex
	token string
}

func NewClient(addr string) *Client {
	return &Client{
		addr: strings.TrimRight(addr, "/"),
		http: &http.Client{Timeout: 10 * time.Second},
	}
}

func (c *Client) SetToken(token string) {
	c.mu.Lock()
	c.token = strings.TrimSpace(token)
	c.mu.Unlock()
}

func (c *Client) getToken() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.token
}

func (c *Client) do(ctx context.Context, method, path string, body any) (int, []byte, error) {
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.addr+path, r)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := c.getToken(); tok != "" {
		req.Header.Set("X-Vault-Token", tok)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	return resp.StatusCode, out, err
}

func (c *Client) Status(ctx context.Context) (Status, error) {
	code, raw, err := c.do(ctx, http.MethodGet, "/v1/sys/seal-status", nil)
	if err != nil {
		return Status{}, fmt.Errorf("vault status: %w", err)
	}
	if code != http.StatusOK {
		return Status{}, fmt.Errorf("vault status HTTP %d: %s", code, raw)
	}
	var resp struct {
		Initialized bool `json:"initialized"`
		Sealed      bool `json:"sealed"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return Status{}, err
	}
	return Status{
		Initialized:   resp.Initialized,
		Sealed:        resp.Sealed,
		Authenticated: c.getToken() != "",
	}, nil
}

func (c *Client) Init(ctx context.Context) (InitResult, error) {
	code, raw, err := c.do(ctx, http.MethodPut, "/v1/sys/init", map[string]int{
		"secret_shares":    1,
		"secret_threshold": 1,
	})
	if err != nil {
		return InitResult{}, fmt.Errorf("vault init: %w", err)
	}
	if code != http.StatusOK {
		return InitResult{}, fmt.Errorf("vault init HTTP %d: %s", code, raw)
	}
	var resp struct {
		KeysBase64 []string `json:"keys_base64"`
		RootToken  string   `json:"root_token"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return InitResult{}, err
	}
	if len(resp.KeysBase64) == 0 || resp.RootToken == "" {
		return InitResult{}, errors.New("vault init returned empty credentials")
	}
	return InitResult{
		UnsealKey: resp.KeysBase64[0],
		RootToken: resp.RootToken,
	}, nil
}

func (c *Client) Unseal(ctx context.Context, unsealKey, token string) (Status, error) {
	if strings.TrimSpace(unsealKey) != "" {
		code, raw, err := c.do(ctx, http.MethodPut, "/v1/sys/unseal", map[string]string{
			"key": strings.TrimSpace(unsealKey),
		})
		if err != nil {
			return Status{}, fmt.Errorf("vault unseal: %w", err)
		}
		if code != http.StatusOK {
			return Status{}, fmt.Errorf("vault unseal HTTP %d: %s", code, raw)
		}
	}
	if strings.TrimSpace(token) != "" {
		c.SetToken(token)
	}
	st, err := c.Status(ctx)
	if err != nil {
		return Status{}, err
	}
	if !st.Sealed && st.Authenticated {
		if err := c.ensureKVMount(ctx); err != nil {
			return Status{}, err
		}
	}
	return st, nil
}

func (c *Client) ensureKVMount(ctx context.Context) error {
	code, raw, err := c.do(ctx, http.MethodPost, "/v1/sys/mounts/secret", map[string]any{
		"type":    "kv",
		"options": map[string]string{"version": "2"},
	})
	if err != nil {
		return fmt.Errorf("mount kv v2: %w", err)
	}
	if code == http.StatusNoContent || code == http.StatusOK {
		return nil
	}
	// Already mounted returns 400 with "path is already in use"
	if code == http.StatusBadRequest && strings.Contains(string(raw), "path is already in use") {
		return nil
	}
	return fmt.Errorf("mount kv v2 HTTP %d: %s", code, raw)
}

func validateSecretName(name string) error {
	if !secretNamePattern.MatchString(name) {
		return ErrInvalidSecretName
	}
	return nil
}

func (c *Client) PutSecret(ctx context.Context, name, value string) error {
	if err := validateSecretName(name); err != nil {
		return err
	}
	if c.getToken() == "" {
		return ErrLocked
	}
	code, raw, err := c.do(ctx, http.MethodPost, "/v1/secret/data/sofa/"+url.PathEscape(name), map[string]any{
		"data": map[string]string{"value": value},
	})
	if err != nil {
		return fmt.Errorf("put secret: %w", err)
	}
	if code == http.StatusServiceUnavailable || code == http.StatusForbidden {
		return ErrLocked
	}
	if code != http.StatusOK && code != http.StatusNoContent {
		return fmt.Errorf("put secret HTTP %d: %s", code, raw)
	}
	return nil
}

func (c *Client) GetSecret(ctx context.Context, name string) (string, error) {
	if err := validateSecretName(name); err != nil {
		return "", err
	}
	if c.getToken() == "" {
		return "", ErrLocked
	}
	code, raw, err := c.do(ctx, http.MethodGet, "/v1/secret/data/sofa/"+url.PathEscape(name), nil)
	if err != nil {
		return "", fmt.Errorf("get secret: %w", err)
	}
	if code == http.StatusNotFound {
		return "", ErrNotFound
	}
	if code == http.StatusServiceUnavailable || code == http.StatusForbidden {
		return "", ErrLocked
	}
	if code != http.StatusOK {
		return "", fmt.Errorf("get secret HTTP %d: %s", code, raw)
	}
	var resp struct {
		Data struct {
			Data map[string]string `json:"data"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", err
	}
	val, ok := resp.Data.Data["value"]
	if !ok {
		return "", ErrNotFound
	}
	return val, nil
}

func (c *Client) ListSecrets(ctx context.Context) ([]string, error) {
	if c.getToken() == "" {
		return nil, ErrLocked
	}
	code, raw, err := c.do(ctx, "LIST", "/v1/secret/metadata/sofa", nil)
	if err != nil {
		return nil, fmt.Errorf("list secrets: %w", err)
	}
	if code == http.StatusNotFound {
		return []string{}, nil
	}
	if code == http.StatusServiceUnavailable || code == http.StatusForbidden {
		return nil, ErrLocked
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("list secrets HTTP %d: %s", code, raw)
	}
	var resp struct {
		Data struct {
			Keys []string `json:"keys"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	keys := resp.Data.Keys
	if keys == nil {
		keys = []string{}
	}
	sort.Strings(keys)
	return keys, nil
}

func (c *Client) DeleteSecret(ctx context.Context, name string) error {
	if err := validateSecretName(name); err != nil {
		return err
	}
	if c.getToken() == "" {
		return ErrLocked
	}
	code, raw, err := c.do(ctx, http.MethodDelete, "/v1/secret/metadata/sofa/"+url.PathEscape(name), nil)
	if err != nil {
		return fmt.Errorf("delete secret: %w", err)
	}
	if code == http.StatusServiceUnavailable || code == http.StatusForbidden {
		return ErrLocked
	}
	if code != http.StatusNoContent && code != http.StatusOK && code != http.StatusNotFound {
		return fmt.Errorf("delete secret HTTP %d: %s", code, raw)
	}
	return nil
}

func (c *Client) PutProjectVariable(ctx context.Context, projectID, name, value string) error {
	if err := validateSecretName(projectID); err != nil {
		return err
	}
	if err := validateSecretName(name); err != nil {
		return err
	}
	if c.getToken() == "" {
		return ErrLocked
	}
	path := "/v1/secret/data/sofa-projects/" + url.PathEscape(projectID) + "/" + url.PathEscape(name)
	code, raw, err := c.do(ctx, http.MethodPost, path, map[string]any{
		"data": map[string]string{"value": value},
	})
	if err != nil {
		return fmt.Errorf("put project variable: %w", err)
	}
	if code == http.StatusServiceUnavailable || code == http.StatusForbidden {
		return ErrLocked
	}
	if code != http.StatusOK && code != http.StatusNoContent {
		return fmt.Errorf("put project variable HTTP %d: %s", code, raw)
	}
	return nil
}

func (c *Client) GetProjectVariable(ctx context.Context, projectID, name string) (string, error) {
	if err := validateSecretName(projectID); err != nil {
		return "", err
	}
	if err := validateSecretName(name); err != nil {
		return "", err
	}
	if c.getToken() == "" {
		return "", ErrLocked
	}
	path := "/v1/secret/data/sofa-projects/" + url.PathEscape(projectID) + "/" + url.PathEscape(name)
	code, raw, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return "", fmt.Errorf("get project variable: %w", err)
	}
	if code == http.StatusNotFound {
		return "", ErrNotFound
	}
	if code == http.StatusServiceUnavailable || code == http.StatusForbidden {
		return "", ErrLocked
	}
	if code != http.StatusOK {
		return "", fmt.Errorf("get project variable HTTP %d: %s", code, raw)
	}
	var resp struct {
		Data struct {
			Data map[string]string `json:"data"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", err
	}
	val, ok := resp.Data.Data["value"]
	if !ok {
		return "", ErrNotFound
	}
	return val, nil
}

func (c *Client) DeleteProjectVariable(ctx context.Context, projectID, name string) error {
	if err := validateSecretName(projectID); err != nil {
		return err
	}
	if err := validateSecretName(name); err != nil {
		return err
	}
	if c.getToken() == "" {
		return ErrLocked
	}
	path := "/v1/secret/metadata/sofa-projects/" + url.PathEscape(projectID) + "/" + url.PathEscape(name)
	code, raw, err := c.do(ctx, http.MethodDelete, path, nil)
	if err != nil {
		return fmt.Errorf("delete project variable: %w", err)
	}
	if code == http.StatusServiceUnavailable || code == http.StatusForbidden {
		return ErrLocked
	}
	if code != http.StatusNoContent && code != http.StatusOK && code != http.StatusNotFound {
		return fmt.Errorf("delete project variable HTTP %d: %s", code, raw)
	}
	return nil
}
