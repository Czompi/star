package cleanup

import (
	"context"
	"time"

	"github.com/tubblelive/star/internal/state"
)

func StartTicker(state *state.StarServer) {
	ticker := time.NewTicker(time.Minute)
	Cleanup(state)

	go func() {
		for {
			<-ticker.C
			if !state.Restoring.Load() {
				Cleanup(state)
			}
		}
	}()

	auditTicker := time.NewTicker(time.Hour)
	PrepareAuditLogs(context.Background(), state)

	go func() {
		CleanupAuditLogs(context.Background(), state)

		for {
			<-auditTicker.C
			if state.Restoring.Load() {
				continue
			}

			PrepareAuditLogs(context.Background(), state)
			CleanupAuditLogs(context.Background(), state)
		}
	}()

	go func() {
		for {
			time.Sleep(time.Hour)
			if !state.Restoring.Load() {
				state.Database.SweepIntegrity(context.Background())
			}
		}
	}()
}

func Cleanup(state *state.StarServer) {
	ctx := context.Background()
	CleanupSessions(ctx, state)
	CleanupAuthCodes(ctx, state)
	CleanupDeviceAuthorizations(ctx, state)
	CleanupImpersonations(ctx, state)
	CleanupLoginFlows(ctx, state)
	CleanupPasskeyChallenges(ctx, state)
	CleanupPasswordResets(ctx, state)
	CleanupExpiredInvites(ctx, state)
	CleanupSigningKeys(ctx, state)
	CleanupTokenRevocations(ctx, state)
}
