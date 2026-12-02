package database

import (
	"context"
	"log/slog"
	"time"

	"github.com/tubblelive/star/internal/tampering"
	"github.com/vinovest/sqlx"
)

type RevocationKind string

const (
	RevocationKindSession RevocationKind = "session"
	RevocationKindUser    RevocationKind = "user"
	RevocationKindGlobal  RevocationKind = "global"
)

type RevocationReason string

const (
	RevocationReasonSignedOut              RevocationReason = "signed_out"
	RevocationReasonSessionsCleared        RevocationReason = "sessions_cleared"
	RevocationReasonGrantRevoked           RevocationReason = "grant_revoked"
	RevocationReasonTokenReplayed          RevocationReason = "token_replayed"
	RevocationReasonCodeReplayed           RevocationReason = "code_replayed"
	RevocationReasonRolesChanged           RevocationReason = "roles_changed"
	RevocationReasonPasswordReset          RevocationReason = "password_reset"
	RevocationReasonPasswordChanged        RevocationReason = "password_changed"
	RevocationReasonPasswordChangeRequired RevocationReason = "password_change_required"
	RevocationReasonUserDeleted            RevocationReason = "user_deleted"
	RevocationReasonUserSuspended          RevocationReason = "user_suspended"
	RevocationReasonUserTypeChanged        RevocationReason = "user_type_changed"
	RevocationReasonAppDeleted             RevocationReason = "application_deleted"
	RevocationReasonAppAccessChanged       RevocationReason = "application_access_changed"
	RevocationReasonConnectionRemoved      RevocationReason = "connection_removed"
	RevocationReasonManual                 RevocationReason = "manual"
)

const GlobalRevocationSubject = "*"

type TokenRevocation struct {
	tampering.Seal
	Subject   string           `json:"subject"`
	Kind      RevocationKind   `json:"kind"`
	UserID    *string          `json:"user_id" db:"user_id"`
	Reason    RevocationReason `json:"reason"`
	RevokedAt time.Time        `json:"revoked_at" db:"revoked_at"`
	ExpiresAt time.Time        `json:"expires_at" db:"expires_at"`
}

type AdminTokenRevocation struct {
	TokenRevocation
	UserName *string `json:"user_name" db:"user_name" seal:"-"`
}

type revokedSubject struct {
	Subject string  `db:"subject"`
	UserID  *string `db:"user_id"`
}

func (r *TokenRevocation) SealTable() string {
	return "token_revocations"
}

func (r *TokenRevocation) SealID() string {
	return r.Subject
}

func (r *TokenRevocation) SealKey() string {
	return "subject"
}

func (db *Database) revoke(
	ctx context.Context,
	execer sqlx.ExtContext,
	kind RevocationKind,
	reason RevocationReason,
	subjects string,
	args ...any,
) error {
	return db.transaction(ctx, execer, func(tx sqlx.ExtContext) error {
		revoked, err := list[revokedSubject](ctx, db, tx, subjects, args...)
		if err != nil {
			return err
		}

		seen := map[string]bool{}
		for _, entry := range revoked {
			if seen[entry.Subject] {
				continue
			}

			seen[entry.Subject] = true

			err := sealedInsert[TokenRevocation](
				ctx,
				db,
				tx,
				entry.Subject,
				`
				INSERT INTO token_revocations (subject, kind, user_id, reason, revoked_at, expires_at)
				VALUES (
					$1, $2, $3, $4, NOW(),
					NOW() + make_interval(secs => GREATEST(3600, (SELECT COALESCE(MAX(token_duration), 0) FROM applications)))
				)
				ON CONFLICT (subject) DO UPDATE SET
					kind = EXCLUDED.kind,
					user_id = EXCLUDED.user_id,
					reason = EXCLUDED.reason,
					revoked_at = EXCLUDED.revoked_at,
					expires_at = EXCLUDED.expires_at
				`,
				entry.Subject,
				kind,
				entry.UserID,
				reason,
			)

			if err != nil {
				return err
			}
		}

		return nil
	})
}

func (db *Database) RevokeSessionFamily(ctx context.Context, userID string, familyID string, reason RevocationReason) error {
	tx, err := db.DB().BeginTxx(ctx, nil)
	if err != nil {
		return err
	}

	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE family_id = $1`, familyID); err != nil {
		return err
	}

	err = db.revoke(
		ctx,
		tx,
		RevocationKindSession,
		reason,
		`SELECT $1::VARCHAR AS subject, $2::VARCHAR AS user_id`,
		familyID,
		userID,
	)

	if err != nil {
		return err
	}

	return tx.Commit()
}

func (db *Database) RevokeUserSessions(ctx context.Context, userID string, reason RevocationReason) error {
	tx, err := db.DB().BeginTxx(ctx, nil)
	if err != nil {
		return err
	}

	defer tx.Rollback()

	if err := db.revokeUserSessions(ctx, tx, userID, reason); err != nil {
		return err
	}

	return tx.Commit()
}

func (db *Database) revokeUserSessions(ctx context.Context, execer sqlx.ExtContext, userID string, reason RevocationReason) error {
	if _, err := execer.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = $1 OR impersonator_id = $1`, userID); err != nil {
		return err
	}

	if err := db.revokeAuthorizations(ctx, execer, &userID); err != nil {
		return err
	}

	return db.revokeUser(ctx, execer, userID, reason)
}

func (db *Database) RevokeOtherUserSessions(ctx context.Context, userID string, keepFamilyID string) error {
	tx, err := db.DB().BeginTxx(ctx, nil)
	if err != nil {
		return err
	}

	defer tx.Rollback()

	if err := db.revokeOtherSessions(ctx, tx, userID, keepFamilyID); err != nil {
		return err
	}

	return tx.Commit()
}

func (db *Database) revokeOtherSessions(ctx context.Context, execer sqlx.ExtContext, userID string, keepFamilyID string) error {
	if err := db.revokeAuthorizations(ctx, execer, &userID); err != nil {
		return err
	}

	return db.revoke(
		ctx,
		execer,
		RevocationKindSession,
		RevocationReasonPasswordChanged,
		`DELETE FROM sessions WHERE (user_id = $1 OR impersonator_id = $1) AND family_id <> $2 RETURNING family_id AS subject, user_id`,
		userID,
		keepFamilyID,
	)
}

func (db *Database) revokeAuthorizations(ctx context.Context, execer sqlx.ExtContext, userID *string) error {
	_, err := execer.ExecContext(
		ctx,
		`DELETE FROM authorization_codes WHERE redeemed_at IS NULL AND ($1::VARCHAR IS NULL OR user_id = $1 OR impersonator_id = $1)`,
		userID,
	)

	if err != nil {
		return err
	}

	_, err = execer.ExecContext(
		ctx,
		`DELETE FROM device_authorizations WHERE redeemed_at IS NULL AND status = $1 AND ($2::VARCHAR IS NULL OR user_id = $2)`,
		DeviceAuthorizationApproved,
		userID,
	)

	return err
}

func (db *Database) RevokeUserTokens(ctx context.Context, userID string, reason RevocationReason) error {
	return db.revokeUser(ctx, db.DB(), userID, reason)
}

func (db *Database) revokeUser(ctx context.Context, execer sqlx.ExtContext, userID string, reason RevocationReason) error {
	return db.revoke(
		ctx,
		execer,
		RevocationKindUser,
		reason,
		`SELECT $1::VARCHAR AS subject, $1::VARCHAR AS user_id`,
		userID,
	)
}

func (db *Database) RevokeRoleTokens(ctx context.Context, roleID string, reason RevocationReason) error {
	return db.revokeRole(ctx, db.DB(), roleID, reason)
}

func (db *Database) revokeRole(ctx context.Context, execer sqlx.ExtContext, roleID string, reason RevocationReason) error {
	return db.revoke(
		ctx,
		execer,
		RevocationKindUser,
		reason,
		`SELECT user_id AS subject, user_id FROM role_bindings WHERE role_id = $1`,
		roleID,
	)
}

func (db *Database) RevokeAllTokens(ctx context.Context, reason RevocationReason) error {
	return db.revokeAll(ctx, db.DB(), reason)
}

func (db *Database) revokeAll(ctx context.Context, execer sqlx.ExtContext, reason RevocationReason) error {
	return db.revoke(
		ctx,
		execer,
		RevocationKindGlobal,
		reason,
		`SELECT $1::VARCHAR AS subject, NULL::VARCHAR AS user_id`,
		GlobalRevocationSubject,
	)
}

func (db *Database) GetTokenRevocationsSince(ctx context.Context, since time.Time) ([]TokenRevocation, error) {
	return list[TokenRevocation](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM token_revocations WHERE revoked_at > $1 AND expires_at > NOW()`,
		since,
	)
}

func (db *Database) GetTokenRevocations(ctx context.Context, page int, limit int) []AdminTokenRevocation {
	revocations, err := list[AdminTokenRevocation](
		ctx,
		db,
		db.DB(),
		`
		SELECT token_revocations.*, users.name AS user_name
		FROM token_revocations
		LEFT JOIN users ON users.id = token_revocations.user_id
		WHERE token_revocations.expires_at > NOW()
		ORDER BY token_revocations.revoked_at DESC
		LIMIT $1 OFFSET $2
		`,
		limit, (page-1)*limit,
	)

	if err != nil {
		slog.Error("failed to get token revocations", "err", err)
		return []AdminTokenRevocation{}
	}

	return revocations
}

func (db *Database) DeleteExpiredTokenRevocations(ctx context.Context) (int64, error) {
	result, err := db.DB().ExecContext(ctx, `DELETE FROM token_revocations WHERE expires_at < NOW()`)
	if err != nil {
		return 0, err
	}

	return result.RowsAffected()
}
