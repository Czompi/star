package database

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/tubblelive/star/internal/tampering"
)

const TotpKey = "totp"

type Totp struct {
	tampering.Seal
	ID           string    `json:"id"`
	UserID       string    `json:"user_id" db:"user_id"`
	Secret       string    `json:"secret"`
	Verified     bool      `json:"verified"`
	LastUsedStep *int64    `json:"-" db:"last_used_step"`
	CreatedAt    time.Time `json:"created_at" db:"created_at"`
}

func (t *Totp) SealTable() string {
	return "totp"
}

func (t *Totp) SealID() string {
	return t.ID
}

func (t *Totp) SealOwner() string {
	return t.UserID
}

func (db *Database) getTotp(ctx context.Context, query string, arg string) *Totp {
	totp, err := one[Totp](ctx, db, db.DB(), query, arg)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		slog.Error("failed to get totp", "err", err)
		return nil
	}

	if totp.Secret, err = db.config.Keys.Decrypt(totp.Secret, "totp", "secret", totp.ID); err != nil {
		slog.Error("failed to decrypt totp secret", "err", err)
		return nil
	}

	return &totp
}

func (db *Database) GetTotpByID(ctx context.Context, id string) *Totp {
	return db.getTotp(ctx, `SELECT * FROM totp WHERE id = $1 LIMIT 1`, id)
}

func (db *Database) GetUserTotp(ctx context.Context, userId string) *Totp {
	return db.getTotp(ctx, `SELECT * FROM totp WHERE user_id = $1 LIMIT 1`, userId)
}

func (db *Database) DeleteTotpByID(ctx context.Context, id string) error {
	_, err := sealedUpdate[Totp](
		ctx,
		db,
		db.DB(),
		[]string{id},
		`DELETE FROM totp WHERE id = ANY($1)`,
	)

	return err
}

func (db *Database) CreateTotp(ctx context.Context, totp *Totp) error {
	encrypted, err := db.config.Keys.Encrypt(totp.Secret, "totp", "secret", totp.ID)
	if err != nil {
		return err
	}

	return sealedInsert[Totp](
		ctx,
		db,
		db.DB(),
		totp.ID,
		`
		INSERT INTO totp (
			id, user_id, secret, verified, created_at
		) VALUES ($1, $2, $3, $4, $5)
		`,
		totp.ID,
		totp.UserID,
		encrypted,
		totp.Verified,
		totp.CreatedAt,
	)
}

func (db *Database) UpdateTotp(ctx context.Context, totp *Totp) error {
	_, err := sealedUpdate[Totp](
		ctx,
		db,
		db.DB(),
		[]string{totp.ID},
		`
		UPDATE totp
		SET verified = $1
		WHERE id = ANY($2)
		`,
		totp.Verified,
	)

	return err
}

func (db *Database) UseTotpStep(ctx context.Context, id string, step int64) (bool, error) {
	updated, err := sealedUpdate[Totp](
		ctx,
		db,
		db.DB(),
		[]string{id},
		`
		UPDATE totp
		SET last_used_step = $1
		WHERE (last_used_step IS NULL OR last_used_step < $1) AND id = ANY($2)
		`,
		step,
	)

	return updated > 0, err
}

func (db *Database) IsTotpEnabled(ctx context.Context, userId string) (bool, error) {
	totp, err := list[Totp](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM totp WHERE user_id = $1 AND verified = true`,
		userId,
	)

	return len(totp) > 0, err
}

func (db *Database) GetTotpCount(ctx context.Context) (int, error) {
	count, err := one[int](ctx, db, db.DB(), `SELECT COUNT(*) FROM totp`)

	if err != nil {
		return 0, err
	}

	return count, nil
}
