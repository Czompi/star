package types

import (
	"time"

	"github.com/tubblelive/star/internal/database"
	"github.com/tubblelive/star/internal/server/transformer"
)

type UpdateBackupSettingsRequest struct {
	Provider       *string `json:"provider" validate:"omitempty,oneof=disabled s3"`
	S3Endpoint     *string `json:"s3_endpoint" validate:"omitempty,max=2048"`
	S3Region       *string `json:"s3_region" validate:"omitempty,max=64"`
	S3Bucket       *string `json:"s3_bucket" validate:"omitempty,max=255"`
	S3Prefix       *string `json:"s3_prefix" validate:"omitempty,max=512"`
	S3AccessKey    *string `json:"s3_access_key" validate:"omitempty,max=255"`
	S3SecretKey    *string `json:"s3_secret_key" validate:"omitempty,max=1024"`
	S3PathStyle    *bool   `json:"s3_path_style"`
	ScheduleHours  *int    `json:"schedule_hours" validate:"omitempty,min=0,max=168"`
	RetentionCount *int    `json:"retention_count" validate:"omitempty,min=0,max=1000"`
	RetentionDays  *int    `json:"retention_days" validate:"omitempty,min=0,max=3650"`
}

type SetBackupPassphraseRequest struct {
	Current    string `json:"current" validate:"max=1024"`
	Passphrase string `json:"passphrase" validate:"required,max=1024"`
}

type RestoreBackupRequest struct {
	Passphrase  string `json:"passphrase" validate:"required,max=1024"`
	BackupFirst bool   `json:"backup_first"`
}

type BackupOverviewResponse struct {
	Configured    bool                  `json:"configured"`
	Encrypted     bool                  `json:"encrypted"`
	Storage       string                `json:"storage"`
	ScheduleHours int                   `json:"schedule_hours"`
	NextRunAt     *time.Time            `json:"next_run_at"`
	Running       bool                  `json:"running"`
	Stats         *database.BackupStats `json:"stats"`
	Recent        []database.BackupJob  `json:"recent"`
}

type BackupPassphraseResponse struct {
	Connected bool                            `json:"connected"`
	Settings  transformer.AdminBackupSettings `json:"settings"`
}

type BackupDownloadResponse struct {
	URL string `json:"url"`
}

type StatusResponse struct {
	Restoring bool `json:"restoring"`
}
