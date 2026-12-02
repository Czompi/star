package database

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/lib/pq"
	"github.com/tubblelive/star/internal/database/models"
	"github.com/tubblelive/star/internal/tampering"
	"github.com/vinovest/sqlx"
)

const UserKey = "usr"

type UserType string

const (
	UserTypeRegular UserType = "regular"
	UserTypeService UserType = "service"
)

type User struct {
	tampering.Seal
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	Type           UserType     `json:"type"`
	FirstName      *string      `json:"first_name" db:"first_name"`
	LastName       *string      `json:"last_name" db:"last_name"`
	ProfilePicture *string      `json:"profile_picture" db:"profile_picture"`
	Birthday       *models.Date `json:"birthday" db:"birthday"`
	SecurityDigest *string      `json:"-" db:"security_digest"`
	CreatedAt      time.Time    `json:"created_at" db:"created_at"`
}

func (u *User) SealTable() string {
	return "users"
}

func (u *User) SealID() string {
	return u.ID
}

func (db *Database) GetUserByID(ctx context.Context, id string) *User {
	user, err := one[User](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM users WHERE id = $1 LIMIT 1`,
		id,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		slog.Error("failed to get user by id", "err", err)
		return nil
	}

	return &user
}

func (db *Database) GetUsers(ctx context.Context, userType UserType, page int, limit int) []User {
	users, err := list[User](
		ctx,
		db,
		db.DB(),
		`
		SELECT * FROM users
		WHERE $1 = '' OR type = $1
		ORDER BY created_at DESC
		LIMIT $2 OFFSET $3
		`,
		userType, limit, (page-1)*limit,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return []User{}
	} else if err != nil {
		slog.Error("failed to get users", "err", err)
		return []User{}
	}

	return users
}

func (db *Database) SearchUsers(ctx context.Context, query string, userType UserType, page int, limit int) []User {
	users, err := list[User](
		ctx,
		db,
		db.DB(),
		`
		SELECT * FROM users
		WHERE id IN (
			SELECT id FROM users WHERE name ILIKE '%' || $1 || '%'
			UNION
			SELECT user_id FROM user_emails WHERE email ILIKE '%' || $1 || '%'
		) AND ($2 = '' OR type = $2)
		ORDER BY created_at DESC
		LIMIT $3 OFFSET $4
		`,
		query, userType, limit, (page-1)*limit,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return []User{}
	} else if err != nil {
		slog.Error("failed to search users", "err", err)
		return []User{}
	}

	return users
}

func (db *Database) GetUserByName(ctx context.Context, name string) *User {
	user, err := one[User](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM users WHERE LOWER(name) = LOWER($1) LIMIT 1`,
		name,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		slog.Error("failed to get user by name", "err", err)
		return nil
	}

	return &user
}

func (db *Database) GetUsersByName(ctx context.Context, name string) []User {
	users, err := list[User](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM users WHERE LOWER(name) = LOWER($1)`,
		name,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return []User{}
	} else if err != nil {
		slog.Error("failed to get users by name", "err", err)
		return []User{}
	}

	return users
}

func (db *Database) GetUsersByVerifiedEmail(ctx context.Context, email string) []User {
	emails, err := list[UserEmail](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM user_emails WHERE LOWER(email) = LOWER($1) AND verified = true`,
		email,
	)

	if err != nil {
		slog.Error("failed to get verified emails", "err", err)
		return []User{}
	}

	userIDs := make([]string, len(emails))
	for idx, verified := range emails {
		userIDs[idx] = verified.UserID
	}

	users, err := list[User](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM users WHERE id = ANY($1)`,
		pq.StringArray(userIDs),
	)

	if errors.Is(err, sql.ErrNoRows) {
		return []User{}
	} else if err != nil {
		slog.Error("failed to get users by email", "err", err)
		return []User{}
	}

	return users
}

func (db *Database) DeleteUser(ctx context.Context, id string) error {
	tx, err := db.DB().BeginTxx(ctx, nil)
	if err != nil {
		return err
	}

	defer tx.Rollback()

	if err := db.revokeUser(ctx, tx, id, RevocationReasonUserDeleted); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, id); err != nil {
		return err
	}

	return tx.Commit()
}

func (db *Database) UpdateUser(ctx context.Context, user *User) error {
	return db.updateUser(ctx, db.DB(), user)
}

func (db *Database) updateUser(ctx context.Context, execer sqlx.ExtContext, user *User) error {
	_, err := sealedUpdate[User](
		ctx,
		db,
		execer,
		[]string{user.ID},
		`
		UPDATE users
		SET name = $1, first_name = $2, last_name = $3, profile_picture = $4, birthday = $5
		WHERE id = ANY($6)
		`,
		user.Name,
		user.FirstName,
		user.LastName,
		user.ProfilePicture,
		user.Birthday,
	)

	return err
}

func (db *Database) SetUserType(ctx context.Context, id string, userType UserType) error {
	tx, err := db.DB().BeginTxx(ctx, nil)
	if err != nil {
		return err
	}

	defer tx.Rollback()

	if _, err := sealedUpdate[User](ctx, db, tx, []string{id}, `UPDATE users SET type = $1 WHERE id = ANY($2)`, userType); err != nil {
		return err
	}

	if err := db.revokeUserSessions(ctx, tx, id, RevocationReasonUserTypeChanged); err != nil {
		return err
	}

	return tx.Commit()
}

func (db *Database) CreateUserIdentity(ctx context.Context, user *User, email *UserEmail, account *Account) error {
	tx, err := db.DB().BeginTxx(ctx, nil)
	if err != nil {
		return err
	}

	defer tx.Rollback()

	if err := db.insertUser(ctx, tx, user); err != nil {
		return duplicate(err)
	}

	if email != nil {
		if err := db.insertEmail(ctx, tx, email); err != nil {
			return duplicate(err)
		}
	}

	if err := db.insertAccount(ctx, tx, account); err != nil {
		return duplicate(err)
	}

	return tx.Commit()
}

func (db *Database) CreateUser(ctx context.Context, user *User) error {
	return duplicate(db.insertUser(ctx, db.DB(), user))
}

func (db *Database) insertUser(ctx context.Context, execer sqlx.ExtContext, user *User) error {
	if user.Type == "" {
		user.Type = UserTypeRegular
	}

	return sealedInsert[User](
		ctx,
		db,
		execer,
		user.ID,
		`
		INSERT INTO users (id, name, type, first_name, last_name, profile_picture, birthday, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		`,
		user.ID,
		user.Name,
		user.Type,
		user.FirstName,
		user.LastName,
		user.ProfilePicture,
		user.Birthday,
		user.CreatedAt,
	)
}

func (db *Database) GetUserCount(ctx context.Context) (int, error) {
	count, err := one[int](ctx, db, db.DB(), `SELECT COUNT(*) FROM users`)

	if err != nil {
		return 0, err
	}

	return count, nil
}

func (db *Database) FindUserIDs(ctx context.Context, search string, limit int) ([]string, error) {
	return list[string](
		ctx,
		db,
		db.DB(),
		`
		SELECT id FROM users
		WHERE name ILIKE '%' || $1 || '%'
		   OR id IN (SELECT user_id FROM user_emails WHERE LOWER(email) = LOWER($1))
		ORDER BY LOWER(name) = LOWER($1) DESC, LENGTH(name)
		LIMIT $2
		`,
		search,
		limit,
	)
}
