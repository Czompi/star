package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/tubblelive/star/internal/config"
	"github.com/tubblelive/star/migrations"
	"github.com/vinovest/sqlx"
)

var alphabet = []rune("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz")

type Database struct {
	config   *config.Config
	pool     *pgxpool.Pool
	db       *sqlx.DB
	reporter *tamperReporter
}

func (db *Database) DB() *sqlx.DB {
	return db.db
}

func (db *Database) Close() {
	db.db.Close()
	db.pool.Close()
}

func Connect(ctx context.Context, config *config.Config) (*Database, error) {
	var err error

	cfg, err := pgxpool.ParseConfig(config.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("failed to parse database url: %w", err)
	}

	cfg.MaxConns = 25
	cfg.MinConns = 5
	cfg.MaxConnLifetime = time.Minute * 5

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	timeout, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	if err := pool.Ping(timeout); err != nil {
		return nil, fmt.Errorf("failed to ping database: %w", err)
	}

	nativeDB := sql.OpenDB(stdlib.GetPoolConnector(pool))
	sqlx := sqlx.NewDb(nativeDB, "pgx")

	return &Database{
		config:   config,
		pool:     pool,
		db:       sqlx,
		reporter: newTamperReporter(),
	}, nil
}

func openMigrations(pool *Database) (*sql.DB, error) {
	goose.SetBaseFS(migrations.Filesystem)
	goose.SetTableName("migrations")
	goose.SetLogger(goose.NopLogger())

	if err := goose.SetDialect("postgres"); err != nil {
		return nil, err
	}

	return sql.OpenDB(stdlib.GetPoolConnector(pool.pool)), nil
}

func (db *Database) hasPendingMigrations() (bool, error) {
	conn, err := openMigrations(db)
	if err != nil {
		return false, err
	}

	defer conn.Close()

	current, err := goose.GetDBVersion(conn)
	if err != nil {
		return false, err
	}

	available, err := goose.CollectMigrations(".", 0, goose.MaxVersion)
	if err != nil {
		return false, err
	}

	last, err := available.Last()
	if err != nil {
		return false, err
	}

	return last.Version > current, nil
}

func Migrate(pool *Database) (bool, error) {
	db, err := openMigrations(pool)
	if err != nil {
		return false, err
	}

	defer db.Close()

	before, err := goose.GetDBVersion(db)
	if err != nil {
		return false, err
	}

	if err := goose.Up(db, "."); err != nil && !errors.Is(err, goose.ErrAlreadyApplied) {
		return false, err
	}

	after, err := goose.GetDBVersion(db)
	return after != before, err
}

func (db *Database) Prepare(ctx context.Context) error {
	preflight, err := db.PrepareIntegrity(ctx)
	if err != nil {
		return fmt.Errorf("the database failed its integrity checks: %w", err)
	}

	migrated, err := Migrate(db)
	if err != nil {
		return fmt.Errorf("failed to migrate the database: %w", err)
	}

	if err := db.EnsureIntegrity(ctx, migrated, preflight); err != nil {
		return fmt.Errorf("failed to verify database integrity: %w", err)
	}

	go db.Reencrypt(context.WithoutCancel(ctx))
	return nil
}

func (db *Database) ResetConnections() {
	db.db.SetMaxIdleConns(0)
	db.db.SetMaxIdleConns(2)
	db.pool.Reset()
}

func (db *Database) TryLock(ctx context.Context, name string) (func(), bool, error) {
	conn, err := db.pool.Acquire(ctx)
	if err != nil {
		return nil, false, err
	}

	locked := false
	err = conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtext($1))`, name).Scan(&locked)

	if err != nil || !locked {
		conn.Release()
		return nil, false, err
	}

	release := func() {
		if _, err := conn.Exec(context.Background(), `SELECT pg_advisory_unlock(hashtext($1))`, name); err != nil {
			slog.Warn("failed to release advisory lock", "name", name, "err", err)
		}

		conn.Release()
	}

	return release, true, nil
}

func (db *Database) WarnInsecureRole(ctx context.Context) {
	superuser, err := sqlx.OneContext[bool](ctx, db.DB(), `SELECT rolsuper FROM pg_roles WHERE rolname = current_user`)
	if err != nil {
		slog.Warn("unable to inspect the database role", "err", err)
		return
	}

	if superuser {
		slog.Warn("star is connected to the database as a superuser, use a dedicated role that only owns the star database")
	}
}

// CreateID creates a random ID of the given kind. This is not cryptographically secure.
func CreateID(kind string) string {
	b := make([]rune, 16)
	for i := range b {
		b[i] = alphabet[rand.Intn(len(alphabet))]
	}

	return fmt.Sprintf("%s_%s", kind, string(b))
}

var ErrDuplicate = errors.New("a record with the same unique value already exists")

func duplicate(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrDuplicate
	}

	return err
}
