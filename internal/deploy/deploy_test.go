package deploy_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/internal/deploy"
)

func TestPrepareRuntimeMaterializesSSHKey0600BuildsPromptAndCleansUp(t *testing.T) {
	secrets := map[string]string{
		"prod-ssh-key":      "-----BEGIN OPENSSH PRIVATE KEY-----\nfake-key-body\n-----END OPENSSH PRIVATE KEY-----\n",
		"aws-lightsail-key": "AKIA-FAKE-LIGHTSAIL-999",
	}

	target := board.DeployTarget{
		ID:                  "dt-1",
		Name:                "prod-lightsail",
		TargetType:          "lightsail",
		Config:              map[string]any{"host": "203.0.113.10", "user": "ubuntu", "region": "eu-west-3"},
		Instructions:        "Build linux/amd64 binary, upload via scp, restart sofa.service",
		RequireConfirmation: true,
		AllowedSecrets:      []string{"prod-ssh-key", "aws-lightsail-key"},
	}

	rt, cleanup, err := deploy.PrepareRuntime(context.Background(), target, func(_ context.Context, name string) (string, error) {
		return secrets[name], nil
	})
	if err != nil {
		t.Fatalf("PrepareRuntime failed: %v", err)
	}

	// Verify SSH key materialized as temp file with 0600 permissions
	keyPath := rt.Env["SOFA_SSH_KEY_PATH"]
	if keyPath == "" {
		t.Fatalf("expected SOFA_SSH_KEY_PATH to be set in env: %+v", rt.Env)
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("stat ssh key file: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("expected SSH key file mode 0600, got %o", mode)
	}
	if !strings.Contains(rt.Env["GIT_SSH_COMMAND"], keyPath) {
		t.Fatalf("expected GIT_SSH_COMMAND to reference %s, got %q", keyPath, rt.Env["GIT_SSH_COMMAND"])
	}

	// Verify non-SSH secret exposed as env var and all secret values tracked for redaction
	if rt.Env["SOFA_SECRET_AWS_LIGHTSAIL_KEY"] != "AKIA-FAKE-LIGHTSAIL-999" {
		t.Fatalf("expected aws secret env var, got %+v", rt.Env)
	}
	if len(rt.SecretValues) != 2 {
		t.Fatalf("expected 2 secret values for redactor, got %d", len(rt.SecretValues))
	}

	// Verify prompt includes target metadata, instructions, and the server-enforced approval notice
	for _, want := range []string{"prod-lightsail", "lightsail", "203.0.113.10", "ubuntu", "restart sofa.service", "human approves the deployment"} {
		if !strings.Contains(rt.PromptContext, want) {
			t.Fatalf("expected prompt context to contain %q, got:\n%s", want, rt.PromptContext)
		}
	}

	// Verify cleanup removes the ephemeral SSH key file immediately
	cleanup()
	if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
		t.Fatalf("expected SSH key file %s to be deleted after cleanup", keyPath)
	}
}

func TestPrepareRuntimeRedactsVaultValuesNotAllowedByTarget(t *testing.T) {
	const lateVaultSecret = "corp-host-01"
	target := board.DeployTarget{
		Name:         "late",
		TargetType:   "ssh",
		Config:       map[string]any{"host": lateVaultSecret},
		Instructions: "Connect to " + lateVaultSecret,
	}

	rt, cleanup, err := deploy.PrepareRuntime(context.Background(), target, nil, lateVaultSecret)
	if err != nil {
		t.Fatalf("PrepareRuntime failed: %v", err)
	}
	defer cleanup()

	if strings.Contains(rt.PromptContext, lateVaultSecret) {
		t.Fatalf("prompt context leaked an unallowed Vault value: %s", rt.PromptContext)
	}
	if !strings.Contains(rt.PromptContext, "[REDACTED]") {
		t.Fatalf("expected the Vault value to be redacted, got: %s", rt.PromptContext)
	}
	if len(rt.SecretValues) != 1 || rt.SecretValues[0] != lateVaultSecret {
		t.Fatalf("expected all current Vault values to be available for log redaction, got %q", rt.SecretValues)
	}
	for name, value := range rt.Env {
		if value == lateVaultSecret {
			t.Fatalf("unallowed Vault value was exposed through %s", name)
		}
	}
}

func TestPrepareRuntimeRedactsJSONEscapedVaultValues(t *testing.T) {
	cases := []struct {
		name      string
		secret    string
		forbidden []string
	}{
		{
			name:      "ampersand",
			secret:    `corp&host-01`,
			forbidden: []string{`corp&host-01`, `corp\u0026host-01`},
		},
		{
			name:      "angle-brackets",
			secret:    `corp<host>`,
			forbidden: []string{`corp<host>`, `corp\u003chost\u003e`},
		},
		{
			name:      "double-quote",
			secret:    `corp"host`,
			forbidden: []string{`corp"host`, `corp\"host`},
		},
		{
			name:      "backslash",
			secret:    `corp\host`,
			forbidden: []string{`corp\host`, `corp\\host`},
		},
		{
			name:      "combined",
			secret:    `a&b<c>"d\e`,
			forbidden: []string{`a&b<c>"d\e`, `a\u0026b\u003cc\u003e\"d\\e`, `a&b<c>\"d\\e`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target := board.DeployTarget{
				Name:       "p",
				TargetType: "ssh",
				Config: map[string]any{
					"host":   tc.secret,
					"nested": map[string]any{"items": []any{"prefix-" + tc.secret + "-suffix"}},
				},
				Instructions: "Deploy to " + tc.secret,
			}

			rt, cleanup, err := deploy.PrepareRuntime(context.Background(), target, nil, tc.secret)
			if err != nil {
				t.Fatalf("PrepareRuntime failed: %v", err)
			}
			defer cleanup()

			for _, leak := range tc.forbidden {
				if strings.Contains(rt.PromptContext, leak) {
					t.Fatalf("prompt context leaked %q:\n%s", leak, rt.PromptContext)
				}
			}
			if !strings.Contains(rt.PromptContext, "[REDACTED]") {
				t.Fatalf("expected [REDACTED] in prompt context:\n%s", rt.PromptContext)
			}
			// Ensure original target.Config map was not mutated in-place.
			if target.Config["host"] != tc.secret {
				t.Fatalf("PrepareRuntime mutated target.Config in place")
			}
		})
	}
}
