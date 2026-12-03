package backup

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/tubblelive/star/internal/database"
	"github.com/tubblelive/star/internal/state"
)

func StartScheduler(star *state.StarServer) {
	if err := star.Database.FailInterruptedBackupJobs(context.Background()); err != nil {
		slog.Error("failed to mark interrupted backup jobs", "err", err)
	}

	ticker := time.NewTicker(time.Minute)

	go func() {
		for range ticker.C {
			schedule(star)
		}
	}()
}

func schedule(star *state.StarServer) {
	ctx := context.Background()
	if star.Restoring.Load() || busy.Load() {
		return
	}

	settings, err := Settings(ctx, star)
	if err != nil {
		slog.Warn("skipped scheduled backup, the backup settings could not be loaded", "err", err)
		return
	}

	next := NextRun(ctx, star, settings)
	if next == nil || next.After(time.Now()) {
		return
	}

	if _, err := Start(ctx, star, database.BackupTriggerSchedule, nil); err != nil && !errors.Is(err, ErrBusy) {
		slog.Error("failed to start a scheduled backup", "err", err)
	}
}

func NextRun(ctx context.Context, star *state.StarServer, settings *database.BackupSettings) *time.Time {
	if !settings.StorageConfig().IsEnabled() || settings.Recipient == "" || settings.ScheduleHours <= 0 {
		return nil
	}

	latest := star.Database.GetLatestBackupJob(ctx)
	if latest == nil {
		return new(time.Now())
	} else if latest.Status == database.BackupStatusRunning {
		return nil
	}

	interval := time.Duration(settings.ScheduleHours) * time.Hour
	if latest.Status == database.BackupStatusFailed {
		interval = min(interval, time.Hour)
	}

	return new(latest.StartedAt.Add(interval))
}
