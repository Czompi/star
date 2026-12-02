package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lib/pq"
	"github.com/tubblelive/star/internal/tampering"
	"github.com/vinovest/sqlx"
)

const (
	SecurityAlertRecordTampered SecurityAlertKind = "integrity.record.tampered"
	SecurityAlertUserTampered   SecurityAlertKind = "integrity.user.security_state_changed"
	SecurityAlertTableResealed  SecurityAlertKind = "integrity.table.resealed"
	SecurityAlertMarkerTampered SecurityAlertKind = "integrity.marker.tampered"
	SecurityAlertSchemaChanged  SecurityAlertKind = "integrity.schema.changed"
	SecurityAlertKeyCompromised SecurityAlertKind = "integrity.key.compromised_rotation"
)

var ErrRecordMissing = errors.New("the record no longer exists")
var ErrRecordIntact = errors.New("the record passes its integrity check")

type sealable[E any] interface {
	*E
	tampering.Sealable
}

type reportWindow struct {
	started time.Time
	count   int
}

type tamperReporter struct {
	sync.Mutex
	recent  map[string]time.Time
	windows map[string]*reportWindow
}

func newTamperReporter() *tamperReporter {
	return &tamperReporter{recent: map[string]time.Time{}, windows: map[string]*reportWindow{}}
}

func (r *tamperReporter) allow(table string, key string) (bool, bool) {
	r.Lock()
	defer r.Unlock()

	if reported, ok := r.recent[key]; ok && time.Since(reported) < 10*time.Minute {
		return false, false
	}

	if len(r.recent) > 10000 {
		maps.DeleteFunc(r.recent, func(_ string, reported time.Time) bool {
			return time.Since(reported) >= 10*time.Minute
		})
	}

	window := r.windows[table]
	if window == nil || time.Since(window.started) > time.Minute {
		window = &reportWindow{started: time.Now()}
		r.windows[table] = window
	}

	window.count++
	if window.count > 25 {
		return false, window.count == 26
	}

	r.recent[key] = time.Now()
	return true, false
}

func (db *Database) reportTampered(ctx context.Context, row tampering.Sealable, discard bool) {
	table := row.SealTable()

	discard = discard && isDisposable(row)
	if discard {
		go db.discardTampered(row)
	}

	allowed, overflow := db.reporter.allow(table, table+":"+row.SealID())
	if allowed {
		slog.Error("record failed its integrity check and was ignored", "table", table, "id", row.SealID())
	}

	if overflow {
		slog.Error("more records failed their integrity check than can be reported individually", "table", table)
		db.raiseAlert(ctx, &SecurityAlert{
			Kind:     SecurityAlertRecordTampered,
			Severity: SecurityAlertSeverityHigh,
			Message:  "More " + table + " records failed their integrity check than can be reported individually, they are being ignored",
			Data:     map[string]any{"table": table},
		})
	}

	if !allowed {
		return
	}

	var userID *string
	if owned, ok := row.(tampering.Owned); ok {
		userID = new(owned.SealOwner())
	}

	db.raiseAlert(ctx, &SecurityAlert{
		Kind:     SecurityAlertRecordTampered,
		Severity: SecurityAlertSeverityHigh,
		Message:  "A " + table + " record failed its integrity check and is being ignored, it may have been modified outside of Star",
		UserID:   userID,
		Data: map[string]any{
			"table":    table,
			"record":   row.SealID(),
			"contents": row,
			"deleted":  discard,
		},
	})
}

func isDisposable(row tampering.Sealable) bool {
	_, ok := row.(tampering.Disposable)
	return ok
}

func (db *Database) discardTampered(row tampering.Sealable) {
	_, err := db.DB().ExecContext(
		context.Background(),
		`DELETE FROM `+row.SealTable()+` WHERE `+tampering.KeyColumn(row)+`::text = $1 AND mac IS NOT DISTINCT FROM $2`,
		row.SealID(),
		tampering.MAC(row),
	)

	if err != nil {
		slog.Error("failed to delete tampered record", "table", row.SealTable(), "id", row.SealID(), "err", err)
	}
}

func (db *Database) openAlerts(ctx context.Context, kind SecurityAlertKind, table string) ([]SecurityAlert, error) {
	return list[SecurityAlert](
		ctx,
		db,
		db.DB(),
		`SELECT * FROM security_alerts WHERE kind = $1 AND resolved_at IS NULL AND data->>'table' = $2`,
		kind,
		table,
	)
}

func (db *Database) hasOpenAlert(ctx context.Context, alert *SecurityAlert) bool {
	table, _ := alert.Data["table"].(string)
	record, _ := alert.Data["record"].(string)

	if table == "" {
		return false
	}

	alerts, err := db.openAlerts(ctx, alert.Kind, table)
	if err != nil {
		return false
	}

	return slices.ContainsFunc(alerts, func(open SecurityAlert) bool {
		existing, _ := open.Data["record"].(string)
		return existing == record
	})
}

func (db *Database) raiseAlert(ctx context.Context, alert *SecurityAlert) {
	alert.ID = CreateID(SecurityAlertKey)
	alert.CreatedAt = time.Now()

	go db.createAlert(context.WithoutCancel(ctx), alert)
}

func (db *Database) createAlert(ctx context.Context, alert *SecurityAlert) {
	if db.hasOpenAlert(ctx, alert) {
		return
	}

	if err := db.CreateSecurityAlert(ctx, alert); err != nil {
		slog.Error("failed to create security alert", "err", err, "kind", alert.Kind)
		return
	}

	slog.Warn("security alert fired", "kind", alert.Kind, "severity", alert.Severity, "message", alert.Message)
}

func verifyRows[E any](ctx context.Context, db *Database, rows []E) []E {
	if len(rows) == 0 {
		return rows
	}

	if _, ok := any(&rows[0]).(tampering.Sealable); !ok {
		return rows
	}

	return slices.DeleteFunc(rows, func(row E) bool {
		sealed := any(&row).(tampering.Sealable)
		if tampering.Verify(db.config.Keys, sealed) {
			return false
		}

		db.reportTampered(ctx, sealed, true)
		return true
	})
}

// Helper methods that do integrity checks

func list[T any](ctx context.Context, db *Database, q sqlx.QueryerContext, query string, args ...any) ([]T, error) {
	items, err := sqlx.ListContext[T](ctx, q, query, args...)
	if items == nil {
		items = []T{}
	}

	return verifyRows(ctx, db, items), err
}

func one[T any](ctx context.Context, db *Database, q sqlx.QueryerContext, query string, args ...any) (T, error) {
	item, err := sqlx.OneContext[T](ctx, q, query, args...)
	if err != nil {
		return item, err
	}

	if len(verifyRows(ctx, db, []T{item})) == 0 {
		var zero T
		return zero, sql.ErrNoRows
	}

	return item, nil
}

func (db *Database) transaction(ctx context.Context, q sqlx.ExtContext, fn func(tx sqlx.ExtContext) error) error {
	if _, inTransaction := q.(*sqlx.Tx); inTransaction {
		return fn(q)
	}

	tx, err := db.DB().BeginTxx(ctx, nil)
	if err != nil {
		return err
	}

	defer tx.Rollback()

	if err := fn(tx); err != nil {
		return err
	}

	return tx.Commit()
}

func keyColumn[E any, T sealable[E]]() string {
	return tampering.KeyColumn(T(new(E)))
}

func selectByKeys[E any, T sealable[E]](ctx context.Context, tx sqlx.QueryerContext, keys []string, suffix string) ([]E, error) {
	table := T(new(E)).SealTable()
	return sqlx.ListContext[E](ctx, tx, `SELECT * FROM `+table+` WHERE `+keyColumn[E, T]()+`::text = ANY($1)`+suffix, pq.StringArray(keys))
}

func sealedInsert[E any, T sealable[E]](ctx context.Context, db *Database, q sqlx.ExtContext, key string, query string, args ...any) error {
	return db.transaction(ctx, q, func(tx sqlx.ExtContext) error {
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}

		return reseal[E, T](ctx, db, tx, []string{key}, nil)
	})
}

func sealedUpdate[E any, T sealable[E]](ctx context.Context, db *Database, q sqlx.ExtContext, keys []string, query string, args ...any) (int64, error) {
	var affected int64

	err := db.transaction(ctx, q, func(tx sqlx.ExtContext) error {
		rows, err := selectByKeys[E, T](ctx, tx, keys, ` FOR UPDATE`)
		if err != nil {
			return err
		}

		verified := verifyRows(ctx, db, rows)
		if len(verified) == 0 {
			return nil
		}

		verifiedKeys := idsOf[E, T](verified)
		result, err := tx.ExecContext(ctx, query, append(args, pq.StringArray(verifiedKeys))...)
		if err != nil {
			return err
		}

		if affected, err = result.RowsAffected(); err != nil {
			return err
		}

		return reseal[E, T](ctx, db, tx, verifiedKeys, verified)
	})

	return affected, err
}

func idsOf[E any, T sealable[E]](rows []E) []string {
	ids := make([]string, len(rows))
	for idx := range rows {
		ids[idx] = T(&rows[idx]).SealID()
	}

	return ids
}

func ownedEntries[E any, T sealable[E]](rows []E, entries map[string]map[string]string) {
	for idx := range rows {
		row := T(&rows[idx])
		owned, ok := any(row).(tampering.Owned)

		if !ok || tampering.MAC(row) == nil {
			continue
		}

		if entries[owned.SealOwner()] == nil {
			entries[owned.SealOwner()] = map[string]string{}
		}

		entries[owned.SealOwner()][row.SealTable()+":"+row.SealID()] = *tampering.MAC(row)
	}
}

func reseal[E any, T sealable[E]](ctx context.Context, db *Database, tx sqlx.ExtContext, keys []string, before []E) error {
	rows, err := selectByKeys[E, T](ctx, tx, keys, ``)
	if err != nil {
		return err
	}

	if err := writeMACs[E, T](ctx, db, tx, rows); err != nil {
		return err
	}

	previous := map[string]map[string]string{}
	ownedEntries[E, T](before, previous)

	owners := append(ownersOf[E, T](before), ownersOf[E, T](rows)...)
	slices.Sort(owners)

	table := T(new(E)).SealTable()
	for _, owner := range slices.Compact(owners) {
		if err := db.refreshDigest(ctx, tx, owner, table, keys, previous[owner]); err != nil {
			return err
		}
	}

	return nil
}

func ownersOf[E any, T sealable[E]](rows []E) []string {
	owners := []string{}

	for idx := range rows {
		if owned, ok := any(T(&rows[idx])).(tampering.Owned); ok {
			owners = append(owners, owned.SealOwner())
		}
	}

	return owners
}

func writeMACs[E any, T sealable[E]](ctx context.Context, db *Database, tx sqlx.ExtContext, rows []E) error {
	if len(rows) == 0 {
		return nil
	}

	table := T(new(E)).SealTable()
	key := keyColumn[E, T]()
	keys := make([]string, len(rows))
	macs := make([]string, len(rows))

	for idx := range rows {
		row := T(&rows[idx])
		keys[idx] = row.SealID()
		macs[idx] = tampering.Sign(db.config.Keys, row)
	}

	_, err := tx.ExecContext(
		ctx,
		`UPDATE `+table+` SET mac = sealed.mac FROM unnest($1::TEXT[], $2::TEXT[]) AS sealed(key, mac) WHERE `+table+`.`+key+`::text = sealed.key`,
		pq.StringArray(keys),
		pq.StringArray(macs),
	)

	return err
}

func (db *Database) securityEntries(ctx context.Context, q sqlx.QueryerContext, userID string) (map[string]string, error) {
	totp, err := list[Totp](ctx, db, q, `SELECT * FROM totp WHERE user_id = $1`, userID)
	if err != nil {
		return nil, err
	}

	passkeys, err := list[Passkey](ctx, db, q, `SELECT * FROM passkeys WHERE user_id = $1`, userID)
	if err != nil {
		return nil, err
	}

	suspensions, err := list[UserSuspension](ctx, db, q, `SELECT * FROM user_suspensions WHERE user_id = $1`, userID)
	if err != nil {
		return nil, err
	}

	entries := map[string]map[string]string{}
	ownedEntries(totp, entries)
	ownedEntries(passkeys, entries)
	ownedEntries(suspensions, entries)

	if entries[userID] == nil {
		return map[string]string{}, nil
	}

	return entries[userID], nil
}

func digestOf(entries map[string]string) string {
	if len(entries) == 0 {
		return ""
	}

	lines := make([]string, 0, len(entries))
	for key, mac := range entries {
		lines = append(lines, key+":"+mac)
	}

	slices.Sort(lines)
	digest := sha256.Sum256([]byte(strings.Join(lines, "\n")))

	return hex.EncodeToString(digest[:])
}

func (db *Database) lockUser(ctx context.Context, tx sqlx.QueryerContext, userID string) (*User, error) {
	user, err := sqlx.OneContext[User](ctx, tx, `SELECT * FROM users WHERE id = $1 FOR UPDATE`, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}

	return &user, err
}

func (db *Database) refreshDigest(ctx context.Context, tx sqlx.ExtContext, userID string, table string, keys []string, before map[string]string) error {
	user, err := db.lockUser(ctx, tx, userID)
	if err != nil || user == nil {
		return err
	}

	if !tampering.Verify(db.config.Keys, user) {
		if !db.config.AllowResigning {
			db.reportTampered(ctx, user, false)
		}

		return nil
	}

	current, err := db.securityEntries(ctx, tx, userID)
	if err != nil {
		return err
	}

	previous := maps.Clone(current)
	for _, key := range keys {
		delete(previous, table+":"+key)
	}

	maps.Copy(previous, before)

	if digestOf(previous) != valueOf(user.SecurityDigest) {
		db.reportSecurityStateChanged(ctx, userID)
		return nil
	}

	next := digestOf(current)
	if next == valueOf(user.SecurityDigest) {
		return nil
	}

	return db.storeDigest(ctx, tx, userID, next)
}

func (db *Database) storeDigest(ctx context.Context, tx sqlx.ExtContext, userID string, digest string) error {
	var stored *string
	if digest != "" {
		stored = &digest
	}

	if _, err := tx.ExecContext(ctx, `UPDATE users SET security_digest = $2 WHERE id = $1`, userID, stored); err != nil {
		return err
	}

	return reseal[User](ctx, db, tx, []string{userID}, nil)
}

func (db *Database) reportSecurityStateChanged(ctx context.Context, userID string) {
	if allowed, _ := db.reporter.allow("users", "digest:"+userID); !allowed {
		return
	}

	db.raiseAlert(ctx, &SecurityAlert{
		Kind:     SecurityAlertUserTampered,
		Severity: SecurityAlertSeverityHigh,
		Message:  "This user's multi-factor methods or suspensions were changed outside of Star, sign-ins are blocked until an administrator trusts the current state",
		UserID:   &userID,
		Data:     map[string]any{"table": "users", "record": userID},
	})
}

func (db *Database) CheckUserIntegrity(ctx context.Context, userID string) error {
	user := db.GetUserByID(ctx, userID)
	if user == nil {
		return tampering.ErrTampered
	}

	current, err := db.securityEntries(ctx, db.DB(), userID)
	if err != nil {
		return err
	}

	if digestOf(current) == valueOf(user.SecurityDigest) {
		return nil
	}

	db.reportSecurityStateChanged(ctx, userID)
	return tampering.ErrTampered
}

func (db *Database) TrustUserSecurityState(ctx context.Context, userID string) error {
	return db.transaction(ctx, db.DB(), func(tx sqlx.ExtContext) error {
		user, err := db.lockUser(ctx, tx, userID)
		if err != nil {
			return err
		} else if user == nil {
			return ErrRecordMissing
		}

		current, err := db.securityEntries(ctx, tx, userID)
		if err != nil {
			return err
		}

		if digestOf(current) == valueOf(user.SecurityDigest) {
			return ErrRecordIntact
		}

		return db.storeDigest(ctx, tx, userID, digestOf(current))
	})
}

func valueOf(value *string) string {
	if value == nil {
		return ""
	}

	return *value
}
