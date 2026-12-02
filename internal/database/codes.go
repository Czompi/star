package database

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/lib/pq"
	"github.com/tubblelive/star/internal/tampering"
)

const AuthCodeKey = "code"

type AuthorizationCode struct {
	tampering.Seal
	ID string `json:"id"`

	UserID         string  `json:"user_id" db:"user_id"`
	ImpersonatorID *string `json:"impersonator_id" db:"impersonator_id"`
	ApplicationID  string  `json:"application_id" db:"application_id"`

	Code        string `json:"code"`
	RedirectURI string `json:"redirect_uri" db:"redirect_uri"`

	Scopes pq.StringArray `json:"scopes"`
	State  *string        `json:"state"`
	Nonce  *string        `json:"nonce"`

	CodeChallenge       *string `json:"code_challenge" db:"code_challenge"`
	CodeChallengeMethod *string `json:"code_challenge_method" db:"code_challenge_method"`

	FamilyID *string `json:"family_id" db:"family_id"`

	AuthenticatedAt time.Time `json:"authenticated_at" db:"authenticated_at"`

	CreatedAt  time.Time  `json:"created_at" db:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at" db:"expires_at"`
	RedeemedAt *time.Time `json:"redeemed_at" db:"redeemed_at"`
}

func (c *AuthorizationCode) SealTable() string {
	return "authorization_codes"
}

func (c *AuthorizationCode) SealID() string {
	return c.ID
}

func (c *AuthorizationCode) SealDisposable() {}

func (db *Database) GetAuthorizationCodeByID(ctx context.Context, id string) *AuthorizationCode {
	authCode, err := one[AuthorizationCode](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM authorization_codes WHERE id = $1 LIMIT 1`,
		id,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		slog.Error("failed to get authorization code by id", "err", err)
		return nil
	}

	return &authCode
}

func (db *Database) GetAuthorizationCodeByCode(ctx context.Context, code string) *AuthorizationCode {
	authCode, err := one[AuthorizationCode](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM authorization_codes WHERE code = ANY($1) LIMIT 1`,
		pq.StringArray(db.config.Keys.Hashes(code)),
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		slog.Error("failed to get authorization code by code", "err", err)
		return nil
	}

	return &authCode
}

func (db *Database) CreateAuthorizationCode(ctx context.Context, code *AuthorizationCode) error {
	return sealedInsert[AuthorizationCode](
		ctx,
		db,
		db.DB(),
		code.ID,
		`
		INSERT INTO authorization_codes (
			id, user_id, application_id, code, redirect_uri, scopes, state, nonce,
			code_challenge, code_challenge_method, authenticated_at, created_at, expires_at, redeemed_at, impersonator_id
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		`,
		code.ID,
		code.UserID,
		code.ApplicationID,
		db.config.Keys.Hash(code.Code),
		code.RedirectURI,
		code.Scopes,
		code.State,
		code.Nonce,
		code.CodeChallenge,
		code.CodeChallengeMethod,
		code.AuthenticatedAt,
		code.CreatedAt,
		code.ExpiresAt,
		code.RedeemedAt,
		code.ImpersonatorID,
	)
}

func (db *Database) DeleteAuthorizationCodeByID(ctx context.Context, id string) error {
	_, err := db.DB().ExecContext(
		ctx,
		`DELETE FROM authorization_codes WHERE id = $1`,
		id,
	)

	return err
}

func (db *Database) DeleteDeadAuthCodes(ctx context.Context) (int64, error) {
	result, err := db.DB().ExecContext(
		ctx,
		`DELETE FROM authorization_codes WHERE expires_at < $1 OR redeemed_at < $1`,
		time.Now().Add(-time.Hour),
	)

	if err != nil {
		return 0, err
	}

	return result.RowsAffected()
}

func (db *Database) RedeemAuthorizationCode(ctx context.Context, id string, familyID string) (bool, error) {
	affected, err := sealedUpdate[AuthorizationCode](
		ctx,
		db,
		db.DB(),
		[]string{id},
		`UPDATE authorization_codes SET redeemed_at = $1, family_id = $2 WHERE redeemed_at IS NULL AND id = ANY($3)`,
		time.Now(),
		familyID,
	)

	return affected > 0, err
}

func (db *Database) GetAuthorizationCodesByUserID(ctx context.Context, userID string) []AuthorizationCode {
	authCodes, err := list[AuthorizationCode](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM authorization_codes WHERE user_id = $1 ORDER BY created_at DESC`,
		userID,
	)

	if err != nil {
		slog.Error("failed to get user authorization codes", "err", err)
		return []AuthorizationCode{}
	}

	return authCodes
}
