-- +goose Up
CREATE TABLE integrity_state (
    name VARCHAR(64) PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    mac TEXT NOT NULL
);

ALTER TABLE security_alerts ADD COLUMN mac TEXT;
ALTER TABLE application_grants ADD COLUMN mac TEXT;
ALTER TABLE application_scopes ADD COLUMN mac TEXT;
ALTER TABLE token_revocations ADD COLUMN mac TEXT;
ALTER TABLE login_attempts ADD COLUMN mac TEXT;

ALTER TABLE sessions ADD COLUMN mac TEXT;
ALTER TABLE sessions ALTER COLUMN ip_address TYPE TEXT;
ALTER TABLE authorization_codes ADD COLUMN mac TEXT;
ALTER TABLE device_authorizations ADD COLUMN mac TEXT;
ALTER TABLE password_resets ADD COLUMN mac TEXT;
ALTER TABLE user_invites ADD COLUMN mac TEXT;
ALTER TABLE login_flows ADD COLUMN mac TEXT;
ALTER TABLE passkey_challenges ADD COLUMN mac TEXT;
ALTER TABLE user_emails ADD COLUMN mac TEXT;
ALTER TABLE users ADD COLUMN mac TEXT, ADD COLUMN security_digest TEXT;
ALTER TABLE totp ADD COLUMN mac TEXT;
ALTER TABLE passkeys ADD COLUMN mac TEXT;
ALTER TABLE backup_codes ADD COLUMN mac TEXT;
ALTER TABLE accounts ADD COLUMN mac TEXT;
ALTER TABLE roles ADD COLUMN mac TEXT;
ALTER TABLE role_bindings ADD COLUMN mac TEXT;
ALTER TABLE permissions ADD COLUMN mac TEXT;
ALTER TABLE permission_bindings ADD COLUMN mac TEXT;
ALTER TABLE applications ADD COLUMN mac TEXT;
ALTER TABLE applications ALTER COLUMN token_duration SET DEFAULT 300;
ALTER TABLE application_role_bindings ADD COLUMN mac TEXT;
ALTER TABLE signing_keys ADD COLUMN mac TEXT;
ALTER TABLE settings ADD COLUMN mac TEXT, ADD COLUMN require_admin_mfa BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE providers ADD COLUMN mac TEXT;
ALTER TABLE providers ALTER COLUMN client_secret TYPE TEXT;
ALTER TABLE user_suspensions ADD COLUMN mac TEXT;
ALTER TABLE impersonations ADD COLUMN mac TEXT;

-- +goose Down
ALTER TABLE impersonations DROP COLUMN mac;
ALTER TABLE user_suspensions DROP COLUMN mac;
ALTER TABLE providers ALTER COLUMN client_secret TYPE VARCHAR(512);
ALTER TABLE providers DROP COLUMN mac;
ALTER TABLE settings DROP COLUMN mac, DROP COLUMN require_admin_mfa;
ALTER TABLE signing_keys DROP COLUMN mac;
ALTER TABLE application_role_bindings DROP COLUMN mac;
ALTER TABLE applications ALTER COLUMN token_duration SET DEFAULT 3600;
ALTER TABLE applications DROP COLUMN mac;
ALTER TABLE permission_bindings DROP COLUMN mac;
ALTER TABLE permissions DROP COLUMN mac;
ALTER TABLE role_bindings DROP COLUMN mac;
ALTER TABLE roles DROP COLUMN mac;
ALTER TABLE accounts DROP COLUMN mac;
ALTER TABLE backup_codes DROP COLUMN mac;
ALTER TABLE passkeys DROP COLUMN mac;
ALTER TABLE totp DROP COLUMN mac;
ALTER TABLE users DROP COLUMN mac, DROP COLUMN security_digest;
ALTER TABLE user_emails DROP COLUMN mac;
ALTER TABLE passkey_challenges DROP COLUMN mac;
ALTER TABLE login_flows DROP COLUMN mac;
ALTER TABLE user_invites DROP COLUMN mac;
ALTER TABLE password_resets DROP COLUMN mac;
ALTER TABLE device_authorizations DROP COLUMN mac;
ALTER TABLE authorization_codes DROP COLUMN mac;
ALTER TABLE sessions ALTER COLUMN ip_address TYPE VARCHAR(100);
ALTER TABLE sessions DROP COLUMN mac;
ALTER TABLE login_attempts DROP COLUMN mac;
ALTER TABLE token_revocations DROP COLUMN mac;
ALTER TABLE application_scopes DROP COLUMN mac;
ALTER TABLE application_grants DROP COLUMN mac;
ALTER TABLE security_alerts DROP COLUMN mac;
DROP TABLE IF EXISTS integrity_state;
