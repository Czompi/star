package mfa

import (
	"context"
	"slices"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/tubblelive/star/internal/database"
	"github.com/tubblelive/star/internal/state"
)

var ErrEnrollmentRequired = fiber.NewError(403, "Administrators must set up multi-factor authentication before using administrator access or signing in to other applications")

type MFAMethod string

const (
	MFATotp       MFAMethod = "totp"
	MFAPasskey    MFAMethod = "passkey"
	MFABackupCode MFAMethod = "backup_code"
)

func GetMFA(ctx context.Context, star *state.StarServer, userId string) ([]MFAMethod, error) {
	methods := []MFAMethod{}

	totp, err := star.Database.IsTotpEnabled(ctx, userId)
	if err != nil {
		return nil, err
	} else if totp {
		methods = append(methods, MFATotp)
	}

	passkeys, err := star.Database.CountUserPasskeys(ctx, userId)
	if err != nil {
		return nil, err
	} else if passkeys > 0 {
		methods = append(methods, MFAPasskey)
	}

	if len(methods) == 0 {
		return methods, nil
	}

	backupCodes, err := star.Database.CountBackupCodes(ctx, userId)
	if err != nil {
		return nil, err
	} else if backupCodes > 0 {
		methods = append(methods, MFABackupCode)
	}

	return methods, nil
}

func HasSecondFactor(ctx context.Context, star *state.StarServer, userId string) (bool, error) {
	methods, err := GetMFA(ctx, star, userId)
	return len(methods) > 0, err
}

func IsEnrollmentRequired(ctx context.Context, star *state.StarServer, userID string) (bool, error) {
	if settings := star.Settings.Load(); settings != nil && !settings.RequireAdminMFA {
		return false, nil
	}

	administrator := slices.ContainsFunc(star.Database.GetUserPermissions(ctx, userID), func(granted database.Permission) bool {
		return strings.HasPrefix(granted.Name, "admin:")
	})

	if !administrator {
		return false, nil
	}

	enrolled, err := HasSecondFactor(ctx, star, userID)
	return !enrolled, err
}

func RequireEnrollment(ctx context.Context, star *state.StarServer, userID string) error {
	required, err := IsEnrollmentRequired(ctx, star, userID)
	if err != nil {
		return err
	} else if required {
		return ErrEnrollmentRequired
	}

	return nil
}
