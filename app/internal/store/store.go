// Package store owns orr's PostgreSQL database: the schema, its migrations, and
// the row types shared with the application.
package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// connectTimeout bounds the initial ping so a wrong host or a database that is
// not up yet fails fast instead of hanging serve's startup.
const connectTimeout = 15 * time.Second

// Store is the process-wide handle on orr's database.
type Store struct {
	db *sql.DB
	// salt turns an API key into a stable, non-reversible id. It is generated
	// once per install and never leaves the database.
	salt string
}

// Open connects to the database, applies pending migrations, and returns the
// handle. dsn is a PostgreSQL connection string (libpq/pgx URL or keyword form).
func Open(dsn string) (*Store, error) {
	db, err := open(dsn)
	if err != nil {
		return nil, err
	}
	return finish(db)
}

func open(dsn string) (*sql.DB, error) {
	if dsn == "" {
		return nil, fmt.Errorf("database connection string is empty")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	db := stdlib.OpenDB(*cfg)
	// A modest pool: the proxy saves each key's stats in one transaction and the
	// whole-table replaces are short, so a handful of connections covers the
	// dashboard reads that overlap a save.
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(time.Hour)
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("connect database: %w", err)
	}
	return db, nil
}

// finish migrates and prepares an open pool for Open.
func finish(db *sql.DB) (*Store, error) {
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	salt, err := ensureSalt(db)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("prepare database: %w", err)
	}
	return &Store{db: db, salt: salt}, nil
}

// Close releases the database handle.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}
