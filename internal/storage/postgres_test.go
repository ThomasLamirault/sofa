package storage

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/url"
	"os"
	"strings"
	"testing"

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

func TestResetForTestAllowsTestDatabase(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	defer store.Close()

	if err := store.ResetForTest(ctx); err != nil {
		t.Fatalf("expected ResetForTest on test database to succeed, got: %v", err)
	}
}
