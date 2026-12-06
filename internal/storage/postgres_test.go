package storage

import (
	"context"
	"os"
	"testing"

	"github.com/ThomasLamirault/SoFa/internal/board"
)

func TestOpenForTestIsolatesSchemas(t *testing.T) {
	dsn := os.Getenv("SOFA_TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://sofa:sofa@127.0.0.1:5432/sofa_test?sslmode=disable"
	}
	ctx := context.Background()

	first, err := OpenForTest(ctx, dsn)
	if err != nil {
		t.Fatalf("open first isolated store: %v", err)
	}
	t.Cleanup(first.Close)

	second, err := OpenForTest(ctx, dsn)
	if err != nil {
		t.Fatalf("open second isolated store: %v", err)
	}
	t.Cleanup(second.Close)

	var firstSchema, secondSchema string
	if err := first.pool.QueryRow(ctx, `SELECT current_schema()`).Scan(&firstSchema); err != nil {
		t.Fatalf("read first schema: %v", err)
	}
	if err := second.pool.QueryRow(ctx, `SELECT current_schema()`).Scan(&secondSchema); err != nil {
		t.Fatalf("read second schema: %v", err)
	}
	if firstSchema == secondSchema {
		t.Fatalf("test stores unexpectedly share schema %q", firstSchema)
	}

	before, err := second.GetDefaultBoard(ctx, board.BoardFilter{})
	if err != nil {
		t.Fatalf("get second store board before reset: %v", err)
	}
	if err := first.ResetForTest(ctx); err != nil {
		t.Fatalf("reset first store: %v", err)
	}
	after, err := second.GetDefaultBoard(ctx, board.BoardFilter{})
	if err != nil {
		t.Fatalf("get second store board after first reset: %v", err)
	}
	if after.ID != before.ID {
		t.Fatalf("resetting first schema changed second store board: before %q, after %q", before.ID, after.ID)
	}
}
