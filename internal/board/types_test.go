package board_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/ThomasLamirault/SoFa/internal/board"
)

func TestTransitionGateRetainsDeployTargetID(t *testing.T) {
	targetID := " target-prod "
	gates, err := board.NormalizeTransitionGates(map[board.Stage]board.TransitionGate{
		board.StageTest: {Mode: board.GateModeHuman, DeployTargetID: &targetID},
	})
	if err != nil {
		t.Fatalf("normalize transition gates: %v", err)
	}
	if got := *gates[board.StageTest].DeployTargetID; got != "target-prod" {
		t.Fatalf("expected deploy target ID to be trimmed, got %q", got)
	}

	encoded, err := json.Marshal(gates)
	if err != nil {
		t.Fatalf("marshal transition gates: %v", err)
	}
	var reloaded map[board.Stage]board.TransitionGate
	if err := json.Unmarshal(encoded, &reloaded); err != nil {
		t.Fatalf("unmarshal transition gates: %v", err)
	}
	if got := *reloaded[board.StageTest].DeployTargetID; got != "target-prod" {
		t.Fatalf("expected reloaded deploy target ID, got %q", got)
	}
}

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
		{name: "lowercase aws key value", config: map[string]any{"host": "akiaiosfodnn7example"}},
		{name: "aws session key value", config: map[string]any{"host": "ASIAIOSFODNN7EXAMPLE"}},
		{name: "high-entropy token", config: map[string]any{"host": "a8F2kL9mQ4vX7pR3zT6wB1nH5cD0sG8j"}},
		{name: "bearer header value", config: map[string]any{"endpoint": "Bearer my-secret"}},
		{name: "url with password", config: map[string]any{"endpoint": "https://admin:hunter2@example.com"}},
		{name: "malformed port", config: map[string]any{"port": "+22"}},
		{name: "unlisted bastion key", config: map[string]any{"bastion": "Tr0ub4dor&3"}},
		{name: "suffixed jump host", config: map[string]any{"jump_host": "xK9#pL2!qW7zR4mT"}},
		{name: "suffixed proxy host", config: map[string]any{"proxy_host": "P@ssw0rd!"}},
		{name: "suffixed database host", config: map[string]any{"database_host": "Tr0ub4dor&3"}},
		{name: "suffixed bastion user", config: map[string]any{"bastion_user": "P@ssw0rd!"}},
		{name: "suffixed deploy region", config: map[string]any{"deploy_region": "Tr0ub4dor&3"}},
		{name: "unlisted notes", config: map[string]any{"notes": "xK9#pL2!qW7zR4mT"}},
		{name: "unlisted hostname suffix", config: map[string]any{"hostname_suffix": "Tr0ub4dor&3"}},
		{name: "lowercase hex token in path", config: map[string]any{"path": "/srv/3f9a2c7b1d8e4f60a9b7c5d3e1f2a4b6"}},
		{name: "lowercase alphanumeric token in path", config: map[string]any{"path": "/srv/k3j9d8f7g6h5j4k2m1n0"}},
		{name: "hyphenated token in path", config: map[string]any{"path": "/srv/xK9p-L2qW7zR4mTab"}},
		{name: "underscored token in path", config: map[string]any{"path": "/srv/xK9p_L2qW7zR4mTab"}},
		{name: "dotted token in path", config: map[string]any{"path": "/srv/xK9p.L2qW7zR4mTab"}},
		{name: "short token in path", config: map[string]any{"path": "/srv/xK9pL2qW7zR4mTa"}},
		{name: "repeated token pattern in path", config: map[string]any{"path": "/srv/aB3aB3aB3aB3aB3aB3a"}},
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

func TestValidateDeploymentConfigAllowsOrdinaryHostAndPathValues(t *testing.T) {
	accepted := []struct {
		name  string
		key   string
		value string
	}{
		{name: "asia domain", key: "host", value: "asia.example.com"},
		{name: "asia internal host", key: "host", value: "sydney-asia.internal"},
		{name: "asia path", key: "path", value: "/srv/asia/app"},
		{name: "akia internal host", key: "host", value: "akiahost.internal"},
		{name: "long production host", key: "host", value: "very-long-service-name-production.eu-west-3.example.com"},
		{name: "long application path", key: "path", value: "/var/www/applications/my-service/releases/current/public"},
	}

	for _, tc := range accepted {
		t.Run(tc.name, func(t *testing.T) {
			cfg := map[string]any{tc.key: tc.value}
			dt := board.DeployTargetInput{
				Name:       "x",
				TargetType: board.DeployTargetSSH,
				Config:     cfg,
			}
			if err := dt.NormalizeAndValidate(); err != nil {
				t.Fatalf("expected ordinary host/path value to pass validation, got: %v", err)
			}
		})
	}
}

func TestValidateDeploymentConfigAllowsHomeRelativeDeploymentPath(t *testing.T) {
	cfg := board.ProjectDeploymentConfig{
		TargetType: board.DeployTargetSSH,
		Config:     map[string]any{"path": "~/applications/sofa"},
	}
	if err := cfg.NormalizeAndValidate(); err != nil {
		t.Fatalf("expected home-relative deployment path to pass validation, got: %v", err)
	}
}

func TestValidateDeploymentConfigAllowsLongHumanReadablePaths(t *testing.T) {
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
		cfg := board.ProjectDeploymentConfig{TargetType: board.DeployTargetSSH, Config: map[string]any{"path": path}}
		if err := cfg.NormalizeAndValidate(); err != nil {
			t.Errorf("path %q should be accepted: %v", path, err)
		}
	}
}

func TestValidateDeploymentConfigAllowsLegitimateNonSecretKeys(t *testing.T) {
	cfg := board.ProjectDeploymentConfig{
		TargetType: board.DeployTargetSSH,
		Config: map[string]any{
			"host":          "10.0.0.5",
			"user":          "deploy",
			"port":          22,
			"region":        "eu-west-3",
			"author":        "bob",
			"auth_method":   "key",
			"max_tokens":    4096,
			"secret_name":   "prod-ssh-key",
			"jump_host":     "bastion.example.com",
			"bastion_user":  "deploy",
			"deploy_region": "eu-west-3",
			"api_endpoint":  "https://deploy.example.com/v1",
			"remote_path":   "/srv/sofa/app",
			"path":          "/srv/deploy",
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
