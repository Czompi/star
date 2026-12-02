package database

import (
	"context"
	"time"

	"github.com/lib/pq"
	"github.com/tubblelive/star/internal/tampering"
)

const BackupCodeKey = "bkc"

type BackupCode struct {
	tampering.Seal
	ID        string    `json:"id"`
	UserID    string    `json:"user_id" db:"user_id"`
	Code      string    `json:"-"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
}

func (b *BackupCode) SealTable() string {
	return "backup_codes"
}

func (b *BackupCode) SealID() string {
	return b.ID
}

func (db *Database) ReplaceBackupCodes(ctx context.Context, userID string, codes []string) error {
	tx, err := db.DB().Beginx()
	if err != nil {
		return err
	}

	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM backup_codes WHERE user_id = $1`, userID); err != nil {
		return err
	}

	for _, code := range codes {
		id := CreateID(BackupCodeKey)
		err := sealedInsert[BackupCode](
			ctx,
			db,
			tx,
			id,
			`INSERT INTO backup_codes (id, user_id, code, created_at) VALUES ($1, $2, $3, $4)`,
			id,
			userID,
			db.config.Keys.Hash(code),
			time.Now(),
		)

		if err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (db *Database) ConsumeBackupCode(ctx context.Context, userID string, code string) (bool, error) {
	matches, err := list[BackupCode](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM backup_codes WHERE user_id = $1 AND code = ANY($2)`,
		userID,
		pq.StringArray(db.config.Keys.Hashes(code)),
	)

	if err != nil || len(matches) == 0 {
		return false, err
	}

	result, err := db.DB().ExecContext(ctx, `DELETE FROM backup_codes WHERE id = $1`, matches[0].ID)
	if err != nil {
		return false, err
	}

	deleted, err := result.RowsAffected()
	return deleted > 0, err
}

func (db *Database) CountBackupCodes(ctx context.Context, userID string) (int, error) {
	codes, err := list[BackupCode](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM backup_codes WHERE user_id = $1`,
		userID,
	)

	return len(codes), err
}

func (db *Database) DeleteBackupCodes(ctx context.Context, userID string) error {
	_, err := db.DB().ExecContext(ctx, `DELETE FROM backup_codes WHERE user_id = $1`, userID)
	return err
}
