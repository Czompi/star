package transformer

import (
	"time"

	"github.com/tubblelive/star/internal/backup"
	"github.com/tubblelive/star/internal/backup/storage"
	"github.com/tubblelive/star/internal/database"
)

type BackupEncryption struct {
	Configured  bool   `json:"configured"`
	Recipient   string `json:"recipient"`
	Fingerprint string `json:"fingerprint"`
}

type AdminBackupSettings struct {
	Provider       storage.Provider `json:"provider"`
	S3Endpoint     string           `json:"s3_endpoint"`
	S3Region       string           `json:"s3_region"`
	S3Bucket       string           `json:"s3_bucket"`
	S3Prefix       string           `json:"s3_prefix"`
	S3AccessKey    string           `json:"s3_access_key"`
	HasS3SecretKey bool             `json:"has_s3_secret_key"`
	S3PathStyle    bool             `json:"s3_path_style"`
	ScheduleHours  int              `json:"schedule_hours"`
	RetentionCount int              `json:"retention_count"`
	RetentionDays  int              `json:"retention_days"`
	Encryption     BackupEncryption `json:"encryption"`
	UpdatedAt      *time.Time       `json:"updated_at"`
}

func TransformBackupSettings(settings *database.BackupSettings) AdminBackupSettings {
	transformed := AdminBackupSettings{
		Provider:       settings.Provider,
		S3Endpoint:     settings.S3Endpoint,
		S3Region:       settings.S3Region,
		S3Bucket:       settings.S3Bucket,
		S3Prefix:       settings.S3Prefix,
		S3AccessKey:    settings.S3AccessKey,
		HasS3SecretKey: settings.S3SecretKey != "",
		S3PathStyle:    settings.S3PathStyle,
		ScheduleHours:  settings.ScheduleHours,
		RetentionCount: settings.RetentionCount,
		RetentionDays:  settings.RetentionDays,
		Encryption: BackupEncryption{
			Configured:  settings.Recipient != "",
			Recipient:   settings.Recipient,
			Fingerprint: backup.Fingerprint(settings.Recipient),
		},
	}

	if !settings.UpdatedAt.IsZero() {
		transformed.UpdatedAt = &settings.UpdatedAt
	}

	return transformed
}
