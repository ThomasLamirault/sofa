package board_test

import (
	"errors"
	"testing"

	"github.com/ThomasLamirault/SoFa/internal/board"
)

func TestValidateDeploymentConfigRejectsSecretKeysAndEmbeddedSecrets(t *testing.T) {
	rejected := []struct {
		name   string
		config map[string]any
	}{
		{name: "password", config: map[string]any{"host": "10.0.0.5", "password": "x"}},
		{name: "db_password", config: map[string]any{"db_password": "x"}},
		{name: "apiKey camelCase", config: map[string]any{"apiKey": "x"}},
		{name: "api_key", config: map[string]any{"api_key": "x"}},
		{name: "token", config: map[string]any{"token": "x"}},
		{name: "access_token", config: map[string]any{"access_token": "x"}},
		{name: "auth_token", config: map[string]any{"auth_token": "x"}},
		{name: "client_secret", config: map[string]any{"client_secret": "x"}},
		{name: "private_key", config: map[string]any{"private_key": "x"}},
		{name: "ssh_key", config: map[string]any{"ssh_key": "x"}},
		{name: "credentials", config: map[string]any{"credentials": "x"}},
		{name: "authorization", config: map[string]any{"authorization": "x"}},
		{name: "nested secret key", config: map[string]any{"nested": map[string]any{"db_pass": "x"}}},
		{name: "array nested secret key", config: map[string]any{"items": []any{map[string]any{"bearer_token": "x"}}}},
		{name: "github pat value", config: map[string]any{"host": "ghp_1234567890abcdef"}},
		{name: "private key pem value", config: map[string]any{"host": "-----BEGIN OPENSSH PRIVATE KEY-----"}},
		{name: "aws key value", config: map[string]any{"host": "AKIAIOSFODNN7EXAMPLE"}},
		{name: "bearer header value", config: map[string]any{"endpoint": "Bearer my-secret"}},
		{name: "url with password", config: map[string]any{"endpoint": "https://admin:hunter2@example.com"}},
		{name: "mixed-case token in path", config: map[string]any{"path": "/srv/xK9pL2qW7zR4mTab"}},
		{name: "lowercase hex token in path", config: map[string]any{"path": "/srv/3f9a2c7b1d8e4f60a9b7c5d3e1f2a4b6"}},
		{name: "lowercase alphanumeric token in path", config: map[string]any{"path": "/srv/k3j9d8f7g6h5j4k2m1n0"}},
		{name: "separated token in path", config: map[string]any{"path": "/srv/xK9p-L2qW7zR4mTab"}},
	}

	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			cfg := board.ProjectDeploymentConfig{
				TargetType: board.DeployTargetSSH,
				Config:     tc.config,
			}
			if err := cfg.NormalizeAndValidate(); !errors.Is(err, board.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for %s, got %v", tc.name, err)
			}

			dt := board.DeployTargetInput{
				Name:       "t",
				TargetType: board.DeployTargetSSH,
				Config:     tc.config,
			}
			if err := dt.NormalizeAndValidate(); !errors.Is(err, board.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput on DeployTargetInput for %s, got %v", tc.name, err)
			}
		})
	}
}

func TestValidateDeploymentConfigAllowsLegitimateNonSecretKeys(t *testing.T) {
	for _, path := range []string{
		"/srv/backend_api_service_worker",
		"/srv/deploy-production-service-v2",
		"/home/deploy/apps/customerportalbackend",
		"/srv/mycompanyproductionwebapp",
		"/srv/MyCompanyProductionWebApp2024",
		"/var/www/html/application",
		"/opt/myapp/releases/current",
		"~/projects/internal-tooling-service",
		"/srv/app/releases/20240512123456",
	} {
		t.Run("deployment path "+path, func(t *testing.T) {
			cfg := board.ProjectDeploymentConfig{
				TargetType: board.DeployTargetSSH,
				Config:     map[string]any{"path": path},
			}
			if err := cfg.NormalizeAndValidate(); err != nil {
				t.Fatalf("expected legitimate deployment path %q to pass validation, got: %v", path, err)
			}
		})
	}

	cfg := board.ProjectDeploymentConfig{
		TargetType: board.DeployTargetSSH,
		Config: map[string]any{
			"host":        "10.0.0.5",
			"user":        "deploy",
			"port":        22,
			"region":      "eu-west-3",
			"author":      "bob",
			"auth_method": "key",
			"max_tokens":  4096,
			"secret_name": "prod-ssh-key",
			"nested": map[string]any{
				"author":      "alice",
				"auth_method": "oidc",
			},
		},
		AllowedSecrets: []string{"prod-ssh-key", " prod-ssh-key "},
	}

	if err := cfg.NormalizeAndValidate(); err != nil {
		t.Fatalf("expected legitimate non-secret keys to pass validation, got: %v", err)
	}
	if cfg.RequireConfirmation == nil || !*cfg.RequireConfirmation {
		t.Fatalf("expected require_confirmation to default to true, got %v", cfg.RequireConfirmation)
	}
	if len(cfg.AllowedSecrets) != 1 || cfg.AllowedSecrets[0] != "prod-ssh-key" {
		t.Fatalf("expected normalized allowed_secrets, got %v", cfg.AllowedSecrets)
	}
}
