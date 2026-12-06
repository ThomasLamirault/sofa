package storage

import (
	"bytes"
	"log"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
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
	poolConfig.ConnConfig.OnNotice(nil, &pgconn.Notice{Message: "SoFA migration: conflict in project Alpha (id-123)"})

	if got := output.String(); !strings.Contains(got, "PostgreSQL NOTICE: SoFA migration: conflict in project Alpha (id-123)") {
		t.Fatalf("notice was not logged with its message, got %q", got)
	}
}
