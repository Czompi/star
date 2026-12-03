package database

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/tubblelive/star/migrations"
)

var preservedTables = []string{"backup_settings", "backup_jobs"}

var errOutsideTransaction = errors.New("it has to run outside of a transaction, which restoring a backup can't do")

var identifierPattern = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
var partitionBoundPattern = regexp.MustCompile(`^(DEFAULT|FOR VALUES FROM \('[0-9 :.+-]+'\) TO \('[0-9 :.+-]+'\))$`)

type DumpTable struct {
	Name    string   `json:"name" db:"name"`
	Columns []string `json:"columns" db:"columns"`
}

type DumpPartition struct {
	Name   string `json:"name" db:"name"`
	Parent string `json:"parent" db:"parent"`
	Bound  string `json:"bound" db:"bound"`
}

type DumpSchema struct {
	Version    int64           `json:"version"`
	Tables     []DumpTable     `json:"tables"`
	Partitions []DumpPartition `json:"partitions"`
}

type DumpSink interface {
	Schema(schema DumpSchema) error
	Table(table DumpTable) (io.WriteCloser, error)
}

type LoadSource interface {
	Next() (*DumpTable, io.Reader, error)
	Loaded(table DumpTable, rows int64) error
	Verify() error
}

type session struct {
	conn *sql.Conn
	tx   *sql.Tx
}

type foreignKey struct {
	Owner      string `db:"owner"`
	Name       string `db:"name"`
	Definition string `db:"definition"`
}

type secondaryIndex struct {
	Name       string `db:"name"`
	Definition string `db:"definition"`
}

type ownedSequence struct {
	Sequence string `db:"sequence"`
	Owner    string `db:"owner"`
	Column   string `db:"column"`
}

type preservedTable struct {
	table DumpTable
	rows  bytes.Buffer
}

func quote(name string) string {
	return pgx.Identifier{name}.Sanitize()
}

func columnList(columns []string) string {
	quoted := make([]string, len(columns))
	for idx, column := range columns {
		quoted[idx] = quote(column)
	}

	return strings.Join(quoted, ", ")
}

func (db *Database) openSession(ctx context.Context, options *sql.TxOptions) (*session, error) {
	conn, err := db.db.Conn(ctx)
	if err != nil {
		return nil, err
	}

	tx, err := conn.BeginTx(ctx, options)
	if err != nil {
		return nil, errors.Join(err, conn.Close())
	}

	return &session{conn: conn, tx: tx}, nil
}

func (s *session) close() {
	s.tx.Rollback()
	s.conn.Close()
}

func (s *session) raw(fn func(conn *pgx.Conn) error) error {
	return s.conn.Raw(func(driverConn any) error {
		return fn(driverConn.(*stdlib.Conn).Conn())
	})
}

func embeddedMigrations(target int64) (goose.Migrations, error) {
	goose.SetBaseFS(migrations.Filesystem)
	return goose.CollectMigrations(".", 0, target)
}

func LatestSchemaVersion() (int64, error) {
	available, err := embeddedMigrations(goose.MaxVersion)
	if err != nil {
		return 0, err
	}

	last, err := available.Last()
	if err != nil {
		return 0, err
	}

	return last.Version, nil
}

func migrationsUpTo(version int64) (goose.Migrations, error) {
	available, err := embeddedMigrations(version)
	if err != nil {
		return nil, err
	}

	last, err := available.Last()
	if err != nil || last.Version != version {
		return nil, fmt.Errorf("schema version %d is not known to this version of Star", version)
	}

	return available, nil
}

func replay(ctx context.Context, session *session, steps goose.Migrations) error {
	for _, step := range steps {
		if err := apply(ctx, session, step); err != nil {
			return fmt.Errorf("migration %d: %w", step.Version, err)
		}
	}

	return nil
}

func apply(ctx context.Context, session *session, step *goose.Migration) error {
	if filepath.Ext(step.Source) != ".sql" {
		switch {
		case step.UpFnNoTxContext != nil:
			return errOutsideTransaction
		case step.UpFnContext != nil:
			return step.UpFnContext(ctx, session.tx)
		default:
			return nil
		}
	}

	source, err := fs.ReadFile(migrations.Filesystem, step.Source)
	if err != nil {
		return err
	}

	if bytes.Contains(source, []byte("-- +goose NO TRANSACTION")) {
		return errOutsideTransaction
	}

	_, up, found := strings.Cut(string(source), "-- +goose Up")
	if !found {
		return errors.New("it has no up section")
	}

	up, _, _ = strings.Cut(up, "-- +goose Down")
	return session.raw(func(conn *pgx.Conn) error {
		_, err := conn.PgConn().Exec(ctx, up).ReadAll()
		return err
	})
}

func catalogTables(ctx context.Context, conn *pgx.Conn) ([]DumpTable, error) {
	rows, err := conn.Query(
		ctx,
		`
		SELECT class.relname AS name, array_agg(attribute.attname::text ORDER BY attribute.attnum) AS columns
		FROM pg_class class
		JOIN pg_attribute attribute ON attribute.attrelid = class.oid
		WHERE class.relnamespace = 'public'::regnamespace AND class.relkind IN ('r', 'p') AND NOT class.relispartition
			AND class.relname <> 'migrations' AND attribute.attnum > 0 AND NOT attribute.attisdropped AND attribute.attgenerated = ''
		GROUP BY class.relname
		ORDER BY class.relname
		`,
	)

	if err != nil {
		return nil, err
	}

	return pgx.CollectRows(rows, pgx.RowToStructByName[DumpTable])
}

func catalogPartitions(ctx context.Context, conn *pgx.Conn) ([]DumpPartition, error) {
	rows, err := conn.Query(
		ctx,
		`
		SELECT child.relname AS name, parent.relname AS parent, pg_get_expr(child.relpartbound, child.oid) AS bound
		FROM pg_inherits inherits
		JOIN pg_class child ON child.oid = inherits.inhrelid
		JOIN pg_class parent ON parent.oid = inherits.inhparent
		WHERE child.relnamespace = 'public'::regnamespace AND child.relispartition AND child.relkind IN ('r', 'p')
		ORDER BY child.relname
		`,
	)

	if err != nil {
		return nil, err
	}

	return pgx.CollectRows(rows, pgx.RowToStructByName[DumpPartition])
}

func readSchema(ctx context.Context, conn *pgx.Conn) (DumpSchema, error) {
	schema := DumpSchema{}

	err := conn.QueryRow(ctx, `SELECT COALESCE(MAX(version_id), 0) FROM migrations WHERE is_applied`).Scan(&schema.Version)
	if err != nil {
		return schema, err
	}

	tables, err := catalogTables(ctx, conn)
	if err != nil {
		return schema, err
	}

	schema.Tables = slices.DeleteFunc(tables, func(table DumpTable) bool {
		return slices.Contains(preservedTables, table.Name)
	})

	schema.Partitions, err = catalogPartitions(ctx, conn)
	return schema, err
}

func (db *Database) Dump(ctx context.Context, sink DumpSink) error {
	session, err := db.openSession(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return err
	}

	defer session.close()

	err = session.raw(func(conn *pgx.Conn) error {
		schema, err := readSchema(ctx, conn)
		if err != nil {
			return fmt.Errorf("failed to read the database schema: %w", err)
		}

		if err := sink.Schema(schema); err != nil {
			return err
		}

		for _, table := range schema.Tables {
			if err := dumpTable(ctx, conn, sink, table); err != nil {
				return fmt.Errorf("failed to dump %s: %w", table.Name, err)
			}
		}

		return nil
	})

	if err != nil {
		return err
	}

	return session.tx.Commit()
}

func dumpTable(ctx context.Context, conn *pgx.Conn, sink DumpSink, table DumpTable) error {
	writer, err := sink.Table(table)
	if err != nil {
		return err
	}

	_, err = conn.PgConn().CopyTo(
		ctx,
		writer,
		`COPY (SELECT `+columnList(table.Columns)+` FROM `+quote(table.Name)+`) TO STDOUT`,
	)

	return errors.Join(err, writer.Close())
}

func (db *Database) Load(ctx context.Context, schema DumpSchema, source LoadSource) error {
	steps, err := migrationsUpTo(schema.Version)
	if err != nil {
		return err
	}

	session, err := db.openSession(ctx, nil)
	if err != nil {
		return err
	}

	defer session.close()

	preserved := []*preservedTable{}
	err = session.raw(func(conn *pgx.Conn) error {
		if _, err := conn.Exec(ctx, `SET LOCAL maintenance_work_mem = '256MB'`); err != nil {
			return err
		}

		kept, err := preserveTables(ctx, conn)
		if err != nil {
			return fmt.Errorf("failed to keep the backup tables: %w", err)
		}

		preserved = kept
		return dropTables(ctx, conn)
	})

	if err != nil {
		return err
	}

	if err := replay(ctx, session, steps); err != nil {
		return fmt.Errorf("failed to rebuild the schema: %w", err)
	}

	err = session.raw(func(conn *pgx.Conn) error {
		return loadData(ctx, conn, schema, source, steps, preserved)
	})

	if err != nil {
		return err
	}

	if err := session.tx.Commit(); err != nil {
		return err
	}

	return db.saveSchema(ctx)
}

func loadData(ctx context.Context, conn *pgx.Conn, schema DumpSchema, source LoadSource, steps goose.Migrations, preserved []*preservedTable) error {
	versions := make([]int64, len(steps))
	for idx, step := range steps {
		versions[idx] = step.Version
	}

	_, err := conn.Exec(ctx, `INSERT INTO migrations (version_id, is_applied) SELECT unnest($1::BIGINT[]), TRUE`, versions)
	if err != nil {
		return fmt.Errorf("failed to record the migrations: %w", err)
	}

	if err := createPartitions(ctx, conn, schema.Partitions); err != nil {
		return fmt.Errorf("failed to create partitions: %w", err)
	}

	constraints, err := dropForeignKeys(ctx, conn)
	if err != nil {
		return fmt.Errorf("failed to drop foreign keys: %w", err)
	}

	if err := truncateTables(ctx, conn); err != nil {
		return fmt.Errorf("failed to clear the seeded tables: %w", err)
	}

	indexes, err := dropIndexes(ctx, conn)
	if err != nil {
		return fmt.Errorf("failed to drop indexes: %w", err)
	}

	if err := loadTables(ctx, conn, schema, source); err != nil {
		return err
	}

	if err := restorePreserved(ctx, conn, preserved); err != nil {
		return fmt.Errorf("failed to restore the backup tables: %w", err)
	}

	if err := createIndexes(ctx, conn, indexes); err != nil {
		return fmt.Errorf("failed to rebuild indexes: %w", err)
	}

	if err := addForeignKeys(ctx, conn, constraints); err != nil {
		return fmt.Errorf("the backup violates a foreign key: %w", err)
	}

	if err := resetSequences(ctx, conn); err != nil {
		return fmt.Errorf("failed to reset sequences: %w", err)
	}

	return source.Verify()
}

func preserveTables(ctx context.Context, conn *pgx.Conn) ([]*preservedTable, error) {
	tables, err := catalogTables(ctx, conn)
	if err != nil {
		return nil, err
	}

	preserved := []*preservedTable{}
	for _, table := range tables {
		if !slices.Contains(preservedTables, table.Name) {
			continue
		}

		kept := &preservedTable{table: table}
		_, err := conn.PgConn().CopyTo(
			ctx,
			&kept.rows,
			`COPY `+quote(table.Name)+` (`+columnList(table.Columns)+`) TO STDOUT`,
		)

		if err != nil {
			return nil, err
		}

		preserved = append(preserved, kept)
	}

	return preserved, nil
}

func restorePreserved(ctx context.Context, conn *pgx.Conn, preserved []*preservedTable) error {
	for _, kept := range preserved {
		_, err := conn.PgConn().CopyFrom(
			ctx,
			&kept.rows,
			`COPY `+quote(kept.table.Name)+` (`+columnList(kept.table.Columns)+`) FROM STDIN`,
		)

		if err != nil {
			return fmt.Errorf("%s: %w", kept.table.Name, err)
		}
	}

	return nil
}

func tableList(ctx context.Context, conn *pgx.Conn) (string, error) {
	tables, err := catalogTables(ctx, conn)
	if err != nil {
		return "", err
	}

	names := make([]string, len(tables))
	for idx, table := range tables {
		names[idx] = quote(table.Name)
	}

	return strings.Join(names, ", "), nil
}

func dropTables(ctx context.Context, conn *pgx.Conn) error {
	tables, err := tableList(ctx, conn)
	if err != nil {
		return err
	}

	if tables != "" {
		if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS `+tables+` CASCADE`); err != nil {
			return fmt.Errorf("failed to drop the current tables: %w", err)
		}
	}

	_, err = conn.Exec(ctx, `DELETE FROM migrations WHERE version_id > 0`)
	return err
}

func createPartitions(ctx context.Context, conn *pgx.Conn, partitions []DumpPartition) error {
	for _, partition := range partitions {
		valid := identifierPattern.MatchString(partition.Name) &&
			identifierPattern.MatchString(partition.Parent) &&
			partitionBoundPattern.MatchString(partition.Bound)

		if !valid {
			return fmt.Errorf("partition %q has an unexpected definition", partition.Name)
		}

		_, err := conn.Exec(
			ctx,
			`CREATE TABLE IF NOT EXISTS `+quote(partition.Name)+` PARTITION OF `+quote(partition.Parent)+` `+partition.Bound,
		)

		if err != nil {
			return fmt.Errorf("%s: %w", partition.Name, err)
		}
	}

	return nil
}

func dropForeignKeys(ctx context.Context, conn *pgx.Conn) ([]foreignKey, error) {
	rows, err := conn.Query(
		ctx,
		`
		SELECT class.relname AS owner, constraints.conname AS name, pg_get_constraintdef(constraints.oid) AS definition
		FROM pg_constraint constraints
		JOIN pg_class class ON class.oid = constraints.conrelid
		WHERE constraints.contype = 'f' AND constraints.connamespace = 'public'::regnamespace AND constraints.conparentid = 0
		ORDER BY class.relname, constraints.conname
		`,
	)

	if err != nil {
		return nil, err
	}

	constraints, err := pgx.CollectRows(rows, pgx.RowToStructByName[foreignKey])
	if err != nil {
		return nil, err
	}

	for _, constraint := range constraints {
		if _, err := conn.Exec(ctx, `ALTER TABLE `+quote(constraint.Owner)+` DROP CONSTRAINT `+quote(constraint.Name)); err != nil {
			return nil, err
		}
	}

	return constraints, nil
}

func dropIndexes(ctx context.Context, conn *pgx.Conn) ([]secondaryIndex, error) {
	rows, err := conn.Query(
		ctx,
		`
		SELECT class.relname AS name, pg_get_indexdef(index.indexrelid) AS definition
		FROM pg_index index
		JOIN pg_class class ON class.oid = index.indexrelid
		JOIN pg_class owner ON owner.oid = index.indrelid
		WHERE owner.relnamespace = 'public'::regnamespace AND owner.relname <> 'migrations' AND NOT owner.relispartition
			AND NOT EXISTS (SELECT 1 FROM pg_constraint constraints WHERE constraints.conindid = index.indexrelid)
		ORDER BY class.relname
		`,
	)

	if err != nil {
		return nil, err
	}

	indexes, err := pgx.CollectRows(rows, pgx.RowToStructByName[secondaryIndex])
	if err != nil {
		return nil, err
	}

	for _, index := range indexes {
		if _, err := conn.Exec(ctx, `DROP INDEX `+quote(index.Name)); err != nil {
			return nil, err
		}
	}

	return indexes, nil
}

func createIndexes(ctx context.Context, conn *pgx.Conn, indexes []secondaryIndex) error {
	for _, index := range indexes {
		if _, err := conn.Exec(ctx, strings.Replace(index.Definition, " ON ONLY ", " ON ", 1)); err != nil {
			return fmt.Errorf("%s: %w", index.Name, err)
		}
	}

	return nil
}

func addForeignKeys(ctx context.Context, conn *pgx.Conn, constraints []foreignKey) error {
	for _, constraint := range constraints {
		_, err := conn.Exec(
			ctx,
			`ALTER TABLE `+quote(constraint.Owner)+` ADD CONSTRAINT `+quote(constraint.Name)+` `+constraint.Definition,
		)

		if err != nil {
			return fmt.Errorf("%s.%s: %w", constraint.Owner, constraint.Name, err)
		}
	}

	return nil
}

func truncateTables(ctx context.Context, conn *pgx.Conn) error {
	tables, err := tableList(ctx, conn)
	if err != nil {
		return err
	}

	_, err = conn.Exec(ctx, `TRUNCATE `+tables)
	return err
}

func loadTables(ctx context.Context, conn *pgx.Conn, schema DumpSchema, source LoadSource) error {
	for {
		table, reader, err := source.Next()
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}

		known := slices.ContainsFunc(schema.Tables, func(candidate DumpTable) bool {
			return candidate.Name == table.Name && slices.Equal(candidate.Columns, table.Columns)
		})

		if !known {
			return fmt.Errorf("the backup contains data for %q, which is not part of its manifest", table.Name)
		}

		tag, err := conn.PgConn().CopyFrom(
			ctx,
			reader,
			`COPY `+quote(table.Name)+` (`+columnList(table.Columns)+`) FROM STDIN`,
		)

		if err != nil {
			return fmt.Errorf("failed to load %s: %w", table.Name, err)
		}

		if err := source.Loaded(*table, tag.RowsAffected()); err != nil {
			return err
		}
	}
}

func resetSequences(ctx context.Context, conn *pgx.Conn) error {
	rows, err := conn.Query(
		ctx,
		`
		SELECT sequence.relname AS sequence, owner.relname AS owner, attribute.attname AS column
		FROM pg_depend depend
		JOIN pg_class sequence ON sequence.oid = depend.objid AND sequence.relkind = 'S'
		JOIN pg_class owner ON owner.oid = depend.refobjid
		JOIN pg_attribute attribute ON attribute.attrelid = owner.oid AND attribute.attnum = depend.refobjsubid
		WHERE depend.deptype IN ('a', 'i') AND sequence.relnamespace = 'public'::regnamespace AND owner.relname <> 'migrations'
		`,
	)

	if err != nil {
		return err
	}

	sequences, err := pgx.CollectRows(rows, pgx.RowToStructByName[ownedSequence])
	if err != nil {
		return err
	}

	for _, sequence := range sequences {
		_, err := conn.Exec(
			ctx,
			`SELECT setval($1::regclass, COALESCE((SELECT MAX(`+quote(sequence.Column)+`) FROM `+quote(sequence.Owner)+`), 0) + 1, FALSE)`,
			quote(sequence.Sequence),
		)

		if err != nil {
			return err
		}
	}

	return nil
}
