package database

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/lib/pq"
	"github.com/tubblelive/star/internal/cryptography"
	"github.com/tubblelive/star/internal/tampering"
)

const UserInviteKey = "inv"

type UserInvite struct {
	tampering.Seal
	ID            string    `json:"id"`
	UserID        string    `json:"user_id" db:"user_id"`
	InvitedBy     *string   `json:"invited_by" db:"invited_by"`
	InvitedByName *string   `json:"invited_by_name" db:"invited_by_name" seal:"-"`
	Token         string    `json:"-"`
	ExpiresAt     time.Time `json:"expires_at" db:"expires_at"`
	CreatedAt     time.Time `json:"created_at" db:"created_at"`
}

const selectUserInvites = `
	SELECT invites.*, inviter.name AS invited_by_name
	FROM user_invites invites
	LEFT JOIN users inviter ON inviter.id = invites.invited_by
`

func (i *UserInvite) SealTable() string {
	return "user_invites"
}

func (i *UserInvite) SealID() string {
	return i.ID
}

func (i *UserInvite) SealDisposable() {}

func CreateUserInviteToken() string {
	return cryptography.CreateSecureString(48)
}

func (db *Database) GetUserInvite(ctx context.Context, userID string) (*UserInvite, error) {
	invite, err := one[UserInvite](
		ctx,
		db,
		db.DB(),
		selectUserInvites+` WHERE invites.user_id = $1 LIMIT 1`,
		userID,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}

	return &invite, nil
}

func (db *Database) GetUserInviteByToken(ctx context.Context, token string) *UserInvite {
	invite, err := one[UserInvite](
		ctx,
		db,
		db.DB(),
		selectUserInvites+` WHERE invites.token = ANY($1) AND invites.expires_at > $2 LIMIT 1`,
		pq.StringArray(db.config.Keys.Hashes(token)),
		time.Now(),
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		slog.Error("failed to get user invite by token", "err", err)
		return nil
	}

	return &invite
}

func (db *Database) CreateInvitedUser(ctx context.Context, user *User, email *UserEmail, invite *UserInvite) error {
	tx, err := db.DB().BeginTxx(ctx, nil)
	if err != nil {
		return err
	}

	defer tx.Rollback()

	if err := db.insertUser(ctx, tx, user); err != nil {
		return duplicate(err)
	}

	if err := db.insertEmail(ctx, tx, email); err != nil {
		return duplicate(err)
	}

	err = sealedInsert[UserInvite](
		ctx,
		db,
		tx,
		invite.ID,
		`
		INSERT INTO user_invites (id, user_id, invited_by, token, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		`,
		invite.ID,
		invite.UserID,
		invite.InvitedBy,
		db.config.Keys.Hash(invite.Token),
		invite.ExpiresAt,
		invite.CreatedAt,
	)

	if err != nil {
		return err
	}

	return tx.Commit()
}

func (db *Database) RegenerateUserInvite(ctx context.Context, invite *UserInvite) (bool, error) {
	invites, err := list[UserInvite](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM user_invites WHERE user_id = $1`,
		invite.UserID,
	)

	if err != nil {
		return false, err
	}

	updated, err := sealedUpdate[UserInvite](
		ctx,
		db,
		db.DB(),
		idsOf(invites),
		`UPDATE user_invites SET token = $1, expires_at = $2, invited_by = $3 WHERE id = ANY($4)`,
		db.config.Keys.Hash(invite.Token),
		invite.ExpiresAt,
		invite.InvitedBy,
	)

	return updated > 0, err
}

func (db *Database) AcceptUserInvite(ctx context.Context, invite *UserInvite, user *User, account *Account) (bool, error) {
	tx, err := db.DB().BeginTxx(ctx, nil)
	if err != nil {
		return false, err
	}

	defer tx.Rollback()

	consumed, err := tx.ExecContext(
		ctx,
		`DELETE FROM user_invites WHERE id = $1 AND expires_at > $2`,
		invite.ID,
		time.Now(),
	)

	if err != nil {
		return false, err
	}

	if affected, err := consumed.RowsAffected(); err != nil || affected == 0 {
		return false, err
	}

	if err := db.updateUser(ctx, tx, user); err != nil {
		return false, err
	}

	if err := db.insertAccount(ctx, tx, account); err != nil {
		return false, duplicate(err)
	}

	return true, tx.Commit()
}

func (db *Database) DeleteExpiredInvitedUsers(ctx context.Context) ([]User, error) {
	return list[User](
		ctx,
		db,
		db.DB(),
		`DELETE FROM users WHERE id IN (SELECT user_id FROM user_invites WHERE expires_at < $1) RETURNING *`,
		time.Now(),
	)
}
