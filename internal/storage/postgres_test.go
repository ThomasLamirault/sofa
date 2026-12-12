package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/url"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/ThomasLamirault/SoFa/migrations"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestLogPostgresNotice(t *testing.T) {
	var output bytes.Buffer
	originalOutput := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(originalOutput) })

	poolConfig, err := newPoolConfig("postgres://sofa:sofa@127.0.0.1:5432/sofa?sslmode=disable")
	if err != nil {
		t.Fatalf("parse postgres config: %v", err)
	}
	if poolConfig.ConnConfig.OnNotice == nil {
		t.Fatal("PostgreSQL notice handler was not configured")
	}
	poolConfig.ConnConfig.OnNotice(nil, &pgconn.Notice{Message: "migration conflict in project Alpha (id-123)"})

	if got := output.String(); !strings.Contains(got, "PostgreSQL NOTICE: migration conflict in project Alpha (id-123)") {
		t.Fatalf("notice was not logged with its message, got %q", got)
	}
}

func TestIsTestDatabaseName(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{name: "sofa_test", want: true},
		{name: "SOFA_TEST", want: true},
		{name: "sofa_qa_test", want: true},
		{name: "  custom_test  ", want: true},
		{name: "sofa", want: false},
		{name: "SOFA", want: false},
		{name: "postgres", want: false},
		{name: "test", want: false},
		{name: "_test", want: false},
		{name: "sofa_test_prod", want: false},
		{name: "", want: false},
	}

	for _, tc := range cases {
		if got := isTestDatabaseName(tc.name); got != tc.want {
			t.Errorf("isTestDatabaseName(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func testDSN() string {
	if dsn := os.Getenv("SOFA_TEST_DATABASE_URL"); dsn != "" {
		return dsn
	}
	return "postgres://sofa:sofa@127.0.0.1:5432/sofa_test?sslmode=disable"
}

func replaceDSNDatabase(t *testing.T, dsn, dbName string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	u.Path = "/" + dbName
	return u.String()
}

func TestResetForTestRefusesNonTestDatabase(t *testing.T) {
	ctx := context.Background()
	// Connect directly to the system "postgres" database without running Open()
	// (no migrations, no writes) and verify ResetForTest refuses before TRUNCATE.
	nonTestDSN := replaceDSNDatabase(t, testDSN(), "postgres")
	pool, err := pgxpool.New(ctx, nonTestDSN)
	if err != nil {
		t.Fatalf("connect postgres pool: %v", err)
	}
	defer pool.Close()

	if err := pool.Ping(ctx); err != nil {
		t.Skipf("postgres not reachable: %v", err)
	}

	s := &Store{pool: pool}
	err = s.ResetForTest(ctx)
	if err == nil {
		t.Fatalf("expected ResetForTest on %q to fail, got nil", "postgres")
	}
	if !errors.Is(err, ErrNonTestDatabase) {
		t.Fatalf("expected ErrNonTestDatabase, got: %v", err)
	}
	if !strings.Contains(err.Error(), `"postgres"`) {
		t.Fatalf("expected error to mention database name, got: %v", err)
	}
}

func openIsolatedStorageTestSchema(t *testing.T, onNotice func(*pgconn.PgConn, *pgconn.Notice)) (*pgxpool.Config, string) {
	t.Helper()
	ctx := context.Background()
	dsn := testDSN()

	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("open test postgres admin pool: %v", err)
	}
	t.Cleanup(admin.Close)
	if err := admin.Ping(ctx); err != nil {
		t.Fatalf("ping test postgres: %v", err)
	}

	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatalf("generate isolated schema name: %v", err)
	}
	schema := "sofa_storage_test_" + hex.EncodeToString(suffix)
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create isolated test schema %s: %v", schema, err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
			t.Errorf("drop isolated test schema %s: %v", schema, err)
		}
	})

	poolCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse test postgres config: %v", err)
	}
	poolCfg.ConnConfig.RuntimeParams["search_path"] = schema
	if onNotice != nil {
		poolCfg.ConnConfig.OnNotice = onNotice
	} else {
		poolCfg.ConnConfig.OnNotice = logPostgresNotice
	}
	return poolCfg, schema
}

func TestResetForTestAllowsTestDatabase(t *testing.T) {
	ctx := context.Background()
	poolCfg, _ := openIsolatedStorageTestSchema(t, nil)
	store, err := OpenWithPoolConfig(ctx, poolCfg)
	if err != nil {
		t.Fatalf("open isolated test store: %v", err)
	}
	defer store.Close()

	if err := store.ResetForTest(ctx); err != nil {
		t.Fatalf("expected ResetForTest on test database to succeed, got: %v", err)
	}
}

func TestMigration0011CopiesProjectDefaultToTestGateWithoutOverwritingExplicitTarget(t *testing.T) {
	ctx := context.Background()
	poolCfg, _ := openIsolatedStorageTestSchema(t, nil)

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		t.Fatalf("connect isolated schema: %v", err)
	}
	defer pool.Close()

	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		t.Fatalf("read embedded migrations: %v", err)
	}
	var migrationSQL string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		raw, err := migrations.FS.ReadFile(entry.Name())
		if err != nil {
			t.Fatalf("read migration %s: %v", entry.Name(), err)
		}
		if entry.Name() == "0011_test_gate_deploy_target.sql" {
			migrationSQL = string(raw)
			break
		}
		if _, err := pool.Exec(ctx, string(raw)); err != nil {
			t.Fatalf("apply %s: %v", entry.Name(), err)
		}
	}
	if migrationSQL == "" {
		t.Fatal("0011 test-gate deploy-target migration not found")
	}

	var legacyTargetID, explicitTargetID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO deploy_targets (name, target_type, config) VALUES ('legacy', 'ssh', '{}'::jsonb) RETURNING id`,
	).Scan(&legacyTargetID); err != nil {
		t.Fatalf("seed legacy deploy target: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO deploy_targets (name, target_type, config) VALUES ('explicit', 'ssh', '{}'::jsonb) RETURNING id`,
	).Scan(&explicitTargetID); err != nil {
		t.Fatalf("seed explicit deploy target: %v", err)
	}

	var copyProjectID, explicitProjectID, noDefaultProjectID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO projects (name, default_deploy_target_id, transition_gates) VALUES ('CopyDefault', $1, '{"test":{"mode":"human"},"draft":{"mode":"human"}}'::jsonb) RETURNING id`,
		legacyTargetID,
	).Scan(&copyProjectID); err != nil {
		t.Fatalf("seed project requiring default copy: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO projects (name, default_deploy_target_id, transition_gates) VALUES ('KeepExplicit', $1, jsonb_build_object('test', jsonb_build_object('mode', 'human', 'deploy_target_id', $2::text), 'draft', jsonb_build_object('mode', 'human'))) RETURNING id`,
		legacyTargetID, explicitTargetID,
	).Scan(&explicitProjectID); err != nil {
		t.Fatalf("seed project with explicit test target: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO projects (name, transition_gates) VALUES ('NoDefault', '{"test":{"mode":"human"},"draft":{"mode":"human"}}'::jsonb) RETURNING id`,
	).Scan(&noDefaultProjectID); err != nil {
		t.Fatalf("seed project without default: %v", err)
	}

	if _, err := pool.Exec(ctx, migrationSQL); err != nil {
		t.Fatalf("apply 0011 compatibility migration: %v", err)
	}

	readGates := func(projectID string) map[string]json.RawMessage {
		t.Helper()
		var raw []byte
		if err := pool.QueryRow(ctx, `SELECT transition_gates FROM projects WHERE id = $1`, projectID).Scan(&raw); err != nil {
			t.Fatalf("read project transition gates: %v", err)
		}
		var gates map[string]json.RawMessage
		if err := json.Unmarshal(raw, &gates); err != nil {
			t.Fatalf("decode project transition gates %s: %v", raw, err)
		}
		return gates
	}
	readGate := func(gates map[string]json.RawMessage, stage string) map[string]json.RawMessage {
		t.Helper()
		var gate map[string]json.RawMessage
		if raw, exists := gates[stage]; exists {
			if err := json.Unmarshal(raw, &gate); err != nil {
				t.Fatalf("decode %s gate %s: %v", stage, raw, err)
			}
		}
		return gate
	}
	assertTarget := func(gate map[string]json.RawMessage, want string) {
		t.Helper()
		var got string
		if err := json.Unmarshal(gate["deploy_target_id"], &got); err != nil {
			t.Fatalf("decode gate deploy_target_id %s: %v", gate["deploy_target_id"], err)
		}
		if got != want {
			t.Fatalf("test gate target = %q, want %q", got, want)
		}
	}

	copiedGates := readGates(copyProjectID)
	assertTarget(readGate(copiedGates, "test"), legacyTargetID)

	explicitGates := readGates(explicitProjectID)
	assertTarget(readGate(explicitGates, "test"), explicitTargetID)
	copiedDraft := readGate(copiedGates, "draft")
	explicitDraft := readGate(explicitGates, "draft")
	if copiedDraft["mode"] == nil || string(copiedDraft["mode"]) != `"human"` {
		t.Fatalf("migration changed non-test gate on copied project: %s", copiedGates["draft"])
	}
	if copiedTest := readGate(copiedGates, "test"); copiedTest["mode"] == nil || string(copiedTest["mode"]) != `"human"` {
		t.Fatalf("migration changed existing test gate settings: %s", copiedGates["test"])
	}
	if explicitDraft["mode"] == nil || string(explicitDraft["mode"]) != `"human"` {
		t.Fatalf("migration changed non-test gate on explicit project: %s", explicitGates["draft"])
	}

	noDefaultGates := readGates(noDefaultProjectID)
	if _, exists := readGate(noDefaultGates, "test")["deploy_target_id"]; exists {
		t.Fatalf("migration added test gate target without a legacy default: %s", noDefaultGates["test"])
	}
	if len(noDefaultGates) != 2 || noDefaultGates["draft"] == nil {
		t.Fatalf("migration changed transition gates without a legacy default: %v", noDefaultGates)
	}
	noDefaultTest := readGate(noDefaultGates, "test")
	if string(noDefaultTest["mode"]) != `"human"` || string(readGate(noDefaultGates, "draft")["mode"]) != `"human"` {
		t.Fatalf("migration changed gate contents without a legacy default: %v", noDefaultGates)
	}
}

func TestProjectStorageRejectsMissingTestGateDeployTargets(t *testing.T) {
	ctx := context.Background()
	poolCfg, _ := openIsolatedStorageTestSchema(t, nil)
	store, err := OpenWithPoolConfig(ctx, poolCfg)
	if err != nil {
		t.Fatalf("open isolated test store: %v", err)
	}
	defer store.Close()

	missingTargetID := "00000000-0000-0000-0000-000000000099"
	missingGate := map[board.Stage]board.TransitionGate{
		board.StageTest: {Mode: board.GateModeHuman, DeployTargetID: &missingTargetID},
	}
	if _, err := store.CreateProject(ctx, board.ProjectInput{
		Name:            "InvalidCreate",
		TransitionGates: missingGate,
	}); !errors.Is(err, board.ErrInvalidInput) {
		t.Fatalf("CreateProject error = %v, want ErrInvalidInput for missing test-gate target", err)
	}

	project, err := store.CreateProject(ctx, board.ProjectInput{Name: "ValidProject"})
	if err != nil {
		t.Fatalf("create project for update validation: %v", err)
	}
	if _, err := store.UpdateProject(ctx, project.ID, board.UpdateProjectInput{TransitionGates: &missingGate}); !errors.Is(err, board.ErrInvalidInput) {
		t.Fatalf("UpdateProject error = %v, want ErrInvalidInput for missing test-gate target", err)
	}
}

func TestMigration0009CopiesProjectDefaultTargetAndReportsConflicts(t *testing.T) {
	ctx := context.Background()
	var notices []string
	poolCfg, _ := openIsolatedStorageTestSchema(t, func(_ *pgconn.PgConn, n *pgconn.Notice) {
		notices = append(notices, n.Message)
	})

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		t.Fatalf("connect isolated schema: %v", err)
	}
	defer pool.Close()

	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		t.Fatalf("read embedded migrations: %v", err)
	}
	var sqlFiles []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			sqlFiles = append(sqlFiles, e.Name())
		}
	}
	sort.Strings(sqlFiles)

	if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}

	// 1. Apply migrations 0001..0008 (pre-project-deployment-config schema).
	var mig0009SQL string
	for _, name := range sqlFiles {
		raw, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatalf("read migration %s: %v", name, err)
		}
		if strings.HasPrefix(name, "0009_") {
			mig0009SQL = string(raw)
			break
		}
		if _, err := pool.Exec(ctx, string(raw)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, name); err != nil {
			t.Fatalf("record %s: %v", name, err)
		}
	}
	if mig0009SQL == "" {
		t.Fatal("0009 migration not found")
	}

	// 2. Seed legacy board, column, deploy targets, projects, and tickets (including a conflict).
	var boardID, colID, dtAID, dtBID, projWithDefaultID, projNoDefaultID, conflictTicketID, matchingTicketID string
	if err := pool.QueryRow(ctx, `INSERT INTO boards (name) VALUES ('Default') RETURNING id`).Scan(&boardID); err != nil {
		t.Fatalf("seed board: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO columns (board_id, stage_key, name, position) VALUES ($1, 'draft', 'Draft', 0) RETURNING id`, boardID).Scan(&colID); err != nil {
		t.Fatalf("seed column: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO deploy_targets (name, target_type, config, instructions, require_confirmation, allowed_secrets)
		 VALUES ('prod-ssh', 'ssh', '{"host":"10.0.0.10","user":"deploy"}'::jsonb, 'deploy prod', true, '["prod-ssh-key"]'::jsonb) RETURNING id`,
	).Scan(&dtAID); err != nil {
		t.Fatalf("seed dtA: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO deploy_targets (name, target_type, config, instructions, require_confirmation, allowed_secrets)
		 VALUES ('staging-ssh', 'ssh', '{"host":"10.0.0.20"}'::jsonb, 'deploy staging', false, '[]'::jsonb) RETURNING id`,
	).Scan(&dtBID); err != nil {
		t.Fatalf("seed dtB: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO projects (name, repository, default_deploy_target_id) VALUES ('ProjWithDefault', '/tmp/r1', $1) RETURNING id`,
		dtAID,
	).Scan(&projWithDefaultID); err != nil {
		t.Fatalf("seed projWithDefault: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO projects (name, repository) VALUES ('ProjNoDefault', '/tmp/r2') RETURNING id`,
	).Scan(&projNoDefaultID); err != nil {
		t.Fatalf("seed projNoDefault: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO tickets (board_id, column_id, project_id, deploy_target_id, title) VALUES ($1, $2, $3, $4, 'Conflicting ticket') RETURNING id`,
		boardID, colID, projWithDefaultID, dtBID,
	).Scan(&conflictTicketID); err != nil {
		t.Fatalf("seed conflictTicket: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO tickets (board_id, column_id, project_id, deploy_target_id, title) VALUES ($1, $2, $3, $4, 'Matching ticket') RETURNING id`,
		boardID, colID, projWithDefaultID, dtAID,
	).Scan(&matchingTicketID); err != nil {
		t.Fatalf("seed matchingTicket: %v", err)
	}

	// 3. Apply 0009 migration and verify copy, NULL preservation, conflict NOTICE, and legacy preservation.
	if _, err := pool.Exec(ctx, mig0009SQL); err != nil {
		t.Fatalf("apply 0009 migration: %v", err)
	}

	var copiedRaw []byte
	if err := pool.QueryRow(ctx, `SELECT deployment_config FROM projects WHERE id = $1`, projWithDefaultID).Scan(&copiedRaw); err != nil {
		t.Fatalf("read copied deployment_config: %v", err)
	}
	var copied board.ProjectDeploymentConfig
	if err := json.Unmarshal(copiedRaw, &copied); err != nil {
		t.Fatalf("decode copied deployment_config %s: %v", copiedRaw, err)
	}
	if copied.TargetType != board.DeployTargetSSH || copied.Config["host"] != "10.0.0.10" || copied.Instructions != "deploy prod" ||
		copied.RequireConfirmation == nil || !*copied.RequireConfirmation || len(copied.AllowedSecrets) != 1 || copied.AllowedSecrets[0] != "prod-ssh-key" {
		t.Fatalf("unexpected copied deployment_config: %+v", copied)
	}

	var nullRaw []byte
	if err := pool.QueryRow(ctx, `SELECT deployment_config FROM projects WHERE id = $1`, projNoDefaultID).Scan(&nullRaw); err != nil {
		t.Fatalf("read null deployment_config: %v", err)
	}
	if len(nullRaw) != 0 {
		t.Fatalf("expected project without default target to keep deployment_config NULL, got %s", nullRaw)
	}

	// Conflict NOTICE reported and historical ticket/deploy_target rows untouched.
	foundConflictNotice := false
	for _, msg := range notices {
		if strings.Contains(msg, "1 project(s) have ticket deploy-target overrides that differ from their project default") {
			foundConflictNotice = true
			break
		}
	}
	if !foundConflictNotice {
		t.Fatalf("expected migration conflict NOTICE, got notices: %v", notices)
	}
	var preservedTicketDT string
	if err := pool.QueryRow(ctx, `SELECT deploy_target_id FROM tickets WHERE id = $1`, conflictTicketID).Scan(&preservedTicketDT); err != nil || preservedTicketDT != dtBID {
		t.Fatalf("expected conflicting ticket deploy_target_id preserved as %s, got %q err=%v", dtBID, preservedTicketDT, err)
	}

	// 4. Re-running 0009 must NOT overwrite a manually updated deployment_config.
	if _, err := pool.Exec(ctx, `UPDATE projects SET deployment_config = '{"target_type":"docker-host","config":{"host":"10.0.0.99"}}'::jsonb WHERE id = $1`, projWithDefaultID); err != nil {
		t.Fatalf("update project deployment_config: %v", err)
	}
	if _, err := pool.Exec(ctx, mig0009SQL); err != nil {
		t.Fatalf("re-apply 0009 migration: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT deployment_config FROM projects WHERE id = $1`, projWithDefaultID).Scan(&copiedRaw); err != nil {
		t.Fatalf("read re-applied deployment_config: %v", err)
	}
	var afterRerun board.ProjectDeploymentConfig
	_ = json.Unmarshal(copiedRaw, &afterRerun)
	if afterRerun.TargetType != board.DeployTargetDockerHost || afterRerun.Config["host"] != "10.0.0.99" {
		t.Fatalf("re-running 0009 overwrote existing deployment_config: %+v", afterRerun)
	}
}
