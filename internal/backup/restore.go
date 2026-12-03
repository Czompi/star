package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"filippo.io/age"
	"github.com/gofiber/fiber/v3"
	"github.com/klauspost/compress/zstd"
	"github.com/tubblelive/star/internal/audit"
	"github.com/tubblelive/star/internal/backup/storage"
	"github.com/tubblelive/star/internal/cache"
	"github.com/tubblelive/star/internal/database"
	"github.com/tubblelive/star/internal/database/seed"
	"github.com/tubblelive/star/internal/state"
)

type RestoreOptions struct {
	Passphrase  string
	BackupFirst bool
	UserID      *string
}

type restoration struct {
	star     *state.StarServer
	settings *database.BackupSettings
	store    storage.Storage
	source   *database.BackupJob
	job      *database.BackupJob
	sidecar  *Sidecar
	manifest *Manifest
	identity *age.HybridIdentity
	options  RestoreOptions
}

func Restore(ctx context.Context, star *state.StarServer, source *database.BackupJob, options RestoreOptions) (*database.BackupJob, error) {
	if source.Kind != database.BackupJobKindBackup || source.Status != database.BackupStatusSucceeded || source.ObjectKey == nil {
		return nil, fiber.NewError(400, "Only finished backups can be restored")
	}

	settings, store, err := open(ctx, star)
	if err != nil {
		return nil, err
	}

	sidecar, manifest, err := readSidecar(ctx, star, store, *source.ObjectKey)
	if err != nil {
		return nil, err
	}

	latest, err := database.LatestSchemaVersion()
	if err != nil {
		return nil, err
	}

	if manifest.Schema.Version > latest {
		return nil, fiber.NewError(409, fmt.Sprintf("This backup was made by a newer version of Star (%s), upgrade Star before restoring it", manifest.Star))
	}

	identity, err := unlockRecipient(ctx, store, settings, manifest.Recipient, options.Passphrase)
	if err != nil {
		return nil, storageError(err)
	}

	release, err := acquire(ctx, star)
	if err != nil {
		return nil, err
	}

	job := newJob(database.BackupJobKindRestore, database.BackupTriggerManual, settings, options.UserID)
	job.SourceID = &source.ID
	job.ObjectKey = source.ObjectKey
	job.SizeBytes = sidecar.Size
	job.DataBytes = sidecar.DataBytes
	job.RowCount = sidecar.totalRows()
	job.SchemaVersion = manifest.Schema.Version
	job.KeyID = manifest.Key
	job.Recipient = manifest.Recipient

	if err := star.Database.CreateBackupJob(ctx, job); err != nil {
		release()
		return nil, err
	}

	restore := &restoration{
		star:     star,
		settings: settings,
		store:    store,
		source:   source,
		job:      job,
		sidecar:  sidecar,
		manifest: manifest,
		identity: identity,
		options:  options,
	}

	go func() {
		defer release()
		restore.run(context.Background())
	}()

	return job, nil
}

func (r *restoration) run(ctx context.Context) {
	r.star.Restoring.Store(true)
	err := r.execute(ctx)
	r.star.Restoring.Store(false)

	finish(ctx, r.star, r.job, err)
	if err != nil {
		return
	}

	slog.Warn("restored a backup, every table was replaced", "job", r.job.ID, "backup", r.source.ID, "elapsed", time.Since(r.job.StartedAt))

	options := []audit.Option{
		audit.On(audit.TargetBackup, r.source.ID, *r.source.ObjectKey),
		audit.With("job", r.job.ID),
		audit.With("backup_first", r.options.BackupFirst),
		audit.With("schema_version", r.manifest.Schema.Version),
	}

	if r.options.UserID != nil {
		options = append(options, audit.ByID(*r.options.UserID))
	}

	audit.LogSystem(ctx, r.star, audit.BackupRestore, options...)
}

func (r *restoration) execute(ctx context.Context) error {
	waitForRequests(r.star)

	if r.options.BackupFirst {
		current := newJob(database.BackupJobKindBackup, database.BackupTriggerPreRestore, r.settings, r.options.UserID)
		if err := r.star.Database.CreateBackupJob(ctx, current); err != nil {
			return err
		}

		err := runBackup(ctx, r.star, current)
		finish(ctx, r.star, current, err)

		if err != nil {
			return fmt.Errorf("backing up the current data failed, nothing was restored: %w", err)
		}
	}

	if err := r.load(ctx); err != nil {
		return err
	}

	r.star.Database.ResetConnections()
	if err := r.star.Database.Prepare(ctx); err != nil {
		return fmt.Errorf("the backup was restored, but preparing the database failed, restart Star to retry: %w", err)
	}

	if err := seed.Seed(ctx, r.star); err != nil {
		return fmt.Errorf("the backup was restored, but seeding the built-in data failed, restart Star to retry: %w", err)
	}

	cache.UpdateCache(r.star)
	return nil
}

func (r *restoration) load(ctx context.Context) error {
	body, err := r.store.Get(ctx, *r.source.ObjectKey)
	if err != nil {
		return storageError(err)
	}

	defer body.Close()

	downloaded := newMeter()
	raw := io.TeeReader(body, downloaded)

	decrypted, err := age.Decrypt(raw, r.identity)
	if err != nil {
		return fmt.Errorf("failed to decrypt the backup: %w", err)
	}

	decompressed, err := zstd.NewReader(decrypted, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true))
	if err != nil {
		return err
	}

	defer decompressed.Close()

	verify := func() error {
		for _, reader := range []io.Reader{decompressed, decrypted, raw} {
			if _, err := io.Copy(io.Discard, reader); err != nil {
				return fmt.Errorf("the backup is corrupted: %w", err)
			}
		}

		if downloaded.size != r.sidecar.Size || downloaded.sum() != r.sidecar.SHA256 {
			return errors.New("the downloaded backup does not match its signed checksum")
		}

		return nil
	}

	archive, err := newArchiveReader(decompressed, r.sidecar, r.manifest, verify)
	if err != nil {
		return err
	}

	return r.star.Database.Load(ctx, r.manifest.Schema, archive)
}

func waitForRequests(star *state.StarServer) {
	deadline := time.Now().Add(30 * time.Second)
	for star.InFlight.Load() > 0 && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
}
