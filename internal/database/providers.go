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

const ProviderKey = "prov"

type Provider struct {
	tampering.Seal
	ID               string         `json:"id"`
	Name             string         `json:"name"`
	Icon             string         `json:"icon"`
	Order            int            `json:"order" db:"display_order"`
	ClientID         string         `json:"client_id" db:"client_id"`
	ClientSecret     string         `json:"-" db:"client_secret"`
	Scopes           pq.StringArray `json:"scopes"`
	OIDCUrl          *string        `json:"oidc_url" db:"oidc_url"`
	AuthorizationURL *string        `json:"authorization_url" db:"authorization_url"`
	TokenURL         *string        `json:"token_url" db:"token_url"`
	UserinfoURL      *string        `json:"userinfo_url" db:"userinfo_url"`
	TrustEmail       bool           `json:"trust_email" db:"trust_email"`
	Enabled          bool           `json:"enabled"`
	CreatedAt        time.Time      `json:"created_at" db:"created_at"`
}

func (p *Provider) SealTable() string {
	return "providers"
}

func (p *Provider) SealID() string {
	return p.ID
}

func (db *Database) decryptProvider(provider *Provider) error {
	clientSecret, err := db.config.Keys.Decrypt(provider.ClientSecret, "providers", "client_secret", provider.ID)
	if err != nil {
		return err
	}

	provider.ClientSecret = clientSecret
	return nil
}

func (db *Database) GetProviders(ctx context.Context) []Provider {
	providers, err := list[Provider](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM providers ORDER BY display_order, created_at`,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return []Provider{}
	} else if err != nil {
		slog.Error("failed to get providers", "err", err)
		return []Provider{}
	}

	for idx := range providers {
		if err := db.decryptProvider(&providers[idx]); err != nil {
			slog.Error("failed to decrypt provider client secret", "err", err)
			return []Provider{}
		}
	}

	return providers
}

func (db *Database) GetProviderByID(ctx context.Context, id string) *Provider {
	provider, err := one[Provider](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM providers WHERE id = $1 LIMIT 1`,
		id,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		slog.Error("failed to get provider by id", "err", err)
		return nil
	}

	if err := db.decryptProvider(&provider); err != nil {
		slog.Error("failed to decrypt provider client secret", "err", err)
		return nil
	}

	return &provider
}

func (db *Database) GetProviderByName(ctx context.Context, name string) *Provider {
	provider, err := one[Provider](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM providers WHERE name = $1 LIMIT 1`,
		name,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		slog.Error("failed to get provider by name", "err", err)
		return nil
	}

	if err := db.decryptProvider(&provider); err != nil {
		slog.Error("failed to decrypt provider client secret", "err", err)
		return nil
	}

	return &provider
}

func (db *Database) CreateProvider(ctx context.Context, provider *Provider) error {
	clientSecret, err := db.config.Keys.Encrypt(provider.ClientSecret, "providers", "client_secret", provider.ID)
	if err != nil {
		return err
	}

	return sealedInsert[Provider](
		ctx,
		db,
		db.DB(),
		provider.ID,
		`
		INSERT INTO providers (
			id, name, icon, display_order, client_id, client_secret,
			scopes, oidc_url, authorization_url, token_url, userinfo_url,
			trust_email, enabled, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		`,
		provider.ID,
		provider.Name,
		provider.Icon,
		provider.Order,
		provider.ClientID,
		clientSecret,
		provider.Scopes,
		provider.OIDCUrl,
		provider.AuthorizationURL,
		provider.TokenURL,
		provider.UserinfoURL,
		provider.TrustEmail,
		provider.Enabled,
		provider.CreatedAt,
	)
}

func (db *Database) UpdateProvider(ctx context.Context, provider *Provider) error {
	clientSecret, err := db.config.Keys.Encrypt(provider.ClientSecret, "providers", "client_secret", provider.ID)
	if err != nil {
		return err
	}

	_, err = sealedUpdate[Provider](
		ctx,
		db,
		db.DB(),
		[]string{provider.ID},
		`
		UPDATE providers
		SET name = $1, icon = $2, display_order = $3, client_id = $4,
		client_secret = $5, scopes = $6, oidc_url = $7,
		authorization_url = $8, token_url = $9, userinfo_url = $10,
		trust_email = $11, enabled = $12
		WHERE id = ANY($13)
		`,
		provider.Name,
		provider.Icon,
		provider.Order,
		provider.ClientID,
		clientSecret,
		provider.Scopes,
		provider.OIDCUrl,
		provider.AuthorizationURL,
		provider.TokenURL,
		provider.UserinfoURL,
		provider.TrustEmail,
		provider.Enabled,
	)

	return err
}

func (db *Database) DeleteProviderByID(ctx context.Context, id string) error {
	_, err := db.DB().ExecContext(
		ctx,
		`DELETE FROM providers WHERE id = $1`,
		id,
	)

	return err
}
