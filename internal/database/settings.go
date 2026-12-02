package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/tubblelive/star/internal/birthday"
	"github.com/tubblelive/star/internal/captcha"
	"github.com/tubblelive/star/internal/cryptography"
	"github.com/tubblelive/star/internal/database/models"
	"github.com/tubblelive/star/internal/email"
	"github.com/tubblelive/star/internal/password"
	"github.com/tubblelive/star/internal/tampering"
)

type Settings struct {
	tampering.Seal
	ID                     int                       `json:"id"`
	AllowRegistration      bool                      `json:"allow_registration" db:"allow_registration"`
	AllowLogins            bool                      `json:"allow_logins" db:"allow_logins"`
	EmailCodeLength        int                       `json:"email_code_length" db:"email_code_length"`
	EmailVerification      bool                      `json:"email_verification" db:"email_verification"`
	EmailDomainMode        email.DomainMode          `json:"email_domain_mode" db:"email_domain_mode"`
	EmailDomains           models.JSONData[[]string] `json:"email_domains" db:"email_domains"`
	BlockDisposableEmails  bool                      `json:"block_disposable_emails" db:"block_disposable_emails"`
	TrackBirthdays         bool                      `json:"track_birthdays" db:"track_birthdays"`
	MinimumAge             int                       `json:"minimum_age" db:"minimum_age"`
	AuditRetentionDays     *int                      `json:"audit_retention_days" db:"audit_retention_days"`
	AuditAnonymize         bool                      `json:"audit_anonymize" db:"audit_anonymize"`
	PasswordSettings       string                    `json:"password_settings" db:"password_settings"`
	EmailProvider          email.Provider            `json:"email_provider" db:"email_provider"`
	EmailSender            string                    `json:"email_sender" db:"email_sender"`
	SMTPHost               string                    `json:"smtp_host" db:"smtp_host"`
	SMTPPort               int                       `json:"smtp_port" db:"smtp_port"`
	SMTPUsername           string                    `json:"smtp_username" db:"smtp_username"`
	SMTPPassword           string                    `json:"-" db:"smtp_password"`
	ResendAPIKey           string                    `json:"-" db:"resend_api_key"`
	CaptchaProvider        captcha.Provider          `json:"captcha_provider" db:"captcha_provider"`
	TurnstileSiteKey       string                    `json:"turnstile_site_key" db:"turnstile_site_key"`
	TurnstileSecretKey     string                    `json:"-" db:"turnstile_secret_key"`
	LockoutThreshold       int                       `json:"lockout_threshold" db:"lockout_threshold"`
	LockoutWindowMinutes   int                       `json:"lockout_window_minutes" db:"lockout_window_minutes"`
	LockoutDurationMinutes int                       `json:"lockout_duration_minutes" db:"lockout_duration_minutes"`
	RequireAdminMFA        bool                      `json:"require_admin_mfa" db:"require_admin_mfa"`
}

func LockedDownSettings() *Settings {
	passwordSettings, _ := json.Marshal(password.DefaultSettings)

	return &Settings{
		ID:                     1,
		AllowLogins:            true,
		EmailCodeLength:        8,
		EmailVerification:      true,
		EmailDomainMode:        email.DomainModeDisabled,
		BlockDisposableEmails:  true,
		PasswordSettings:       string(passwordSettings),
		EmailProvider:          email.ProviderDisabled,
		SMTPPort:               587,
		CaptchaProvider:        captcha.ProviderDisabled,
		LockoutThreshold:       10,
		LockoutWindowMinutes:   5,
		LockoutDurationMinutes: 60,
		RequireAdminMFA:        true,
	}
}

func (s *Settings) SealTable() string {
	return "settings"
}

func (s *Settings) SealID() string {
	return strconv.Itoa(s.ID)
}

func (s *Settings) GetEmailConfig() email.Config {
	return email.Config{
		Provider:     s.EmailProvider,
		Sender:       s.EmailSender,
		SMTPHost:     s.SMTPHost,
		SMTPPort:     s.SMTPPort,
		SMTPUsername: s.SMTPUsername,
		SMTPPassword: s.SMTPPassword,
		ResendAPIKey: s.ResendAPIKey,
	}
}

func (s *Settings) GetCaptchaConfig() captcha.Config {
	return captcha.Config{
		Provider:           s.CaptchaProvider,
		TurnstileSiteKey:   s.TurnstileSiteKey,
		TurnstileSecretKey: s.TurnstileSecretKey,
	}
}

func (s *Settings) secrets() map[string]*string {
	return map[string]*string{
		"smtp_password":        &s.SMTPPassword,
		"resend_api_key":       &s.ResendAPIKey,
		"turnstile_secret_key": &s.TurnstileSecretKey,
	}
}

func (s *Settings) transformSecrets(transform func(value string, context ...string) (string, error)) error {
	for column, secret := range s.secrets() {
		if *secret == "" {
			continue
		}

		transformed, err := transform(*secret, "settings", column, s.SealID())
		if err != nil {
			return err
		}

		*secret = transformed
	}

	return nil
}

func (s *Settings) GetEmailDomainPolicy() email.DomainPolicy {
	return email.DomainPolicy{
		Mode:            s.EmailDomainMode,
		Domains:         s.EmailDomains.Data,
		BlockDisposable: s.BlockDisposableEmails,
	}
}

func (s *Settings) GetAgePolicy() birthday.Policy {
	return birthday.Policy{
		Tracked:    s.TrackBirthdays,
		MinimumAge: s.MinimumAge,
	}
}

func (s *Settings) GetLockoutPolicy() LockoutPolicy {
	return LockoutPolicy{
		Threshold: s.LockoutThreshold,
		Window:    time.Duration(s.LockoutWindowMinutes) * time.Minute,
		Duration:  time.Duration(s.LockoutDurationMinutes) * time.Minute,
	}
}

func (s *Settings) GetPasswordSettings() *password.PasswordSetttings {
	settings := password.DefaultSettings

	if err := json.Unmarshal([]byte(s.PasswordSettings), &settings); err != nil {
		slog.Error("failed to unmarshal password settings", "err", err)
		return &password.DefaultSettings
	}

	return &settings
}

func (s *Settings) GetPasswordHasher() cryptography.PasswordHasher {
	return cryptography.NewPasswordHasher(s.GetPasswordSettings().Algorithm)
}

func (db *Database) GetSettings(ctx context.Context) (*Settings, error) {
	settings, err := one[Settings](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM settings LIMIT 1`,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		slog.Error("failed to get settings, this is a fatal error", "err", err)
		return nil, err
	}

	if err := settings.transformSecrets(db.config.Keys.Decrypt); err != nil {
		slog.Error("failed to decrypt settings secrets", "err", err)
		return nil, err
	}

	return &settings, nil
}

func (db *Database) UpdateSettings(ctx context.Context, settings *Settings) error {
	encrypted := *settings
	if err := encrypted.transformSecrets(db.config.Keys.Encrypt); err != nil {
		return err
	}

	updated, err := sealedUpdate[Settings](
		ctx,
		db,
		db.DB(),
		[]string{encrypted.SealID()},
		`
		UPDATE settings
		SET allow_registration = $1, allow_logins = $2, password_settings = $3, email_code_length = $4,
			audit_retention_days = $5, audit_anonymize = $6, email_verification = $7, email_domain_mode = $8,
			email_domains = $9, block_disposable_emails = $10, minimum_age = $11,
			track_birthdays = $12, email_provider = $13, email_sender = $14, smtp_host = $15,
			smtp_port = $16, smtp_username = $17, smtp_password = $18, resend_api_key = $19,
			captcha_provider = $20, turnstile_site_key = $21, turnstile_secret_key = $22,
			lockout_threshold = $23, lockout_window_minutes = $24, lockout_duration_minutes = $25,
			require_admin_mfa = $26
		WHERE id::text = ANY($27)
		`,
		encrypted.AllowRegistration,
		encrypted.AllowLogins,
		encrypted.PasswordSettings,
		encrypted.EmailCodeLength,
		encrypted.AuditRetentionDays,
		encrypted.AuditAnonymize,
		encrypted.EmailVerification,
		encrypted.EmailDomainMode,
		encrypted.EmailDomains,
		encrypted.BlockDisposableEmails,
		encrypted.MinimumAge,
		encrypted.TrackBirthdays,
		encrypted.EmailProvider,
		encrypted.EmailSender,
		encrypted.SMTPHost,
		encrypted.SMTPPort,
		encrypted.SMTPUsername,
		encrypted.SMTPPassword,
		encrypted.ResendAPIKey,
		encrypted.CaptchaProvider,
		encrypted.TurnstileSiteKey,
		encrypted.TurnstileSecretKey,
		encrypted.LockoutThreshold,
		encrypted.LockoutWindowMinutes,
		encrypted.LockoutDurationMinutes,
		encrypted.RequireAdminMFA,
	)

	if err != nil || updated > 0 {
		return err
	}

	if db.SettingsExists(ctx) {
		return ErrSettingsTampered
	}

	if err := db.SaveDefaultSettings(ctx); err != nil {
		return err
	}

	return db.UpdateSettings(ctx, settings)
}

var ErrSettingsTampered = errors.New("the stored settings failed their integrity check")

func (db *Database) SaveDefaultSettings(ctx context.Context) error {
	passwordSettings, err := json.Marshal(password.DefaultSettings)
	if err != nil {
		slog.Error("failed to marshal default password settings", "err", err)
		return err
	}

	return sealedInsert[Settings](
		ctx,
		db,
		db.DB(),
		"1",
		`
		INSERT INTO settings (id, allow_registration, allow_logins, password_settings, email_code_length)
		VALUES (1, $1, $2, $3, $4)
		`,
		true,
		true,
		passwordSettings,
		8,
	)
}

func (db *Database) SettingsExists(ctx context.Context) bool {
	exists, err := one[bool](
		ctx,
		db,
		db.DB(),
		`SELECT EXISTS(SELECT 1 FROM settings LIMIT 1)`,
	)

	if err != nil {
		slog.Error("failed to check if settings exist", "err", err)
		return false
	}

	return exists
}
