package keyring

import (
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"strings"

	"github.com/tubblelive/star/internal/cryptography"
)

var ErrUnknownKey = errors.New("value was encrypted with a key that is no longer configured")

type Keyring struct {
	Current     *Key
	Previous    []*Key
	Compromised bool
}

func New(current string, previous []string, compromised bool) (*Keyring, error) {
	currentKey, err := NewKey(current)
	if err != nil {
		return nil, err
	}

	keyring := &Keyring{Current: currentKey, Compromised: compromised}
	for _, secret := range previous {
		key, err := NewKey(secret)
		if err != nil {
			return nil, err
		}

		if key.ID == currentKey.ID {
			continue
		}

		keyring.Previous = append(keyring.Previous, key)
	}

	return keyring, nil
}

func (k *Keyring) all() []*Key {
	return append([]*Key{k.Current}, k.Previous...)
}

func (k *Keyring) trusted() []*Key {
	if k.Compromised {
		return []*Key{k.Current}
	}

	return k.all()
}

func (k *Keyring) find(id string, keys []*Key) *Key {
	for _, key := range keys {
		if key.ID == id {
			return key
		}
	}

	return nil
}

func (k *Keyring) IsCurrent(value string) bool {
	return strings.HasPrefix(value, k.Current.ID+".")
}

func (k *Keyring) Encrypt(plaintext string, context ...string) (string, error) {
	encrypted, err := cryptography.EncryptBytesAES([]byte(plaintext), k.Current.cipher, []byte(strings.Join(context, ":")))
	if err != nil {
		return "", err
	}

	return k.Current.ID + "." + base64.RawURLEncoding.EncodeToString(encrypted), nil
}

func (k *Keyring) Decrypt(value string, context ...string) (string, error) {
	if !strings.Contains(value, ".") {
		return k.decryptLegacy(value)
	}

	return k.decryptWith(value, k.all(), context)
}

func (k *Keyring) DecryptClient(value string, context ...string) (string, error) {
	return k.decryptWith(value, k.trusted(), context)
}

func (k *Keyring) decryptWith(value string, keys []*Key, context []string) (string, error) {
	id, encoded, _ := strings.Cut(value, ".")

	key := k.find(id, keys)
	if key == nil {
		return "", ErrUnknownKey
	}

	cipherText, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}

	decrypted, err := cryptography.DecryptBytesAES(cipherText, key.cipher, []byte(strings.Join(context, ":")))
	return string(decrypted), err
}

func (k *Keyring) decryptLegacy(value string) (string, error) {
	var err error

	for _, key := range k.all() {
		var decrypted string
		if decrypted, err = cryptography.DecryptAES(value, key.legacy); err == nil {
			return decrypted, nil
		}
	}

	return "", err
}

func (k *Keyring) Hash(value string) string {
	return cryptography.HMAC(value, k.Current.hash)
}

func (k *Keyring) Hashes(value string) []string {
	keys := k.trusted()
	hashes := make([]string, 0, len(keys)*2)

	for _, key := range keys {
		hashes = append(hashes, cryptography.HMAC(value, key.hash), cryptography.HMAC(value, key.legacy))
	}

	return hashes
}

func (k *Keyring) MAC(data []byte) string {
	return k.Current.ID + "." + cryptography.HMACBytes(data, k.Current.mac)
}

func (k *Keyring) VerifyMAC(data []byte, mac string) bool {
	return k.verifyMAC(data, mac, k.trusted())
}

func (k *Keyring) verifyMAC(data []byte, mac string, keys []*Key) bool {
	id, signature, found := strings.Cut(mac, ".")
	if !found {
		return false
	}

	key := k.find(id, keys)
	if key == nil {
		return false
	}

	expected := cryptography.HMACBytes(data, key.mac)
	return subtle.ConstantTimeCompare([]byte(signature), []byte(expected)) == 1
}

func (k *Keyring) Sign(purpose string, payload []byte) string {
	return cryptography.Sign(purpose, payload, k.Current.ticket)
}

func (k *Keyring) Verify(purpose string, signed string) ([]byte, bool) {
	for _, key := range k.trusted() {
		if payload, valid := cryptography.Verify(purpose, signed, key.ticket); valid {
			return payload, true
		}
	}

	return nil, false
}
