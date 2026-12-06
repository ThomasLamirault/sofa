package server_test

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/storage"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const asyncTestTimeout = 30 * time.Second

var testSchemaSequence atomic.Uint64

func openTestStore(t *testing.T) *storage.Store {
	t.Helper()

	dsn := os.Getenv("SOFA_TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://sofa:sofa@127.0.0.1:5432/sofa_test?sslmode=disable"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}

	// A separate schema prevents this test's ResetForTest calls from interfering
	// with another test process using the same SOFA_TEST_DATABASE_URL.
	schema := fmt.Sprintf("sofa_test_%d_%d_%d", os.Getpid(), time.Now().UnixNano(), testSchemaSequence.Add(1))
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		_ = admin.Close(context.Background())
		t.Fatalf("create test schema %q: %v", schema, err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, err := admin.Exec(cleanupCtx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
			t.Errorf("drop test schema %q: %v", schema, err)
		}
		if err := admin.Close(cleanupCtx); err != nil {
			t.Errorf("close test database connection: %v", err)
		}
	})

	poolConfig, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse test database config: %v", err)
	}
	poolConfig.ConnConfig.RuntimeParams["search_path"] = schema

	store, err := storage.OpenWithPoolConfig(ctx, poolConfig)
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(store.Close)
	if err := store.ResetForTest(ctx); err != nil {
		t.Fatalf("reset test store: %v", err)
	}
	return store
}

func waitForTestCondition(t *testing.T, description string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(asyncTestTimeout)
	for {
		if condition() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", description)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
