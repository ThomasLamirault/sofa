package deploy

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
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
// ephemeral chmod 0600 file (removed when cleanup is called), and formats the deploy
// instructions and optional confirmation gate for the Deploy stage prompt.
func PrepareRuntime(ctx context.Context, target board.DeployTarget, fetch SecretFetcher) (Runtime, func(), error) {
	rt := Runtime{
		Env: map[string]string{
			"SOFA_DEPLOY_TARGET":      target.Name,
			"SOFA_DEPLOY_TARGET_TYPE": target.TargetType,
		},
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
			rt.SecretValues = append(rt.SecretValues, val)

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
				rt.Env["SOFA_SECRET_"+sanitizeEnvName(name)] = val
			}
		}
	}

	cfgBytes, _ := json.MarshalIndent(target.Config, "", "  ")
	var b strings.Builder
	fmt.Fprintf(&b, "## Deploy Target: %s (%s)\n", target.Name, target.TargetType)
	if len(target.Config) > 0 {
		fmt.Fprintf(&b, "Connection config:\n```json\n%s\n```\n", string(cfgBytes))
	}
	if strings.TrimSpace(target.Instructions) != "" {
		fmt.Fprintf(&b, "Instructions:\n%s\n", target.Instructions)
	}
	if rt.Env["SOFA_SSH_KEY_PATH"] != "" {
		b.WriteString("SSH key path is available in $SOFA_SSH_KEY_PATH (never print its contents).\n")
	}
	if target.RequireConfirmation {
		b.WriteString("\nIMPORTANT: Before executing any build push or deployment command against the target infrastructure, you MUST ask the user for explicit confirmation in the terminal and wait for approval.\n")
	}
	rt.PromptContext = b.String()

	return rt, cleanup, nil
}

func looksLikePrivateKey(v string) bool {
	return strings.Contains(v, "PRIVATE KEY-----")
}

func sanitizeEnvName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}
