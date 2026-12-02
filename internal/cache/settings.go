package cache

import (
	"context"
	"log/slog"

	"github.com/tubblelive/star/internal/database"
	"github.com/tubblelive/star/internal/state"
)

func UpdateSettings(ctx context.Context, state *state.StarServer) {
	settings, err := state.Database.GetSettings(ctx)
	if err != nil {
		slog.Error("failed to update settings", "err", err)
		return
	}

	if settings != nil {
		state.Settings.Store(settings)
		return
	}

	if state.Settings.Load() == nil {
		slog.Error("the settings record is missing or failed its integrity check, using locked down defaults until an administrator reviews it")
		state.Settings.Store(database.LockedDownSettings())
	}
}
