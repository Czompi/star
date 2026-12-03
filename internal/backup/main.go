package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"filippo.io/age"
	"github.com/gofiber/fiber/v3"
	"github.com/klauspost/compress/zstd"
	"github.com/tubblelive/star/internal/backup/storage"
	"github.com/tubblelive/star/internal/database"
	"github.com/tubblelive/star/internal/keyring"
	"github.com/tubblelive/star/internal/state"
	"github.com/tubblelive/star/internal/version"
)

var ErrBusy = fiber.NewError(409, "A backup or restore is already running")
var ErrUploadStopped = errors.New("the upload to backup storage stopped")
var ErrSettingsTampered = fiber.NewError(409, "The backup settings failed their integrity check, trust or discard them from Security Alerts first")

var busy atomic.Bool

func IsRunning() bool {
	return busy.Load()
}

func storageError(err error) error {
	var fiberError *fiber.Error
	if err == nil || errors.As(err, &fiberError) {
		return err
	}

	return fiber.NewError(502, "Backup storage failed: "+err.Error())
}

func acquire(ctx context.Context, star *state.StarServer) (func(), error) {
	if !busy.CompareAndSwap(false, true) {
		return nil, ErrBusy
	}

	unlock, locked, err := star.Database.TryLock(ctx, "star:backup")
	if err != nil || !locked {
		busy.Store(false)
		return nil, errors.Join(err, ErrBusy)
	}

	release := func() {
		unlock()
		busy.Store(false)
	}

	return release, nil
}

func Settings(ctx context.Context, star *state.StarServer) (*database.BackupSettings, error) {
	settings, err := star.Database.GetBackupSettings(ctx)
	if errors.Is(err, database.ErrBackupSettingsTampered) {
		return nil, ErrSettingsTampered
	}

	return settings, err
}

func open(ctx context.Context, star *state.StarServer) (*database.BackupSettings, storage.Storage, error) {
	settings, err := Settings(ctx, star)
	if err != nil {
		return nil, nil, err
	}

	config := settings.StorageConfig()
	if !config.IsEnabled() {
		return nil, nil, fiber.NewError(400, "Configure backup storage first")
	}

	store, err := storage.New(config)
	return settings, store, err
}

func newJob(kind database.BackupJobKind, trigger database.BackupTrigger, settings *database.BackupSettings, userID *string) *database.BackupJob {
	return &database.BackupJob{
		ID:          database.CreateID(database.BackupJobKey),
		Kind:        kind,
		Trigger:     trigger,
		Status:      database.BackupStatusRunning,
		Provider:    string(settings.Provider),
		StarVersion: version.Current,
		CreatedBy:   userID,
		StartedAt:   time.Now(),
	}
}

func finish(ctx context.Context, star *state.StarServer, job *database.BackupJob, failure error) {
	job.FinishedAt = new(time.Now())
	job.Status = database.BackupStatusSucceeded

	if failure != nil {
		job.Status = database.BackupStatusFailed
		job.Error = new(failure.Error())
		slog.Error("backup job failed", "job", job.ID, "kind", job.Kind, "err", failure)
	}

	if err := star.Database.UpdateBackupJob(ctx, job); err != nil {
		slog.Error("failed to update backup job", "job", job.ID, "err", err)
	}
}

func Start(ctx context.Context, star *state.StarServer, trigger database.BackupTrigger, userID *string) (*database.BackupJob, error) {
	settings, _, err := open(ctx, star)
	if err != nil {
		return nil, err
	}

	if settings.Recipient == "" {
		return nil, fiber.NewError(400, "Set a backup passphrase before creating backups")
	}

	release, err := acquire(ctx, star)
	if err != nil {
		return nil, err
	}

	job := newJob(database.BackupJobKindBackup, trigger, settings, userID)
	if err := star.Database.CreateBackupJob(ctx, job); err != nil {
		release()
		return nil, err
	}

	go func() {
		defer release()

		background := context.Background()
		err := runBackup(background, star, job)
		finish(background, star, job, err)

		if err != nil {
			return
		}

		slog.Info("created backup", "job", job.ID, "size", job.SizeBytes, "elapsed", time.Since(job.StartedAt))
		if err := prune(background, star); err != nil {
			slog.Warn("failed to remove expired backups", "err", err)
		}
	}()

	return job, nil
}

func runBackup(ctx context.Context, star *state.StarServer, job *database.BackupJob) error {
	settings, store, err := open(ctx, star)
	if err != nil {
		return err
	}

	recipient, err := age.ParseHybridRecipient(settings.Recipient)
	if err != nil {
		return fmt.Errorf("the backup key is invalid: %w", err)
	}

	if err := ensureRecoveryKey(ctx, store, settings); err != nil {
		return storageError(err)
	}

	objectKey := "backups/" + job.StartedAt.UTC().Format("20060102-150405") + "-" + job.ID + ".tar.zst.age"
	archive := newArchiveWriter(Manifest{
		Format:    1,
		Star:      version.Current,
		Key:       star.Config.Keys.Current.ID,
		Recipient: settings.Recipient,
		CreatedAt: job.StartedAt.UTC(),
	})

	reader, writer := io.Pipe()
	written := make(chan error, 1)

	go func() {
		err := writeArchive(ctx, star.Database, recipient, writer, archive)
		writer.CloseWithError(err)
		written <- err
	}()

	uploaded := newMeter()
	uploadErr := store.Put(ctx, objectKey, io.TeeReader(reader, uploaded))
	reader.CloseWithError(ErrUploadStopped)

	writeErr := <-written
	if writeErr != nil && !errors.Is(writeErr, ErrUploadStopped) {
		return writeErr
	} else if uploadErr != nil {
		return storageError(uploadErr)
	}

	sidecar := &Sidecar{
		Manifest:  archive.encoded,
		Object:    objectKey,
		Size:      uploaded.size,
		SHA256:    uploaded.sum(),
		Rows:      archive.rows,
		DataBytes: archive.bytes,
	}

	if err := sidecar.sign(star.Config.Keys); err != nil {
		return err
	}

	encoded, err := json.Marshal(sidecar)
	if err != nil {
		return err
	}

	if err := store.Put(ctx, objectKey+".json", bytes.NewReader(encoded)); err != nil {
		return storageError(errors.Join(err, store.Delete(ctx, objectKey)))
	}

	job.ObjectKey = &objectKey
	job.SizeBytes = uploaded.size
	job.DataBytes = archive.bytes
	job.RowCount = sidecar.totalRows()
	job.SchemaVersion = archive.manifest.Schema.Version
	job.KeyID = archive.manifest.Key
	job.Recipient = settings.Recipient

	return nil
}

func writeArchive(ctx context.Context, db *database.Database, recipient age.Recipient, out io.Writer, archive *archiveWriter) error {
	encrypted, err := age.Encrypt(out, recipient)
	if err != nil {
		return err
	}

	compressed, err := zstd.NewWriter(encrypted, zstd.WithEncoderConcurrency(2))
	if err != nil {
		return err
	}

	archive.tar = tar.NewWriter(compressed)

	if err := db.Dump(ctx, archive); err != nil {
		compressed.Close()
		return err
	}

	return errors.Join(archive.tar.Close(), compressed.Close(), encrypted.Close())
}

func prune(ctx context.Context, star *state.StarServer) error {
	settings, store, err := open(ctx, star)
	if err != nil {
		return err
	}

	stored, err := star.Database.GetStoredBackups(ctx)
	if err != nil {
		return err
	}

	cutoff := time.Now().AddDate(0, 0, -settings.RetentionDays)
	for idx, job := range stored {
		expired := (settings.RetentionCount > 0 && idx >= settings.RetentionCount) ||
			(settings.RetentionDays > 0 && job.StartedAt.Before(cutoff))

		if idx == 0 || !expired {
			continue
		}

		if err := remove(ctx, star, store, &job); err != nil {
			return err
		}

		slog.Info("removed expired backup", "job", job.ID)
	}

	return star.Database.DeleteFailedBackupJobs(ctx, time.Now().AddDate(0, 0, -30))
}

func remove(ctx context.Context, star *state.StarServer, store storage.Storage, job *database.BackupJob) error {
	if job.ObjectKey != nil {
		if err := store.Delete(ctx, *job.ObjectKey, *job.ObjectKey+".json"); err != nil {
			return storageError(err)
		}
	}

	return star.Database.DeleteBackupJob(ctx, job.ID)
}

func Delete(ctx context.Context, star *state.StarServer, job *database.BackupJob) error {
	if job.Status == database.BackupStatusRunning {
		return fiber.NewError(409, "This job is still running")
	}

	if job.Kind != database.BackupJobKindBackup || job.ObjectKey == nil {
		return star.Database.DeleteBackupJob(ctx, job.ID)
	}

	_, store, err := open(ctx, star)
	if err != nil {
		return err
	}

	return remove(ctx, star, store, job)
}

func DownloadURL(ctx context.Context, star *state.StarServer, job *database.BackupJob) (string, error) {
	if job.Kind != database.BackupJobKindBackup || job.Status != database.BackupStatusSucceeded || job.ObjectKey == nil {
		return "", fiber.NewError(400, "Only finished backups can be downloaded")
	}

	_, store, err := open(ctx, star)
	if err != nil {
		return "", err
	}

	url, err := store.DownloadURL(ctx, *job.ObjectKey, path.Base(*job.ObjectKey))
	return url, storageError(err)
}

func knownKey(keys *keyring.Keyring, id string) bool {
	if id == keys.Current.ID {
		return true
	}

	return !keys.Compromised && slices.ContainsFunc(keys.Previous, func(key *keyring.Key) bool {
		return key.ID == id
	})
}

func readSidecar(ctx context.Context, star *state.StarServer, store storage.Storage, objectKey string) (*Sidecar, *Manifest, error) {
	body, err := store.Get(ctx, objectKey+".json")
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil, fiber.NewError(404, "The backup's manifest is missing from storage")
	} else if err != nil {
		return nil, nil, storageError(err)
	}

	defer body.Close()

	contents, err := io.ReadAll(io.LimitReader(body, 32*1024*1024))
	if err != nil {
		return nil, nil, storageError(err)
	}

	sidecar := &Sidecar{}
	manifest := &Manifest{}

	if err := json.Unmarshal(contents, sidecar); err != nil {
		return nil, nil, fiber.NewError(422, "The backup's manifest is unreadable")
	}

	if err := json.Unmarshal(sidecar.Manifest, manifest); err != nil {
		return nil, nil, fiber.NewError(422, "The backup's manifest is unreadable")
	}

	keys := star.Config.Keys
	switch {
	case !knownKey(keys, manifest.Key):
		return nil, nil, fiber.NewError(409, fmt.Sprintf("This backup was signed with APP_TOKEN key %s, which this server doesn't trust. Add the APP_TOKEN it was made with to APP_TOKEN_PREVIOUS to restore it", manifest.Key))
	case sidecar.Object != objectKey || !sidecar.verify(keys):
		return nil, nil, fiber.NewError(409, "This backup failed its integrity check, it may have been modified in storage")
	}

	return sidecar, manifest, nil
}

type SyncResult struct {
	Imported int `json:"imported"`
	Rejected int `json:"rejected"`
}

func Sync(ctx context.Context, star *state.StarServer) (*SyncResult, error) {
	settings, store, err := open(ctx, star)
	if err != nil {
		return nil, err
	}

	objects, err := store.List(ctx, "backups/")
	if err != nil {
		return nil, storageError(err)
	}

	result := &SyncResult{}
	for _, object := range objects {
		objectKey, isSidecar := strings.CutSuffix(object.Key, ".json")
		if !isSidecar {
			continue
		}

		exists, err := star.Database.BackupObjectExists(ctx, objectKey)
		if err != nil {
			return nil, err
		} else if exists {
			continue
		}

		sidecar, manifest, err := readSidecar(ctx, star, store, objectKey)
		if err != nil {
			slog.Warn("skipped a backup that could not be verified", "object", objectKey, "err", err)
			result.Rejected++
			continue
		}

		job := newJob(database.BackupJobKindBackup, database.BackupTriggerImported, settings, nil)
		job.Status = database.BackupStatusSucceeded
		job.ObjectKey = &objectKey
		job.SizeBytes = sidecar.Size
		job.DataBytes = sidecar.DataBytes
		job.RowCount = sidecar.totalRows()
		job.SchemaVersion = manifest.Schema.Version
		job.KeyID = manifest.Key
		job.Recipient = manifest.Recipient
		job.StarVersion = manifest.Star
		job.StartedAt = manifest.CreatedAt
		job.FinishedAt = &manifest.CreatedAt

		if err := star.Database.CreateBackupJob(ctx, job); err != nil {
			return nil, err
		}

		result.Imported++
	}

	return result, nil
}

func Check(ctx context.Context, config storage.Config) error {
	store, err := storage.New(config)
	if err != nil {
		return err
	}

	key := "checks/" + database.CreateID("chk")
	if err := store.Put(ctx, key, strings.NewReader("star")); err != nil {
		return storageError(err)
	}

	body, err := store.Get(ctx, key)
	if err != nil {
		return storageError(err)
	}

	contents, err := io.ReadAll(io.LimitReader(body, 16))
	body.Close()

	if err != nil || string(contents) != "star" {
		return storageError(errors.Join(err, errors.New("the test object could not be read back")))
	}

	if _, err := store.List(ctx, "checks/"); err != nil {
		return storageError(err)
	}

	return storageError(store.Delete(ctx, key))
}
