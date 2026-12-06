package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestProjectDeploymentMigrationPreservesDefaultsAndReportsConflicts(t *testing.T) {
	ctx := context.Background()
	dsn := os.Getenv("SOFA_TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://sofa:sofa@127.0.0.1:5432/sofa_test?sslmode=disable"
	}

	// Isolate this migration test from other packages' integration tests, which may
	// reset their database concurrently.
	baseConfig, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse test database URL: %v", err)
	}
	baseConn, err := pgx.ConnectConfig(ctx, baseConfig)
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	schema := "project_deploy_migration_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := baseConn.Exec(ctx, fmt.Sprintf(`CREATE SCHEMA "%s"`, schema)); err != nil {
		baseConn.Close(ctx)
		t.Fatalf("create isolated schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = baseConn.Exec(context.Background(), fmt.Sprintf(`DROP SCHEMA "%s" CASCADE`, schema))
		_ = baseConn.Close(context.Background())
	})

	scopedConfig, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse scoped database URL: %v", err)
	}
	scopedConfig.RuntimeParams["search_path"] = schema
	scopedURL, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse scoped database URL: %v", err)
	}
	query := scopedURL.Query()
	query.Set("search_path", schema)
	scopedURL.RawQuery = query.Encode()
	store, err := Open(ctx, scopedURL.String())
	if err != nil {
		t.Fatalf("open isolated store: %v", err)
	}
	t.Cleanup(store.Close)

	confirmation := false
	defaultTarget, err := store.CreateDeployTarget(ctx, board.DeployTargetInput{
		Name:                "legacy-default",
		TargetType:          board.DeployTargetSSH,
		Config:              map[string]any{"host": "default.example", "user": "deployer", "port": 2202},
		Instructions:        "Use the project's default target",
		RequireConfirmation: &confirmation,
		AllowedSecrets:      []string{"SSH_KEY", "DEPLOY_TOKEN"},
	})
	if err != nil {
		t.Fatalf("create default legacy target: %v", err)
	}
	overrideOne, err := store.CreateDeployTarget(ctx, board.DeployTargetInput{
		Name: "legacy-override-one", TargetType: board.DeployTargetDockerHost,
		Config: map[string]any{"host": "override-one.example"}, Instructions: "historical override one",
	})
	if err != nil {
		t.Fatalf("create first legacy override: %v", err)
	}
	overrideTwo, err := store.CreateDeployTarget(ctx, board.DeployTargetInput{
		Name: "legacy-override-two", TargetType: board.DeployTargetCustom,
		Config: map[string]any{"endpoint": "override-two.example"}, Instructions: "historical override two",
	})
	if err != nil {
		t.Fatalf("create second legacy override: %v", err)
	}

	var boardID, columnID string
	if err := store.pool.QueryRow(ctx, `SELECT id FROM boards LIMIT 1`).Scan(&boardID); err != nil {
		t.Fatalf("get seeded board: %v", err)
	}
	if err := store.pool.QueryRow(ctx, `SELECT id FROM columns WHERE board_id = $1 LIMIT 1`, boardID).Scan(&columnID); err != nil {
		t.Fatalf("get seeded column: %v", err)
	}

	var projectID string
	if err := store.pool.QueryRow(ctx,
		`INSERT INTO projects (name, default_deploy_target_id) VALUES ('legacy-project', $1) RETURNING id`,
		defaultTarget.ID,
	).Scan(&projectID); err != nil {
		t.Fatalf("insert legacy project: %v", err)
	}
	for _, targetID := range []string{overrideOne.ID, overrideTwo.ID} {
		if _, err := store.pool.Exec(ctx,
			`INSERT INTO tickets (board_id, column_id, title, project_id, deploy_target_id) VALUES ($1, $2, $3, $4, $5)`,
			boardID, columnID, "legacy ticket override", projectID, targetID,
		); err != nil {
			t.Fatalf("insert historical ticket reference %s: %v", targetID, err)
		}
	}

	migrationSQL, err := migrations.FS.ReadFile("0009_project_deployment_config.sql")
	if err != nil {
		t.Fatalf("read project deployment migration: %v", err)
	}
	var notices []string
	scopedConfig.OnNotice = func(_ *pgconn.PgConn, notice *pgconn.Notice) {
		notices = append(notices, notice.Message)
	}
	migrationConn, err := pgx.ConnectConfig(ctx, scopedConfig)
	if err != nil {
		t.Fatalf("connect to isolated migration schema: %v", err)
	}
	defer migrationConn.Close(ctx)
	if _, err := migrationConn.Exec(ctx, string(migrationSQL)); err != nil {
		t.Fatalf("rerun project deployment migration: %v", err)
	}

	var gotConfigRaw []byte
	if err := store.pool.QueryRow(ctx, `SELECT deployment_config FROM projects WHERE id = $1`, projectID).Scan(&gotConfigRaw); err != nil {
		t.Fatalf("read migrated project configuration: %v", err)
	}
	var gotConfig map[string]any
	if err := json.Unmarshal(gotConfigRaw, &gotConfig); err != nil {
		t.Fatalf("decode migrated project configuration %s: %v", gotConfigRaw, err)
	}
	var expectedConfig map[string]any
	expectedRaw, _ := json.Marshal(map[string]any{
		"target_type":          string(defaultTarget.TargetType),
		"config":               defaultTarget.Config,
		"instructions":         defaultTarget.Instructions,
		"require_confirmation": defaultTarget.RequireConfirmation,
		"allowed_secrets":      defaultTarget.AllowedSecrets,
	})
	_ = json.Unmarshal(expectedRaw, &expectedConfig)
	if !equalJSON(gotConfig, expectedConfig) {
		t.Fatalf("migration did not preserve the project's default target configuration:\n got: %#v\nwant: %#v", gotConfig, expectedConfig)
	}

	var preserved []string
	rows, err := store.pool.Query(ctx, `SELECT deploy_target_id::text FROM tickets WHERE project_id = $1 ORDER BY deploy_target_id`, projectID)
	if err != nil {
		t.Fatalf("query preserved ticket references: %v", err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			t.Fatalf("scan preserved ticket reference: %v", err)
		}
		preserved = append(preserved, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate preserved ticket references: %v", err)
	}
	if len(preserved) != 2 || preserved[0] != overrideOne.ID && preserved[0] != overrideTwo.ID || preserved[1] != overrideOne.ID && preserved[1] != overrideTwo.ID || preserved[0] == preserved[1] {
		t.Fatalf("migration changed or dropped ambiguous historical ticket references: %v", preserved)
	}
	foundConflictNotice := false
	for _, notice := range notices {
		if strings.Contains(notice, "project legacy-project") && strings.Contains(notice, "ticket deploy-target overrides") {
			foundConflictNotice = true
			break
		}
	}
	if !foundConflictNotice {
		t.Fatalf("expected migration to report one ambiguous project, got notices: %v", notices)
	}
}

func equalJSON(left, right any) bool {
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	return leftErr == nil && rightErr == nil && string(leftJSON) == string(rightJSON)
}
