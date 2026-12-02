# Deploying Star

`compose.yaml` runs Star and Postgres with hardened defaults:

- These are recommended defaults, but you can secure further depending on your required needs.
- Secrets are passed as files (`*_FILE`), so they never appear in `docker inspect` or the process environment.
- Postgres has no published port. It sits on an internal network that only Star joins, and every connection needs a password, including `docker exec ... psql` inside the container.
- Star connects as `star`, a dedicated role that is not a superuser and only owns the `star` database.
- Both containers run with a read-only root filesystem, every capability dropped (Postgres keeps only what its entrypoint needs) and `no-new-privileges`.

## First run

```sh
mkdir -m 700 secrets
openssl rand -hex 32 > secrets/app_token
openssl rand -hex 24 > secrets/postgres_password
openssl rand -hex 24 | tr -d '\n' > secrets/star_db_password
printf 'postgres://star:%s@postgres:5432/star?sslmode=disable' "$(cat secrets/star_db_password)" > secrets/database_url
chmod 444 secrets/*
docker compose up -d
```

Set `SERVER_URL` and `ORIGIN` before starting, and pin the image to a version or digest. The `secrets` directory is the only place `APP_TOKEN` should exist. Remember to keep it out of backups if you take any sort of disk backups.

## Reverse proxy

Only trust a proxy whose address nothing else can share. Docker's published ports make every connection from the host appear to come from the bridge gateway, so `TRUSTED_PROXIES=<gateway>` also trusts any other process on that host. Run the proxy (or a tunnel) inside the compose project, trust its container address, and drop `ports:` from Star.

## Rotating APP_TOKEN

Star derives a separate key from `APP_TOKEN` for each purpose. Every encrypted value and every record signature carries the ID of the key that produced it, so the token can be rotated without downtime.

1. Put the new token in `secrets/app_token` and the old one in `secrets/app_token_previous`, add `APP_TOKEN_PREVIOUS_FILE: /run/secrets/app_token_previous` and the secret to the `star` service, then restart.
2. Star re-signs every record during startup, re-encrypts stored secrets in the background, and keeps accepting existing sessions, codes and client secrets that were hashed with the previous token.
3. Once a full session lifetime has passed, remove the previous token and restart.

If the old token may have leaked, also set `APP_TOKEN_COMPROMISED: "true"` and `ALLOW_RESIGNING: "true"` for the restart, after reviewing the database. Star then revokes every session and pending sign-in once, signs every protected record again with the new token, stops accepting anything hashed with the previous token, and raises a security alert. Confidential applications that have not signed in since the last rotation need a new client secret. Remove both variables after the rotation.

## Integrity checks

Star signs security-relevant records and ignores any record that was changed outside of it, raising a security alert. Startup refuses to continue if protected tables gained triggers, rules, policies or changed defaults. `ALLOW_RESIGNING=true` accepts the database as it is and signs everything again; only set it for one restart after reviewing the database.

## Existing installations

To move an existing install that connects as `postgres`, connect as `postgres` and run the following, with the password from `secrets/star_db_password`:

```sql
CREATE ROLE star LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE PASSWORD '<password>';
ALTER DATABASE star OWNER TO star;
\c star
ALTER SCHEMA public OWNER TO star;
DO $$
DECLARE item record;
BEGIN
    FOR item IN SELECT tablename FROM pg_tables WHERE schemaname = 'public' LOOP
        EXECUTE format('ALTER TABLE public.%I OWNER TO star', item.tablename);
    END LOOP;
    FOR item IN SELECT sequencename FROM pg_sequences WHERE schemaname = 'public' LOOP
        EXECUTE format('ALTER SEQUENCE public.%I OWNER TO star', item.sequencename);
    END LOOP;
END $$;
```

Then mount `pg_hba.conf` and pass `-c hba_file=...` as `compose.yaml` does. This removes the `trust` entries the official image creates. `initdb/` only runs on an empty data directory.
