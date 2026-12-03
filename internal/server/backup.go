package server

import (
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/tubblelive/star/internal/audit"
	"github.com/tubblelive/star/internal/backup"
	"github.com/tubblelive/star/internal/backup/storage"
	"github.com/tubblelive/star/internal/database"
	"github.com/tubblelive/star/internal/openid"
	"github.com/tubblelive/star/internal/permission"
	"github.com/tubblelive/star/internal/server/common"
	"github.com/tubblelive/star/internal/server/middleware"
	"github.com/tubblelive/star/internal/server/request"
	"github.com/tubblelive/star/internal/server/transformer"
	"github.com/tubblelive/star/internal/server/types"
)

func backupRouter(router fiber.Router) {
	readScope := middleware.RequireScope(openid.ScopeAdminBackupsRead)
	writeScope := middleware.RequireScope(openid.ScopeAdminBackupsWrite)
	readPermission := middleware.RequirePermission(permission.PermissionAdminReadBackups)
	writePermission := middleware.RequirePermission(permission.PermissionAdminWriteBackups)
	restorePermission := middleware.RequirePermission(permission.PermissionAdminRestoreBackups)

	router.Get("/overview", middleware.RequireAuth, readScope, readPermission, getBackupOverview)
	router.Get("/jobs", middleware.RequireAuth, readScope, readPermission, getBackupJobs)
	router.Post("/jobs", middleware.RequireAuth, writeScope, writePermission, middleware.RateLimit(5), createBackup)
	router.Delete("/jobs/:job", middleware.RequireAuth, writeScope, writePermission, deleteBackup)
	router.Post("/jobs/:job/download", middleware.RequireAuth, writeScope, restorePermission, middleware.RateLimit(10), downloadBackup)
	router.Post("/jobs/:job/restore", middleware.RequireAuth, writeScope, restorePermission, middleware.RateLimit(5), restoreBackup)
	router.Post("/sync", middleware.RequireAuth, writeScope, writePermission, middleware.RateLimit(5), syncBackups)
	router.Get("/settings", middleware.RequireAuth, readScope, readPermission, getBackupSettings)
	router.Patch("/settings", middleware.RequireAuth, writeScope, writePermission, updateBackupSettings)
	router.Post("/settings/test", middleware.RequireAuth, writeScope, writePermission, middleware.RateLimit(5), testBackupStorage)
	router.Post("/passphrase", middleware.RequireAuth, writeScope, writePermission, middleware.RateLimit(5), setBackupPassphrase)
	router.Get("/recovery-key", middleware.RequireAuth, writeScope, restorePermission, middleware.RateLimit(10), downloadRecoveryKey)
}

func getBackupOverview(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	settings, err := backup.Settings(ctx, star)
	if err != nil {
		return err
	}

	stats, err := star.Database.GetBackupStats(ctx)
	if err != nil {
		return err
	}

	kind := database.BackupJobKindBackup
	recent, err := star.Database.GetBackupJobs(ctx, &kind, 1, 30)
	if err != nil {
		return err
	}

	config := settings.StorageConfig()
	return ctx.JSON(types.BackupOverviewResponse{
		Configured:    config.IsEnabled(),
		Encrypted:     settings.Recipient != "",
		Storage:       config.Describe(),
		ScheduleHours: settings.ScheduleHours,
		NextRunAt:     backup.NextRun(ctx, star, settings),
		Running:       backup.IsRunning(),
		Stats:         stats,
		Recent:        recent,
	})
}

func getBackupJobs(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	page, limit, err := request.GetPagination(ctx)
	if err != nil {
		return err
	}

	var kind *database.BackupJobKind
	switch filter := database.BackupJobKind(ctx.Query("kind")); filter {
	case "":
	case database.BackupJobKindBackup, database.BackupJobKindRestore:
		kind = &filter
	default:
		return fiber.NewError(400, "kind must be backup or restore")
	}

	jobs, err := star.Database.GetBackupJobs(ctx, kind, page, limit)
	if err != nil {
		return err
	}

	return ctx.JSON(jobs)
}

func backupJob(ctx fiber.Ctx) (*database.BackupJob, error) {
	star := common.GetState(ctx)

	job := star.Database.GetBackupJob(ctx, ctx.Params("job"))
	if job == nil {
		return nil, fiber.NewError(404, "Backup not found")
	}

	return job, nil
}

func backupTarget(job *database.BackupJob) audit.Option {
	name := job.ID
	if job.ObjectKey != nil {
		name = *job.ObjectKey
	}

	return audit.On(audit.TargetBackup, job.ID, name)
}

func createBackup(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	user, err := request.GetUser(ctx)
	if err != nil {
		return err
	}

	job, err := backup.Start(ctx, star, database.BackupTriggerManual, &user.ID)
	if err != nil {
		return err
	}

	audit.Log(ctx, audit.BackupCreate, backupTarget(job))
	return ctx.Status(202).JSON(job)
}

func deleteBackup(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	job, err := backupJob(ctx)
	if err != nil {
		return err
	}

	if err := backup.Delete(ctx, star, job); err != nil {
		return err
	}

	audit.Log(ctx, audit.BackupDelete, backupTarget(job), audit.With("kind", job.Kind))
	return ctx.JSON(fiber.Map{
		"success": true,
	})
}

func downloadBackup(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	job, err := backupJob(ctx)
	if err != nil {
		return err
	}

	url, err := backup.DownloadURL(ctx, star, job)
	if err != nil {
		return err
	}

	audit.Log(ctx, audit.BackupDownload, backupTarget(job))
	return ctx.JSON(types.BackupDownloadResponse{URL: url})
}

func restoreBackup(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	var body types.RestoreBackupRequest
	if err := ctx.Bind().Body(&body); err != nil {
		return err
	}

	source, err := backupJob(ctx)
	if err != nil {
		return err
	}

	user, err := request.GetUser(ctx)
	if err != nil {
		return err
	}

	job, err := backup.Restore(ctx, star, source, backup.RestoreOptions{
		Passphrase:  body.Passphrase,
		BackupFirst: body.BackupFirst,
		UserID:      &user.ID,
	})

	if err != nil {
		return err
	}

	audit.Log(ctx, audit.BackupRestore, backupTarget(source), audit.With("job", job.ID), audit.With("backup_first", body.BackupFirst))
	return ctx.Status(202).JSON(job)
}

func syncBackups(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	result, err := backup.Sync(ctx, star)
	if err != nil {
		return err
	}

	audit.Log(ctx, audit.BackupSync, audit.With("imported", result.Imported), audit.With("rejected", result.Rejected))
	return ctx.JSON(result)
}

func getBackupSettings(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	settings, err := backup.Settings(ctx, star)
	if err != nil {
		return err
	}

	return ctx.JSON(transformer.TransformBackupSettings(settings))
}

func applyBackupSettings(settings *database.BackupSettings, body *types.UpdateBackupSettingsRequest) {
	if body.Provider != nil {
		settings.Provider = storage.Provider(*body.Provider)
	}

	if body.S3Endpoint != nil {
		settings.S3Endpoint = strings.TrimRight(strings.TrimSpace(*body.S3Endpoint), "/")
	}

	if body.S3Region != nil {
		settings.S3Region = strings.TrimSpace(*body.S3Region)
	}

	if body.S3Bucket != nil {
		settings.S3Bucket = strings.TrimSpace(*body.S3Bucket)
	}

	if body.S3Prefix != nil {
		settings.S3Prefix = strings.Trim(strings.TrimSpace(*body.S3Prefix), "/")
	}

	if body.S3AccessKey != nil {
		settings.S3AccessKey = strings.TrimSpace(*body.S3AccessKey)
	}

	if body.S3SecretKey != nil {
		settings.S3SecretKey = strings.TrimSpace(*body.S3SecretKey)
	}

	if body.S3PathStyle != nil {
		settings.S3PathStyle = *body.S3PathStyle
	}

	if body.ScheduleHours != nil {
		settings.ScheduleHours = *body.ScheduleHours
	}

	if body.RetentionCount != nil {
		settings.RetentionCount = *body.RetentionCount
	}

	if body.RetentionDays != nil {
		settings.RetentionDays = *body.RetentionDays
	}
}

func updateBackupSettings(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	var body types.UpdateBackupSettingsRequest
	if err := ctx.Bind().Body(&body); err != nil {
		return err
	}

	settings, err := backup.Settings(ctx, star)
	if err != nil {
		return err
	}

	before := *settings
	applyBackupSettings(settings, &body)

	if err := backup.UpdateSettings(ctx, star, settings, before.StorageConfig()); err != nil {
		return err
	}

	audit.Log(
		ctx,
		audit.BackupSettingsUpdate,
		audit.Changes(before, *settings),
		audit.With("secret_changed", before.S3SecretKey != settings.S3SecretKey),
	)

	return ctx.JSON(transformer.TransformBackupSettings(settings))
}

func testBackupStorage(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	var body types.UpdateBackupSettingsRequest
	if err := ctx.Bind().Body(&body); err != nil {
		return err
	}

	settings, err := backup.Settings(ctx, star)
	if err != nil {
		return err
	}

	applyBackupSettings(settings, &body)

	config := settings.StorageConfig()
	if !config.IsEnabled() {
		return fiber.NewError(400, "Choose a storage provider before testing it")
	}

	if err := config.Validate(); err != nil {
		return err
	}

	if err := backup.Check(ctx, config); err != nil {
		return err
	}

	return ctx.JSON(fiber.Map{
		"success": true,
	})
}

func setBackupPassphrase(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	var body types.SetBackupPassphraseRequest
	if err := ctx.Bind().Body(&body); err != nil {
		return err
	}

	result, err := backup.SetPassphrase(ctx, star, body.Current, body.Passphrase)
	if err != nil {
		return err
	}

	settings, err := backup.Settings(ctx, star)
	if err != nil {
		return err
	}

	audit.Log(ctx, audit.BackupPassphraseSet, audit.With("connected", result.Connected), audit.With("fingerprint", backup.Fingerprint(settings.Recipient)))
	return ctx.JSON(types.BackupPassphraseResponse{
		Connected: result.Connected,
		Settings:  transformer.TransformBackupSettings(settings),
	})
}

func downloadRecoveryKey(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	settings, err := backup.Settings(ctx, star)
	if err != nil {
		return err
	}

	if settings.Recipient == "" {
		return fiber.NewError(404, "Set a backup passphrase first")
	}

	audit.Log(ctx, audit.BackupDownload, audit.With("recovery_key", backup.Fingerprint(settings.Recipient)))

	ctx.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
	ctx.Attachment("star-recovery-key-" + backup.Fingerprint(settings.Recipient) + ".age")
	return ctx.SendString(settings.RecoveryKey)
}
