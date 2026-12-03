package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"runtime/debug"
	"strings"
	"sync"

	"filippo.io/age"
	"filippo.io/age/armor"
	"github.com/gofiber/fiber/v3"
	"github.com/tubblelive/star/internal/backup/storage"
	"github.com/tubblelive/star/internal/database"
	"github.com/tubblelive/star/internal/state"
)

var ErrWrongPassphrase = fiber.NewError(400, "The backup passphrase is incorrect")

var unwrapping sync.Mutex

func Fingerprint(recipient string) string {
	if recipient == "" {
		return ""
	}

	sum := sha256.Sum256([]byte(recipient))
	return hex.EncodeToString(sum[:8])
}

func recoveryKeyPath(recipient string) string {
	return "keys/" + Fingerprint(recipient) + ".age"
}

func validatePassphrase(passphrase string) error {
	if len(passphrase) < 12 {
		return fiber.NewError(400, "The backup passphrase must be at least 12 characters long")
	}

	if len(passphrase) > 1024 {
		return fiber.NewError(400, "The backup passphrase may not exceed 1024 characters")
	}

	return nil
}

func wrapIdentity(identity *age.HybridIdentity, passphrase string) (string, error) {
	recipient, err := age.NewScryptRecipient(passphrase)
	if err != nil {
		return "", err
	}

	var buffer bytes.Buffer
	armored := armor.NewWriter(&buffer)

	writer, err := age.Encrypt(armored, recipient)
	if err != nil {
		return "", err
	}

	if _, err := io.WriteString(writer, identity.String()+"\n"); err != nil {
		return "", err
	}

	if err := errors.Join(writer.Close(), armored.Close()); err != nil {
		return "", err
	}

	return buffer.String(), nil
}

func unwrapIdentity(recoveryKey string, recipient string, passphrase string) (*age.HybridIdentity, error) {
	unwrapping.Lock()
	defer unwrapping.Unlock()
	defer debug.FreeOSMemory()

	scrypt, err := age.NewScryptIdentity(passphrase)
	if err != nil {
		return nil, err
	}

	reader, err := age.Decrypt(armor.NewReader(strings.NewReader(recoveryKey)), scrypt)
	if errors.Is(err, age.ErrIncorrectIdentity) {
		return nil, ErrWrongPassphrase
	} else if err != nil {
		return nil, err
	}

	contents, err := io.ReadAll(io.LimitReader(reader, 1024))
	if err != nil {
		return nil, err
	}

	identity, err := age.ParseHybridIdentity(strings.TrimSpace(string(contents)))
	if err != nil {
		return nil, err
	}

	if recipient != "" && identity.Recipient().String() != recipient {
		return nil, errors.New("the recovery key does not belong to the expected backup key")
	}

	return identity, nil
}

func readRecoveryKey(ctx context.Context, store storage.Storage, recipient string) (string, error) {
	body, err := store.Get(ctx, recoveryKeyPath(recipient))
	if err != nil {
		return "", err
	}

	defer body.Close()

	contents, err := io.ReadAll(io.LimitReader(body, 64*1024))
	return string(contents), err
}

func ensureRecoveryKey(ctx context.Context, store storage.Storage, settings *database.BackupSettings) error {
	if settings.Recipient == "" {
		return nil
	}

	_, err := readRecoveryKey(ctx, store, settings.Recipient)
	if !errors.Is(err, storage.ErrNotFound) {
		return err
	}

	return store.Put(ctx, recoveryKeyPath(settings.Recipient), strings.NewReader(settings.RecoveryKey))
}

func unlockRecipient(ctx context.Context, store storage.Storage, settings *database.BackupSettings, recipient string, passphrase string) (*age.HybridIdentity, error) {
	if recipient == settings.Recipient {
		return unwrapIdentity(settings.RecoveryKey, recipient, passphrase)
	}

	recoveryKey, err := readRecoveryKey(ctx, store, recipient)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, fiber.NewError(409, "This backup was encrypted with a key whose recovery key is no longer in backup storage, restore it offline with the recovery key file instead")
	} else if err != nil {
		return nil, err
	}

	return unwrapIdentity(recoveryKey, recipient, passphrase)
}

func findStoredKey(ctx context.Context, store storage.Storage, passphrase string) (*age.HybridIdentity, string, int, error) {
	objects, err := store.List(ctx, "keys/")
	if err != nil {
		return nil, "", 0, err
	}

	for _, object := range objects {
		body, err := store.Get(ctx, object.Key)
		if err != nil {
			return nil, "", len(objects), err
		}

		contents, err := io.ReadAll(io.LimitReader(body, 64*1024))
		body.Close()

		if err != nil {
			return nil, "", len(objects), err
		}

		identity, err := unwrapIdentity(string(contents), "", passphrase)
		if errors.Is(err, ErrWrongPassphrase) {
			continue
		} else if err != nil {
			return nil, "", len(objects), err
		}

		return identity, string(contents), len(objects), nil
	}

	return nil, "", len(objects), nil
}

type PassphraseResult struct {
	Connected bool
}

func SetPassphrase(ctx context.Context, star *state.StarServer, current string, next string) (*PassphraseResult, error) {
	if err := validatePassphrase(next); err != nil {
		return nil, err
	}

	settings, err := star.Database.GetBackupSettings(ctx)
	if err != nil {
		return nil, err
	}

	if settings.Recipient != "" {
		return &PassphraseResult{}, changePassphrase(ctx, star, settings, current, next)
	}

	return createKey(ctx, star, settings, next)
}

func changePassphrase(ctx context.Context, star *state.StarServer, settings *database.BackupSettings, current string, next string) error {
	if current == "" {
		return fiber.NewError(400, "Enter the current backup passphrase to change it")
	}

	identity, err := unwrapIdentity(settings.RecoveryKey, settings.Recipient, current)
	if err != nil {
		return err
	}

	wrapped, err := wrapIdentity(identity, next)
	if err != nil {
		return err
	}

	settings.RecoveryKey = wrapped
	if err := star.Database.SaveBackupSettings(ctx, settings); err != nil {
		return err
	}

	return publishRecoveryKey(ctx, settings)
}

func createKey(ctx context.Context, star *state.StarServer, settings *database.BackupSettings, passphrase string) (*PassphraseResult, error) {
	result := &PassphraseResult{}
	config := settings.StorageConfig()

	if config.IsEnabled() {
		store, err := storage.New(config)
		if err != nil {
			return nil, err
		}

		identity, recoveryKey, stored, err := findStoredKey(ctx, store, passphrase)
		if err != nil {
			return nil, storageError(err)
		}

		if identity != nil {
			settings.Recipient = identity.Recipient().String()
			settings.RecoveryKey = recoveryKey
			result.Connected = true

			return result, star.Database.SaveBackupSettings(ctx, settings)
		}

		if stored > 0 {
			return nil, fiber.NewError(409, "Backup storage already holds backups encrypted with a different passphrase, enter that passphrase to use them or choose another prefix")
		}
	}

	identity, err := age.GenerateHybridIdentity()
	if err != nil {
		return nil, err
	}

	wrapped, err := wrapIdentity(identity, passphrase)
	if err != nil {
		return nil, err
	}

	settings.Recipient = identity.Recipient().String()
	settings.RecoveryKey = wrapped

	if err := star.Database.SaveBackupSettings(ctx, settings); err != nil {
		return nil, err
	}

	return result, publishRecoveryKey(ctx, settings)
}

func publishRecoveryKey(ctx context.Context, settings *database.BackupSettings) error {
	config := settings.StorageConfig()
	if !config.IsEnabled() {
		return nil
	}

	store, err := storage.New(config)
	if err != nil {
		return err
	}

	err = store.Put(ctx, recoveryKeyPath(settings.Recipient), strings.NewReader(settings.RecoveryKey))
	return storageError(err)
}
