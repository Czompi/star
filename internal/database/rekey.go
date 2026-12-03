package database

import (
	"context"
	"log/slog"
	"time"

	"github.com/vinovest/sqlx"
)

type encryptedValue struct {
	ID        string    `db:"id"`
	Value     string    `db:"value"`
	CreatedAt time.Time `db:"created_at"`
}

func reencryptColumn[E any, T sealable[E]](ctx context.Context, db *Database, column string) (int, error) {
	keys := db.config.Keys
	table := T(new(E)).SealTable()
	cursor := ""
	rewritten := 0

	for {
		values, err := sqlx.ListContext[encryptedValue](
			ctx,
			db.DB(),
			`
			SELECT id::text AS id, `+column+` AS value FROM `+table+`
			WHERE id::text > $1 AND `+column+` <> '' AND `+column+` NOT LIKE $2
			ORDER BY id::text LIMIT 500
			`,
			cursor,
			keys.Current.ID+".%",
		)

		if err != nil || len(values) == 0 {
			return rewritten, err
		}

		cursor = values[len(values)-1].ID

		for _, value := range values {
			plaintext, err := keys.Decrypt(value.Value, table, column, value.ID)
			if err != nil {
				slog.Warn("unable to decrypt value for re-encryption", "table", table, "column", column, "id", value.ID, "err", err)
				continue
			}

			encrypted, err := keys.Encrypt(plaintext, table, column, value.ID)
			if err != nil {
				return rewritten, err
			}

			updated, err := sealedUpdate[E, T](
				ctx,
				db,
				db.DB(),
				[]string{value.ID},
				`UPDATE `+table+` SET `+column+` = $1 WHERE `+column+` = $2 AND id::text = ANY($3)`,
				encrypted,
				value.Value,
			)

			if err != nil {
				return rewritten, err
			}

			rewritten += int(updated)
		}
	}
}

func (db *Database) reencryptAuditLogs(ctx context.Context) (int, error) {
	keys := db.config.Keys
	cursor := encryptedValue{}
	rewritten := 0

	for {
		values, err := sqlx.ListContext[encryptedValue](
			ctx,
			db.DB(),
			`
			SELECT id, ip_address AS value, created_at FROM audit_logs
			WHERE (created_at, id) > ($1, $2) AND ip_address IS NOT NULL AND ip_address NOT LIKE $3
			ORDER BY created_at, id LIMIT 500
			`,
			cursor.CreatedAt,
			cursor.ID,
			keys.Current.ID+".%",
		)

		if err != nil || len(values) == 0 {
			return rewritten, err
		}

		cursor = values[len(values)-1]

		for _, value := range values {
			plaintext, err := keys.Decrypt(value.Value, "audit_logs", "ip_address", value.ID)
			if err != nil {
				continue
			}

			encrypted, err := keys.Encrypt(plaintext, "audit_logs", "ip_address", value.ID)
			if err != nil {
				return rewritten, err
			}

			_, err = db.DB().ExecContext(
				ctx,
				`UPDATE audit_logs SET ip_address = $1 WHERE created_at = $2 AND id = $3 AND ip_address = $4`,
				encrypted,
				value.CreatedAt,
				value.ID,
				value.Value,
			)

			if err != nil {
				return rewritten, err
			}

			rewritten++
		}
	}
}

func (db *Database) Reencrypt(ctx context.Context) {
	started := time.Now()

	jobs := []func() (int, error){
		func() (int, error) { return reencryptColumn[Settings](ctx, db, "smtp_password") },
		func() (int, error) { return reencryptColumn[Settings](ctx, db, "resend_api_key") },
		func() (int, error) { return reencryptColumn[Settings](ctx, db, "turnstile_secret_key") },
		func() (int, error) { return reencryptColumn[BackupSettings](ctx, db, "s3_secret_key") },
		func() (int, error) { return reencryptColumn[SigningKey](ctx, db, "public_key") },
		func() (int, error) { return reencryptColumn[SigningKey](ctx, db, "private_key") },
		func() (int, error) { return reencryptColumn[Provider](ctx, db, "client_secret") },
		func() (int, error) { return reencryptColumn[Totp](ctx, db, "secret") },
		func() (int, error) { return reencryptColumn[Session](ctx, db, "ip_address") },
		func() (int, error) { return db.reencryptAuditLogs(ctx) },
	}

	total := 0
	for _, job := range jobs {
		rewritten, err := job()
		if err != nil {
			slog.Error("failed to re-encrypt stored data", "err", err)
			return
		}

		total += rewritten
	}

	if total > 0 {
		slog.Info("re-encrypted stored data with the current key", "values", total, "elapsed", time.Since(started))
	}
}
