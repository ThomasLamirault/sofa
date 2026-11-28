package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ThomasLamirault/SoFa/internal/board"
	"github.com/jackc/pgx/v5"
)

const settingRepositoriesRoot = "repositories_root"

func (s *Store) GetSettings(ctx context.Context) (board.AppSettings, error) {
	var out board.AppSettings
	err := s.pool.QueryRow(ctx,
		`SELECT value FROM app_settings WHERE key = $1`,
		settingRepositoriesRoot,
	).Scan(&out.RepositoriesRoot)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return board.AppSettings{}, fmt.Errorf("get settings: %w", err)
	}
	return out, nil
}

func (s *Store) UpdateSettings(ctx context.Context, in board.AppSettings) (board.AppSettings, error) {
	root := strings.TrimSpace(in.RepositoriesRoot)
	_, err := s.pool.Exec(ctx,
		`INSERT INTO app_settings (key, value, updated_at)
		 VALUES ($1, $2, now())
		 ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`,
		settingRepositoriesRoot, root,
	)
	if err != nil {
		return board.AppSettings{}, fmt.Errorf("update settings: %w", err)
	}
	return board.AppSettings{RepositoriesRoot: root}, nil
}
