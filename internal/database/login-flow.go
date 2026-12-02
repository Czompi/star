package database

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/lib/pq"
	"github.com/tubblelive/star/internal/cryptography"
	"github.com/tubblelive/star/internal/database/models"
	"github.com/tubblelive/star/internal/password"
	"github.com/tubblelive/star/internal/tampering"
	"github.com/vinovest/sqlx"
)

const LoginFlowKey = "login"

type LoginFlowStage string

const (
	// Used to indicate that they are logged in and were provided a token - not to be stored in db
	StageCompleted LoginFlowStage = "complete"
	// Set when the user is required to enter a second factor for login
	StageMFARequired LoginFlowStage = "mfa_required"
	// Set when the user is required to change their password before being authenticated
	StagePasswordChange LoginFlowStage = "pass_change"
	// Set when the user needs to set their birthday
	StageBirthday LoginFlowStage = "birthday"
	// Set when the user has signed in through an external provider and is waiting for the frontend to claim the flow
	StageProvider LoginFlowStage = "provider"
)

type LoginFlow struct {
	tampering.Seal
	ID        string         `json:"id"`
	UserID    string         `json:"user_id" db:"user_id"`
	AccountID *string        `json:"account_id" db:"account_id"`
	Token     string         `json:"token"`
	Stage     LoginFlowStage `json:"stage"`
	Attempts  int            `json:"attempts"`
	CreatedAt time.Time      `json:"created_at" db:"created_at"`
}

func (l *LoginFlow) SealTable() string {
	return "login_flows"
}

func (l *LoginFlow) SealID() string {
	return l.ID
}

func (l *LoginFlow) SealDisposable() {}

func CreateLoginFlowToken() string {
	return cryptography.CreateSecureString(48)
}

func (db *Database) GetLoginStageByID(ctx context.Context, id string) *LoginFlow {
	loginFlow, err := one[LoginFlow](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM login_flows WHERE id = $1 LIMIT 1`,
		id,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		slog.Error("failed to get login flow by id", "err", err)
		return nil
	}

	return &loginFlow
}

func (db *Database) GetLoginStageByToken(ctx context.Context, token string) *LoginFlow {
	loginFlow, err := one[LoginFlow](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM login_flows WHERE token = ANY($1) LIMIT 1`,
		pq.StringArray(db.config.Keys.Hashes(token)),
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		slog.Error("failed to get login flow by token", "err", err)
		return nil
	}

	return &loginFlow
}

func (db *Database) DeleteLoginFlowByID(ctx context.Context, id string) (bool, error) {
	result, err := db.DB().ExecContext(
		ctx,
		`DELETE FROM login_flows WHERE id = $1`,
		id,
	)

	if err != nil {
		return false, err
	}

	deleted, err := result.RowsAffected()
	return deleted > 0, err
}

func (db *Database) ReserveLoginFlowAttempt(ctx context.Context, id string) (int, bool, error) {
	attempts := 0

	err := db.transaction(ctx, db.DB(), func(tx sqlx.ExtContext) error {
		reserved, err := sealedUpdate[LoginFlow](
			ctx,
			db,
			tx,
			[]string{id},
			`UPDATE login_flows SET attempts = attempts + 1 WHERE attempts < 5 AND id = ANY($1)`,
		)

		if err != nil || reserved == 0 {
			return err
		}

		attempts, err = one[int](ctx, db, tx, `SELECT attempts FROM login_flows WHERE id = $1`, id)
		return err
	})

	return attempts, attempts > 0, err
}

func (db *Database) CreateLoginFlow(ctx context.Context, loginFlow *LoginFlow) error {
	return sealedInsert[LoginFlow](
		ctx,
		db,
		db.DB(),
		loginFlow.ID,
		`
		INSERT INTO login_flows (
			id, user_id, account_id, token, stage, created_at
		) VALUES ($1, $2, $3, $4, $5, $6)
		`,
		loginFlow.ID,
		loginFlow.UserID,
		loginFlow.AccountID,
		db.config.Keys.Hash(loginFlow.Token),
		loginFlow.Stage,
		loginFlow.CreatedAt,
	)
}

func (db *Database) UpdateLoginFlow(ctx context.Context, loginFlow *LoginFlow) error {
	_, err := sealedUpdate[LoginFlow](
		ctx,
		db,
		db.DB(),
		[]string{loginFlow.ID},
		`
		UPDATE login_flows
		SET stage = $1
		WHERE id = ANY($2)
		`,
		loginFlow.Stage,
	)

	return err
}

func (db *Database) CompleteRequiredPasswordChange(ctx context.Context, loginFlow *LoginFlow, hashed string, alg password.Algorithm) (bool, error) {
	tx, err := db.DB().BeginTxx(ctx, nil)
	if err != nil {
		return false, err
	}

	defer tx.Rollback()

	if consumed, err := consumeLoginFlow(ctx, tx, loginFlow, StagePasswordChange); err != nil || !consumed {
		return false, err
	}

	accounts, err := list[Account](
		ctx,
		db,
		tx,
		`SELECT * FROM accounts WHERE user_id = $1 AND type = 'internal' AND password_change_required`,
		loginFlow.UserID,
	)

	if err != nil {
		return false, err
	}

	accountIDs := make([]string, len(accounts))
	for idx, account := range accounts {
		accountIDs[idx] = account.ID
	}

	affected, err := sealedUpdate[Account](
		ctx,
		db,
		tx,
		accountIDs,
		`
		UPDATE accounts
		SET password = $1, password_alg = $2, password_change_required = FALSE
		WHERE password_change_required AND id = ANY($3)
		`,
		hashed,
		alg,
	)

	if err != nil || affected == 0 {
		return false, err
	}

	if err := db.revokeOtherSessions(ctx, tx, loginFlow.UserID, ""); err != nil {
		return false, err
	}

	return true, tx.Commit()
}

func (db *Database) CompleteRequiredBirthday(ctx context.Context, loginFlow *LoginFlow, birthday *models.Date) (bool, error) {
	tx, err := db.DB().BeginTxx(ctx, nil)
	if err != nil {
		return false, err
	}

	defer tx.Rollback()

	if consumed, err := consumeLoginFlow(ctx, tx, loginFlow, StageBirthday); err != nil || !consumed {
		return false, err
	}

	affected, err := sealedUpdate[User](
		ctx,
		db,
		tx,
		[]string{loginFlow.UserID},
		`UPDATE users SET birthday = $1 WHERE birthday IS NULL AND id = ANY($2)`,
		birthday,
	)

	if err != nil || affected == 0 {
		return false, err
	}

	return true, tx.Commit()
}

func consumeLoginFlow(ctx context.Context, execer sqlx.ExecerContext, loginFlow *LoginFlow, stage LoginFlowStage) (bool, error) {
	consumed, err := execer.ExecContext(
		ctx,
		`DELETE FROM login_flows WHERE id = $1 AND stage = $2`,
		loginFlow.ID,
		stage,
	)

	if err != nil {
		return false, err
	}

	affected, err := consumed.RowsAffected()
	return affected > 0, err
}

func (db *Database) DeleteDeadLoginFlows(ctx context.Context) (int64, error) {
	result, err := db.DB().ExecContext(
		ctx,
		`DELETE FROM login_flows WHERE created_at < $1`,
		time.Now().Add(-time.Hour),
	)

	if err != nil {
		return 0, err
	}

	return result.RowsAffected()
}

func (db *Database) GetLoginFlowCount(ctx context.Context) (int, error) {
	count, err := one[int](ctx, db, db.DB(), `SELECT COUNT(*) FROM login_flows`)

	if err != nil {
		return 0, err
	}

	return count, nil
}

func (db *Database) GetLoginFlowsByUserID(ctx context.Context, userID string) []LoginFlow {
	loginFlows, err := list[LoginFlow](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM login_flows WHERE user_id = $1 ORDER BY created_at DESC`,
		userID,
	)

	if err != nil {
		slog.Error("failed to get user login flows", "err", err)
		return []LoginFlow{}
	}

	return loginFlows
}
