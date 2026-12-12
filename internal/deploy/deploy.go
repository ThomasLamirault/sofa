package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/ThomasLamirault/SoFa/internal/board"
)

type SecretFetcher func(ctx context.Context, name string) (string, error)

type Runtime struct {
	Env           map[string]string
	SecretValues  []string
	PromptContext string
}

// PrepareRuntime resolves DeployTarget secrets, writes any private SSH key to an
// ephemeral chmod 0600 file (removed when cleanup is called), and formats deployment
// instructions plus confirmation status for the agent prompt. Additional secret
// values are included in redaction (prompts and logs) without being exported as
// target environment variables.
func PrepareRuntime(ctx context.Context, target board.DeployTarget, fetch SecretFetcher, additionalSecretValues ...string) (Runtime, func(), error) {
	rt := Runtime{
		Env: map[string]string{
			"SOFA_DEPLOY_TARGET":      target.Name,
			"SOFA_DEPLOY_TARGET_TYPE": string(target.TargetType),
		},
	}

	seenSecret := make(map[string]struct{}, len(additionalSecretValues)+len(target.AllowedSecrets))
	addSecret := func(v string) {
		if v == "" {
			return
		}
		if _, ok := seenSecret[v]; ok {
			return
		}
		seenSecret[v] = struct{}{}
		rt.SecretValues = append(rt.SecretValues, v)
	}
	for _, v := range additionalSecretValues {
		addSecret(v)
	}

	var tempFiles []string
	cleanup := func() {
		for _, path := range tempFiles {
			_ = os.Remove(path)
		}
	}

	if fetch != nil {
		for _, name := range target.AllowedSecrets {
			val, err := fetch(ctx, name)
			if err != nil || val == "" {
				continue
			}
			addSecret(val)

			if looksLikePrivateKey(val) {
				f, err := os.CreateTemp("", "sofa-ssh-key-*")
				if err != nil {
					cleanup()
					return Runtime{}, func() {}, fmt.Errorf("create temp ssh key: %w", err)
				}
				if err := f.Chmod(0o600); err != nil {
					_ = f.Close()
					_ = os.Remove(f.Name())
					cleanup()
					return Runtime{}, func() {}, fmt.Errorf("chmod ssh key: %w", err)
				}
				content := val
				if !strings.HasSuffix(content, "\n") {
					content += "\n"
				}
				if _, err := f.WriteString(content); err != nil {
					_ = f.Close()
					_ = os.Remove(f.Name())
					cleanup()
					return Runtime{}, func() {}, fmt.Errorf("write ssh key: %w", err)
				}
				_ = f.Close()
				tempFiles = append(tempFiles, f.Name())
				rt.Env["SOFA_SSH_KEY_PATH"] = f.Name()
				rt.Env["GIT_SSH_COMMAND"] = fmt.Sprintf("ssh -i %s -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new", f.Name())
			} else {
				rt.Env["SOFA_SECRET_"+board.SanitizeEnvName(name)] = val
			}
		}
	}

	// Redact config leaves BEFORE JSON marshalling so secrets containing JSON-escapable
	// characters (&, <, >, ", \) cannot slip through in escaped form.
	redactedConfig := RedactConfig(target.Config, rt.SecretValues)
	cfgBytes, _ := json.MarshalIndent(redactedConfig, "", "  ")
	var b strings.Builder
	fmt.Fprintf(&b, "## Deploy Target: %s (%s)\n", target.Name, target.TargetType)
	if len(redactedConfig) > 0 {
		fmt.Fprintf(&b, "Connection config:\n```json\n%s\n```\n", string(cfgBytes))
	}
	if strings.TrimSpace(target.Instructions) != "" {
		fmt.Fprintf(&b, "Instructions:\n%s\n", target.Instructions)
	}
	if rt.Env["SOFA_SSH_KEY_PATH"] != "" {
		b.WriteString("SSH key path is available in $SOFA_SSH_KEY_PATH (never print its contents).\n")
	}
	if target.RequireConfirmation {
		b.WriteString("\nSoFA will not start the agent with this target until a human approves the deployment in the ticket terminal. After approval, follow the configured deployment instructions.\n")
	}
	rt.PromptContext = RedactSecretValues(b.String(), rt.SecretValues)

	return rt, cleanup, nil
}

// ExpandSecretForms returns every distinct non-empty representation of the given
// secrets: raw, standard JSON-escaped (with HTML escaping such as \u0026/\u003c/\u003e),
// and non-HTML-escaped JSON-escaped (for ", \, \n, etc.), ordered longest-first.
func ExpandSecretForms(values []string) []string {
	seen := make(map[string]struct{}, len(values)*3)
	out := make([]string, 0, len(values)*3)
	add := func(s string) {
		if s == "" {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}

	for _, value := range values {
		if value == "" {
			continue
		}
		add(value)
		if encoded, err := json.Marshal(value); err == nil && len(encoded) >= 2 {
			add(string(encoded[1 : len(encoded)-1]))
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(value); err == nil {
			trimmed := strings.TrimSuffix(buf.String(), "\n")
			if len(trimmed) >= 2 {
				add(trimmed[1 : len(trimmed)-1])
			}
		}
	}

	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

// RedactSecretValues replaces every non-empty secret value (and its JSON-escaped
// encodings) with "[REDACTED]".
func RedactSecretValues(input string, values []string) string {
	if input == "" || len(values) == 0 {
		return input
	}
	for _, secret := range ExpandSecretForms(values) {
		input = strings.ReplaceAll(input, secret, "[REDACTED]")
	}
	return input
}

// RedactConfig returns a deep copy of cfg with all string leaves (and nested maps/slices)
// redacted against values before JSON serialization or API output.
func RedactConfig(cfg map[string]any, values []string) map[string]any {
	if cfg == nil {
		return nil
	}
	forms := ExpandSecretForms(values)
	out := make(map[string]any, len(cfg))
	for k, v := range cfg {
		out[k] = redactAny(v, forms)
	}
	return out
}

// ConfigContainsSecret reports whether any string leaf inside cfg contains any
// non-empty secret value (raw or JSON-escaped).
func ConfigContainsSecret(cfg map[string]any, values []string) bool {
	forms := ExpandSecretForms(values)
	if len(forms) == 0 {
		return false
	}
	return anyContainsSecret(cfg, forms)
}

func redactAny(v any, forms []string) any {
	switch val := v.(type) {
	case string:
		if len(forms) == 0 {
			return val
		}
		out := val
		for _, secret := range forms {
			out = strings.ReplaceAll(out, secret, "[REDACTED]")
		}
		return out
	case map[string]any:
		cloned := make(map[string]any, len(val))
		for k, item := range val {
			cloned[k] = redactAny(item, forms)
		}
		return cloned
	case []any:
		cloned := make([]any, len(val))
		for i, item := range val {
			cloned[i] = redactAny(item, forms)
		}
		return cloned
	case []string:
		cloned := make([]string, len(val))
		for i, item := range val {
			cloned[i] = redactAny(item, forms).(string)
		}
		return cloned
	default:
		return v
	}
}

func anyContainsSecret(v any, forms []string) bool {
	switch val := v.(type) {
	case string:
		for _, secret := range forms {
			if strings.Contains(val, secret) {
				return true
			}
		}
		return false
	case map[string]any:
		for _, item := range val {
			if anyContainsSecret(item, forms) {
				return true
			}
		}
		return false
	case []any:
		for _, item := range val {
			if anyContainsSecret(item, forms) {
				return true
			}
		}
		return false
	case []string:
		for _, item := range val {
			if anyContainsSecret(item, forms) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func looksLikePrivateKey(v string) bool {
	return strings.Contains(v, "PRIVATE KEY-----")
}
