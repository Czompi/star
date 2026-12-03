package database

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/tubblelive/star/internal/backup/storage"
	"github.com/tubblelive/star/internal/tampering"
)

const BackupJobKey = "bkp"

type BackupJobKind string
type BackupTrigger string
type BackupStatus string

const (
	BackupJobKindBackup  BackupJobKind = "backup"
	BackupJobKindRestore BackupJobKind = "restore"

	BackupTriggerSchedule   BackupTrigger = "schedule"
	BackupTriggerManual     BackupTrigger = "manual"
	BackupTriggerPreRestore BackupTrigger = "pre_restore"
	BackupTriggerImported   BackupTrigger = "imported"

	BackupStatusRunning   BackupStatus = "running"
	BackupStatusSucceeded BackupStatus = "succeeded"
	BackupStatusFailed    BackupStatus = "failed"
)

var ErrBackupSettingsTampered = errors.New("the stored backup settings failed their integrity check")

type BackupSettings struct {
	tampering.Seal
	ID             int              `json:"-"`
	Provider       storage.Provider `json:"provider"`
	S3Endpoint     string           `json:"s3_endpoint" db:"s3_endpoint"`
	S3Region       string           `json:"s3_region" db:"s3_region"`
	S3Bucket       string           `json:"s3_bucket" db:"s3_bucket"`
	S3Prefix       string           `json:"s3_prefix" db:"s3_prefix"`
	S3AccessKey    string           `json:"s3_access_key" db:"s3_access_key"`
	S3SecretKey    string           `json:"-" db:"s3_secret_key"`
	S3PathStyle    bool             `json:"s3_path_style" db:"s3_path_style"`
	ScheduleHours  int              `json:"schedule_hours" db:"schedule_hours"`
	RetentionCount int              `json:"retention_count" db:"retention_count"`
	RetentionDays  int              `json:"retention_days" db:"retention_days"`
	Recipient      string           `json:"recipient"`
	RecoveryKey    string           `json:"-" db:"recovery_key"`
	UpdatedAt      time.Time        `json:"updated_at" db:"updated_at"`
}

func DefaultBackupSettings() *BackupSettings {
	return &BackupSettings{
		ID:             1,
		Provider:       storage.ProviderDisabled,
		ScheduleHours:  24,
		RetentionCount: 14,
	}
}

func (s *BackupSettings) SealTable() string {
	return "backup_settings"
}

func (s *BackupSettings) SealID() string {
	return strconv.Itoa(s.ID)
}

func (s *BackupSettings) StorageConfig() storage.Config {
	return storage.Config{
		Provider:    s.Provider,
		S3Endpoint:  s.S3Endpoint,
		S3Region:    s.S3Region,
		S3Bucket:    s.S3Bucket,
		S3Prefix:    s.S3Prefix,
		S3AccessKey: s.S3AccessKey,
		S3SecretKey: s.S3SecretKey,
		S3PathStyle: s.S3PathStyle,
	}
}

type BackupJob struct {
	ID            string        `json:"id"`
	Kind          BackupJobKind `json:"kind"`
	Trigger       BackupTrigger `json:"trigger"`
	Status        BackupStatus  `json:"status"`
	Provider      string        `json:"provider"`
	ObjectKey     *string       `json:"object_key" db:"object_key"`
	SizeBytes     int64         `json:"size_bytes" db:"size_bytes"`
	DataBytes     int64         `json:"data_bytes" db:"data_bytes"`
	RowCount      int64         `json:"row_count" db:"row_count"`
	SchemaVersion int64         `json:"schema_version" db:"schema_version"`
	KeyID         string        `json:"key_id" db:"key_id"`
	Recipient     string        `json:"recipient"`
	StarVersion   string        `json:"star_version" db:"star_version"`
	SourceID      *string       `json:"source_id" db:"source_id"`
	CreatedBy     *string       `json:"created_by" db:"created_by"`
	Error         *string       `json:"error_message" db:"error"`
	StartedAt     time.Time     `json:"started_at" db:"started_at"`
	FinishedAt    *time.Time    `json:"finished_at" db:"finished_at"`
}

type BackupStats struct {
	StoredCount     int        `json:"stored_count" db:"stored_count"`
	StoredBytes     int64      `json:"stored_bytes" db:"stored_bytes"`
	LastSuccessAt   *time.Time `json:"last_success_at" db:"last_success_at"`
	LastFailureAt   *time.Time `json:"last_failure_at" db:"last_failure_at"`
	FailureStreak   int        `json:"failure_streak" db:"failure_streak"`
	TotalSucceeded  int        `json:"total_succeeded" db:"total_succeeded"`
	TotalFailed     int        `json:"total_failed" db:"total_failed"`
	LastRestoreAt   *time.Time `json:"last_restore_at" db:"last_restore_at"`
	LastRestoreFrom *string    `json:"last_restore_from" db:"last_restore_from"`
}

func (s *BackupSettings) secrets() map[string]*string {
	return map[string]*string{
		"s3_secret_key": &s.S3SecretKey,
	}
}

func (s *BackupSettings) transformSecrets(transform func(value string, context ...string) (string, error)) error {
	for column, secret := range s.secrets() {
		if *secret == "" {
			continue
		}

		transformed, err := transform(*secret, "backup_settings", column, s.SealID())
		if err != nil {
			return err
		}

		*secret = transformed
	}

	return nil
}

func (db *Database) GetBackupSettings(ctx context.Context) (*BackupSettings, error) {
	settings, err := one[BackupSettings](ctx, db, db.DB(), `SELECT * FROM backup_settings WHERE id = 1`)
	if errors.Is(err, sql.ErrNoRows) && db.backupSettingsExist(ctx) {
		return nil, ErrBackupSettingsTampered
	} else if errors.Is(err, sql.ErrNoRows) {
		return DefaultBackupSettings(), nil
	} else if err != nil {
		return nil, err
	}

	if err := settings.transformSecrets(db.config.Keys.Decrypt); err != nil {
		return nil, err
	}

	return &settings, nil
}

func (db *Database) backupSettingsExist(ctx context.Context) bool {
	exists, err := one[bool](ctx, db, db.DB(), `SELECT EXISTS(SELECT 1 FROM backup_settings WHERE id = 1)`)
	if err != nil {
		slog.Error("failed to check if backup settings exist", "err", err)
		return true
	}

	return exists
}

func (db *Database) SaveBackupSettings(ctx context.Context, settings *BackupSettings) error {
	encrypted := *settings
	encrypted.UpdatedAt = time.Now()

	if err := encrypted.transformSecrets(db.config.Keys.Encrypt); err != nil {
		return err
	}

	args := []any{
		encrypted.Provider,
		encrypted.S3Endpoint,
		encrypted.S3Region,
		encrypted.S3Bucket,
		encrypted.S3Prefix,
		encrypted.S3AccessKey,
		encrypted.S3SecretKey,
		encrypted.S3PathStyle,
		encrypted.ScheduleHours,
		encrypted.RetentionCount,
		encrypted.RetentionDays,
		encrypted.Recipient,
		encrypted.RecoveryKey,
		encrypted.UpdatedAt,
	}

	if !db.backupSettingsExist(ctx) {
		return sealedInsert[BackupSettings](
			ctx,
			db,
			db.DB(),
			encrypted.SealID(),
			`
			INSERT INTO backup_settings (
				id, provider, s3_endpoint, s3_region, s3_bucket, s3_prefix, s3_access_key, s3_secret_key,
				s3_path_style, schedule_hours, retention_count, retention_days, recipient, recovery_key, updated_at
			) VALUES (1, $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
			`,
			args...,
		)
	}

	updated, err := sealedUpdate[BackupSettings](
		ctx,
		db,
		db.DB(),
		[]string{encrypted.SealID()},
		`
		UPDATE backup_settings
		SET provider = $1, s3_endpoint = $2, s3_region = $3, s3_bucket = $4, s3_prefix = $5,
			s3_access_key = $6, s3_secret_key = $7, s3_path_style = $8, schedule_hours = $9,
			retention_count = $10, retention_days = $11, recipient = $12, recovery_key = $13, updated_at = $14
		WHERE id::text = ANY($15)
		`,
		args...,
	)

	if err != nil {
		return err
	} else if updated == 0 {
		return ErrBackupSettingsTampered
	}

	return nil
}

func (db *Database) CreateBackupJob(ctx context.Context, job *BackupJob) error {
	_, err := db.DB().ExecContext(
		ctx,
		`
		INSERT INTO backup_jobs (
			id, kind, trigger, status, provider, object_key, size_bytes, data_bytes, row_count, schema_version,
			key_id, recipient, star_version, source_id, created_by, error, started_at, finished_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)
		`,
		job.ID,
		job.Kind,
		job.Trigger,
		job.Status,
		job.Provider,
		job.ObjectKey,
		job.SizeBytes,
		job.DataBytes,
		job.RowCount,
		job.SchemaVersion,
		job.KeyID,
		job.Recipient,
		job.StarVersion,
		job.SourceID,
		job.CreatedBy,
		job.Error,
		job.StartedAt,
		job.FinishedAt,
	)

	return err
}

func (db *Database) UpdateBackupJob(ctx context.Context, job *BackupJob) error {
	_, err := db.DB().ExecContext(
		ctx,
		`
		UPDATE backup_jobs
		SET status = $2, object_key = $3, size_bytes = $4, data_bytes = $5, row_count = $6,
			schema_version = $7, key_id = $8, recipient = $9, error = $10, finished_at = $11
		WHERE id = $1
		`,
		job.ID,
		job.Status,
		job.ObjectKey,
		job.SizeBytes,
		job.DataBytes,
		job.RowCount,
		job.SchemaVersion,
		job.KeyID,
		job.Recipient,
		job.Error,
		job.FinishedAt,
	)

	return err
}

func (db *Database) GetBackupJob(ctx context.Context, id string) *BackupJob {
	job, err := one[BackupJob](ctx, db, db.DB(), `SELECT * FROM backup_jobs WHERE id = $1`, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		slog.Error("failed to get backup job", "err", err)
		return nil
	}

	return &job
}

func (db *Database) GetBackupJobs(ctx context.Context, kind *BackupJobKind, page int, perPage int) ([]BackupJob, error) {
	return list[BackupJob](
		ctx,
		db,
		db.DB(),
		`
		SELECT * FROM backup_jobs
		WHERE $1::text IS NULL OR kind = $1
		ORDER BY started_at DESC, id DESC
		LIMIT $2 OFFSET $3
		`,
		kind,
		perPage,
		(page-1)*perPage,
	)
}

func (db *Database) GetStoredBackups(ctx context.Context) ([]BackupJob, error) {
	return list[BackupJob](
		ctx,
		db,
		db.DB(),
		`
		SELECT * FROM backup_jobs
		WHERE kind = $1 AND status = $2 AND object_key IS NOT NULL
		ORDER BY started_at DESC, id DESC
		`,
		BackupJobKindBackup,
		BackupStatusSucceeded,
	)
}

func (db *Database) GetLatestBackupJob(ctx context.Context) *BackupJob {
	job, err := one[BackupJob](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM backup_jobs WHERE kind = $1 AND trigger <> $2 ORDER BY started_at DESC, id DESC LIMIT 1`,
		BackupJobKindBackup,
		BackupTriggerImported,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		slog.Error("failed to get the latest backup job", "err", err)
		return nil
	}

	return &job
}

func (db *Database) BackupObjectExists(ctx context.Context, objectKey string) (bool, error) {
	return one[bool](ctx, db, db.DB(), `SELECT EXISTS(SELECT 1 FROM backup_jobs WHERE object_key = $1)`, objectKey)
}

func (db *Database) DeleteBackupJob(ctx context.Context, id string) error {
	_, err := db.DB().ExecContext(ctx, `DELETE FROM backup_jobs WHERE id = $1`, id)
	return err
}

func (db *Database) DeleteFailedBackupJobs(ctx context.Context, before time.Time) error {
	_, err := db.DB().ExecContext(
		ctx,
		`DELETE FROM backup_jobs WHERE status = $1 AND started_at < $2`,
		BackupStatusFailed,
		before,
	)

	return err
}

func (db *Database) FailInterruptedBackupJobs(ctx context.Context) error {
	_, err := db.DB().ExecContext(
		ctx,
		`UPDATE backup_jobs SET status = $1, error = $2, finished_at = $3 WHERE status = $4`,
		BackupStatusFailed,
		"Star stopped before this job finished",
		time.Now(),
		BackupStatusRunning,
	)

	return err
}

// this looks bad, but it just kinda collects metrics all in one query, it really isnt too bad
func (db *Database) GetBackupStats(ctx context.Context) (*BackupStats, error) {
	stats, err := one[BackupStats](
		ctx,
		db,
		db.DB(),
		`
		WITH backups AS (
			SELECT * FROM backup_jobs WHERE kind = $1
		), last_success AS (
			SELECT MAX(started_at) AS at FROM backups WHERE status = $2
		)
		SELECT
			(SELECT COUNT(*) FROM backups WHERE status = $2 AND object_key IS NOT NULL) AS stored_count,
			(SELECT COALESCE(SUM(size_bytes), 0) FROM backups WHERE status = $2 AND object_key IS NOT NULL) AS stored_bytes,
			(SELECT at FROM last_success) AS last_success_at,
			(SELECT MAX(started_at) FROM backups WHERE status = $3) AS last_failure_at,
			(
				SELECT COUNT(*) FROM backups
				WHERE status = $3 AND started_at > COALESCE((SELECT at FROM last_success), '-infinity')
			) AS failure_streak,
			(SELECT COUNT(*) FROM backups WHERE status = $2) AS total_succeeded,
			(SELECT COUNT(*) FROM backups WHERE status = $3) AS total_failed,
			(SELECT MAX(finished_at) FROM backup_jobs WHERE kind = $4 AND status = $2) AS last_restore_at,
			(
				SELECT source_id FROM backup_jobs WHERE kind = $4 AND status = $2
				ORDER BY finished_at DESC LIMIT 1
			) AS last_restore_from
		`,
		BackupJobKindBackup,
		BackupStatusSucceeded,
		BackupStatusFailed,
		BackupJobKindRestore,
	)

	if err != nil {
		return nil, err
	}

	return &stats, nil
}
