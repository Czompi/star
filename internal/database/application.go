package database

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/lib/pq"
	"github.com/tubblelive/star/internal/cryptography"
	"github.com/tubblelive/star/internal/database/models"
	"github.com/tubblelive/star/internal/tampering"
	"github.com/vinovest/sqlx"
)

type ApplicationKind string

const ApplicationKey = "app"
const ApplicationRoleBindingKey = "arb"

const (
	ApplicationKindPublic       ApplicationKind = "public"
	ApplicationKindConfidential ApplicationKind = "confidential"
)

var ApplicationKinds = []ApplicationKind{
	ApplicationKindPublic, ApplicationKindConfidential,
}

type ApplicationConsent string

const (
	ApplicationConsentDefault  ApplicationConsent = "default"
	ApplicationConsentExplicit ApplicationConsent = "explicit"
	ApplicationConsentImplicit ApplicationConsent = "implicit"
)

var ApplicationConsents = []ApplicationConsent{
	ApplicationConsentDefault, ApplicationConsentExplicit, ApplicationConsentImplicit,
}

type Application struct {
	tampering.Seal
	ID               string             `json:"id"`
	Kind             ApplicationKind    `json:"kind"`
	Name             string             `json:"name"`
	Namespace        string             `json:"namespace"`
	ApplicationURL   string             `json:"application_url" db:"application_url"`
	ClientID         string             `json:"client_id" db:"client_id"`
	ClientSecret     *string            `json:"-" db:"client_secret"`
	Internal         bool               `json:"internal"`
	Consent          ApplicationConsent `json:"consent"`
	TokenDuration    models.Seconds     `json:"token_duration" db:"token_duration"`
	SessionDuration  models.Seconds     `json:"session_duration" db:"session_duration"`
	RedirectURIs     pq.StringArray     `json:"redirect_uris" db:"redirect_uris"`
	DevelopmentMode  bool               `json:"development_mode" db:"development_mode"`
	DeviceFlow       bool               `json:"device_flow" db:"device_flow"`
	PrivilegedScopes bool               `json:"privileged_scopes" db:"privileged_scopes"`
	SigningAlgorithm KeyAlgorithm       `json:"signing_algorithm" db:"signing_algorithm"`
	RoleRestricted   bool               `json:"role_restricted" db:"role_restricted"`
	CreatedAt        time.Time          `json:"created_at" db:"created_at"`
}

type ApplicationRoleBinding struct {
	tampering.Seal
	ID            string    `json:"id"`
	ApplicationID string    `json:"application_id" db:"application_id"`
	RoleID        string    `json:"role_id" db:"role_id"`
	CreatedAt     time.Time `json:"created_at" db:"created_at"`
}

func (application *Application) SealTable() string {
	return "applications"
}

func (application *Application) SealID() string {
	return application.ID
}

func (binding *ApplicationRoleBinding) SealTable() string {
	return "application_role_bindings"
}

func (binding *ApplicationRoleBinding) SealID() string {
	return binding.ID
}

func CreateApplicationSecret() string {
	return cryptography.CreateSecureString(48)
}

func (db *Database) HashApplicationSecret(secret string) string {
	return db.config.Keys.Hash(secret)
}

func (db *Database) VerifyApplicationSecret(ctx context.Context, application *Application, secret string) bool {
	if application.ClientSecret == nil || secret == "" {
		return false
	}

	stored := *application.ClientSecret
	matched := slices.ContainsFunc(db.config.Keys.Hashes(secret), func(hash string) bool {
		return subtle.ConstantTimeCompare([]byte(stored), []byte(hash)) == 1
	})

	if !matched {
		return false
	}

	current := db.config.Keys.Hash(secret)
	if stored == current {
		return true
	}

	_, err := sealedUpdate[Application](
		ctx,
		db,
		db.DB(),
		[]string{application.ID},
		`UPDATE applications SET client_secret = $1 WHERE client_secret = $2 AND id = ANY($3)`,
		current,
		stored,
	)

	if err != nil {
		slog.Warn("failed to re-hash application secret with the current key", "application", application.ID, "err", err)
	} else {
		application.ClientSecret = &current
	}

	return true
}

func (db *Database) GetApplicationByID(ctx context.Context, id string) *Application {
	application, err := one[Application](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM applications WHERE id = $1 LIMIT 1`,
		id,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		slog.Error("failed to get application by id", "err", err)
		return nil
	}

	return &application
}

func (db *Database) GetApplicationByClientID(ctx context.Context, clientID string) *Application {
	application, err := one[Application](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM applications WHERE client_id = $1 LIMIT 1`,
		clientID,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		slog.Error("failed to get application by client id", "err", err)
		return nil
	}

	return &application
}

func (db *Database) GetApplicationByName(ctx context.Context, name string) *Application {
	application, err := one[Application](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM applications WHERE name = $1 LIMIT 1`,
		name,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		slog.Error("failed to get application by name", "err", err)
		return nil
	}

	return &application
}

func (db *Database) GetApplicationByNamespace(ctx context.Context, namespace string) *Application {
	application, err := one[Application](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM applications WHERE namespace = $1 LIMIT 1`,
		namespace,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		slog.Error("failed to get application by namespace", "err", err)
		return nil
	}

	return &application
}

func (db *Database) CreateApplication(ctx context.Context, application *Application) error {
	return sealedInsert[Application](
		ctx,
		db,
		db.DB(),
		application.ID,
		`
		INSERT INTO applications (
			id, kind, name, namespace, application_url, client_id,
			client_secret, internal, token_duration,
			session_duration, redirect_uris, development_mode,
			created_at, consent, privileged_scopes, signing_algorithm
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
		`,
		application.ID,
		application.Kind,
		application.Name,
		application.Namespace,
		application.ApplicationURL,
		application.ClientID,
		application.ClientSecret,
		application.Internal,
		application.TokenDuration,
		application.SessionDuration,
		application.RedirectURIs,
		application.DevelopmentMode,
		application.CreatedAt,
		application.Consent,
		application.PrivilegedScopes,
		application.SigningAlgorithm,
	)
}

func (db *Database) UpdateApplication(ctx context.Context, application *Application) error {
	return db.updateApplication(ctx, db.DB(), application)
}

func (db *Database) updateApplication(ctx context.Context, execer sqlx.ExtContext, application *Application) error {
	_, err := sealedUpdate[Application](
		ctx,
		db,
		execer,
		[]string{application.ID},
		`
		UPDATE applications
		SET name = $1, application_url = $2, client_id = $3,
		client_secret = $4, internal = $5, token_duration = $6,
		session_duration = $7, redirect_uris = $8, development_mode = $9,
		kind = $10, namespace = $11, consent = $12, privileged_scopes = $13,
		signing_algorithm = $14, role_restricted = $15, device_flow = $16
		WHERE id = ANY($17)
		`,
		application.Name,
		application.ApplicationURL,
		application.ClientID,
		application.ClientSecret,
		application.Internal,
		application.TokenDuration,
		application.SessionDuration,
		application.RedirectURIs,
		application.DevelopmentMode,
		application.Kind,
		application.Namespace,
		application.Consent,
		application.PrivilegedScopes,
		application.SigningAlgorithm,
		application.RoleRestricted,
		application.DeviceFlow,
	)

	return err
}

func (db *Database) UpdateApplicationWithRoles(ctx context.Context, application *Application, roleIDs []string) error {
	tx, err := db.DB().BeginTxx(ctx, nil)
	if err != nil {
		return err
	}

	defer tx.Rollback()

	if err := db.updateApplication(ctx, tx, application); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM application_role_bindings WHERE application_id = $1`, application.ID); err != nil {
		return err
	}

	for _, roleID := range roleIDs {
		bindingID := CreateID(ApplicationRoleBindingKey)

		err := sealedInsert[ApplicationRoleBinding](
			ctx,
			db,
			tx,
			bindingID,
			`
			INSERT INTO application_role_bindings (
				id, application_id, role_id, created_at
			) VALUES ($1, $2, $3, $4)
			`,
			bindingID,
			application.ID,
			roleID,
			time.Now(),
		)

		if err != nil {
			return err
		}
	}

	if application.RoleRestricted {
		err = db.revoke(
			ctx,
			tx,
			RevocationKindSession,
			RevocationReasonAppAccessChanged,
			`
			DELETE FROM sessions
			WHERE application_id = $1 AND user_id NOT IN (
				SELECT role_bindings.user_id FROM role_bindings
				INNER JOIN application_role_bindings ON role_bindings.role_id = application_role_bindings.role_id
				WHERE application_role_bindings.application_id = $1
			)
			RETURNING family_id AS subject, user_id
			`,
			application.ID,
		)

		if err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (db *Database) GetApplicationRoleIDs(ctx context.Context, applicationID string) []string {
	bindings, err := list[ApplicationRoleBinding](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM application_role_bindings WHERE application_id = $1`,
		applicationID,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return []string{}
	} else if err != nil {
		slog.Error("failed to get application roles", "err", err, "application", applicationID)
		return []string{}
	}

	roleIDs := make([]string, len(bindings))
	for idx, binding := range bindings {
		roleIDs[idx] = binding.RoleID
	}

	return roleIDs
}

func (db *Database) GetAllApplicationRoleBindings(ctx context.Context) []ApplicationRoleBinding {
	bindings, err := list[ApplicationRoleBinding](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM application_role_bindings`,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return []ApplicationRoleBinding{}
	} else if err != nil {
		slog.Error("failed to get all application role bindings", "err", err)
		return []ApplicationRoleBinding{}
	}

	return bindings
}

func (db *Database) UserCanAccessApplication(ctx context.Context, userID string, application *Application) bool {
	if !application.RoleRestricted {
		return true
	}

	roles, err := db.userRoles(ctx, userID, false)
	if err != nil {
		slog.Error("failed to check application access", "err", err, "user", userID, "application", application.ID)
		return false
	}

	allowed := db.GetApplicationRoleIDs(ctx, application.ID)
	return slices.ContainsFunc(roles, func(role Role) bool {
		return slices.Contains(allowed, role.ID)
	})
}

func (db *Database) DeleteApplicationByID(ctx context.Context, id string) error {
	tx, err := db.DB().BeginTxx(ctx, nil)
	if err != nil {
		return err
	}

	defer tx.Rollback()

	err = db.revoke(
		ctx,
		tx,
		RevocationKindSession,
		RevocationReasonAppDeleted,
		`DELETE FROM sessions WHERE application_id = $1 RETURNING family_id AS subject, user_id`,
		id,
	)

	if err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM applications WHERE id = $1`, id); err != nil {
		return err
	}

	return tx.Commit()
}

func (db *Database) GetApplications(ctx context.Context) []Application {
	applications, err := list[Application](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM applications ORDER BY created_at DESC`,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return []Application{}
	} else if err != nil {
		slog.Error("failed to get applications", "err", err)
		return []Application{}
	}

	return applications
}

func (db *Database) GetLongestTokenDuration(ctx context.Context) (time.Duration, error) {
	seconds, err := one[int](
		ctx,
		db,
		db.DB(),
		`SELECT COALESCE(MAX(token_duration), 0) FROM applications`,
	)

	if err != nil {
		return 0, err
	}

	return time.Duration(seconds) * time.Second, nil
}

func (db *Database) GetApplicationCount(ctx context.Context) (int, error) {
	count, err := one[int](ctx, db, db.DB(), `SELECT COUNT(*) FROM applications`)

	if err != nil {
		return 0, err
	}

	return count, nil
}
