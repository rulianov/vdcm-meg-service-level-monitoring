// Package store owns the PostgreSQL schema (embedded goose migrations) and the
// connection pool used by every role.
package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Migrations returns the embedded migration files (used by tests).
func Migrations() embed.FS { return migrationsFS }

func gooseFor(db *sql.DB) (*goose.Provider, error) {
	return goose.NewProvider(goose.DialectPostgres, db, mustSub())
}

// Migrate applies every pending migration. It holds a PostgreSQL advisory lock while it works, so that processes that
// start together (roles split over several processes, a restart that overlaps its predecessor) take turns instead of
// failing halfway through the same migration; the later ones find nothing pending.
func Migrate(ctx context.Context, dsn string) error {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return err
	}
	p, err := goose.NewProvider(goose.DialectPostgres, db, mustSub(), goose.WithSessionLocker(locker))
	if err != nil {
		return err
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}

// Rollback reverts every migration (tests and development only).
func Rollback(ctx context.Context, dsn string) error {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	p, err := gooseFor(db)
	if err != nil {
		return err
	}
	if _, err := p.DownTo(ctx, 0); err != nil {
		return fmt.Errorf("roll back migrations: %w", err)
	}
	return nil
}

// Current returns the highest applied migration version and whether any
// migration is still pending. /readyz uses it.
func Current(ctx context.Context, dsn string) (version int64, pending bool, err error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return 0, false, err
	}
	defer db.Close()
	p, err := gooseFor(db)
	if err != nil {
		return 0, false, err
	}
	version, err = p.GetDBVersion(ctx)
	if err != nil {
		return 0, false, err
	}
	has, err := p.HasPending(ctx)
	return version, has, err
}

// Open creates the connection pool.
func Open(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return pool, nil
}
