package backup

import (
	"context"

	"github.com/tubblelive/star/internal/backup/storage"
	"github.com/tubblelive/star/internal/database"
	"github.com/tubblelive/star/internal/state"
)

func UpdateSettings(ctx context.Context, star *state.StarServer, settings *database.BackupSettings, previous storage.Config) error {
	config := settings.StorageConfig()
	if err := config.Validate(); err != nil {
		return err
	}

	changed := config.IsEnabled() && config != previous
	if changed {
		if err := Check(ctx, config); err != nil {
			return err
		}
	}

	if err := star.Database.SaveBackupSettings(ctx, settings); err != nil {
		return err
	}

	if !changed {
		return nil
	}

	store, err := storage.New(config)
	if err != nil {
		return err
	}

	return storageError(ensureRecoveryKey(ctx, store, settings))
}
