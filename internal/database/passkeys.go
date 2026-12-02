package database

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/tubblelive/star/internal/database/models"
	"github.com/tubblelive/star/internal/tampering"
)

const PasskeyKey = "pk"

type Passkey struct {
	tampering.Seal
	ID           string                               `json:"id"`
	UserID       string                               `json:"user_id" db:"user_id"`
	Name         string                               `json:"name"`
	CredentialID []byte                               `json:"credential_id" db:"credential_id"`
	Credential   models.JSONData[webauthn.Credential] `json:"credential"`
	LastUsedAt   *time.Time                           `json:"last_used_at" db:"last_used_at"`
	CreatedAt    time.Time                            `json:"created_at" db:"created_at"`
}

func (p *Passkey) SealTable() string {
	return "passkeys"
}

func (p *Passkey) SealID() string {
	return p.ID
}

func (p *Passkey) SealOwner() string {
	return p.UserID
}

func (db *Database) GetUserPasskeys(ctx context.Context, userID string) ([]Passkey, error) {
	return list[Passkey](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM passkeys WHERE user_id = $1 ORDER BY created_at ASC`,
		userID,
	)
}

func (db *Database) GetUserPasskeyByID(ctx context.Context, userID string, id string) *Passkey {
	passkey, err := one[Passkey](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM passkeys WHERE id = $1 AND user_id = $2 LIMIT 1`,
		id,
		userID,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		slog.Error("failed to get passkey by id", "err", err)
		return nil
	}

	return &passkey
}

func (db *Database) PasskeyExists(ctx context.Context, credentialID []byte) (bool, error) {
	return one[bool](
		ctx,
		db,
		db.DB(),
		`SELECT EXISTS (SELECT 1 FROM passkeys WHERE credential_id = $1)`,
		credentialID,
	)
}

func (db *Database) CountUserPasskeys(ctx context.Context, userID string) (int, error) {
	passkeys, err := db.GetUserPasskeys(ctx, userID)
	return len(passkeys), err
}

func (db *Database) CreatePasskey(ctx context.Context, passkey *Passkey) error {
	return sealedInsert[Passkey](
		ctx,
		db,
		db.DB(),
		passkey.ID,
		`
		INSERT INTO passkeys (
			id, user_id, name, credential_id, credential, last_used_at, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7)
		`,
		passkey.ID,
		passkey.UserID,
		passkey.Name,
		passkey.CredentialID,
		passkey.Credential,
		passkey.LastUsedAt,
		passkey.CreatedAt,
	)
}

func (db *Database) RenamePasskey(ctx context.Context, passkey *Passkey) error {
	_, err := sealedUpdate[Passkey](
		ctx,
		db,
		db.DB(),
		[]string{passkey.ID},
		`UPDATE passkeys SET name = $1 WHERE id = ANY($2)`,
		passkey.Name,
	)

	return err
}

func (db *Database) UpdatePasskeyUsage(ctx context.Context, passkey *Passkey) error {
	_, err := sealedUpdate[Passkey](
		ctx,
		db,
		db.DB(),
		[]string{passkey.ID},
		`UPDATE passkeys SET credential = $1, last_used_at = $2 WHERE id = ANY($3)`,
		passkey.Credential,
		passkey.LastUsedAt,
	)

	return err
}

func (db *Database) DeletePasskeyByID(ctx context.Context, id string) error {
	_, err := sealedUpdate[Passkey](
		ctx,
		db,
		db.DB(),
		[]string{id},
		`DELETE FROM passkeys WHERE id = ANY($1)`,
	)

	return err
}
