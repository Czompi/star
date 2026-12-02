package keyring

import (
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/hex"
)

type Key struct {
	ID     string
	legacy [32]byte
	cipher [32]byte
	hash   [32]byte
	mac    [32]byte
	ticket [32]byte
}

func NewKey(secret string) (*Key, error) {
	root := []byte(secret)
	key := &Key{legacy: sha256.Sum256(root)}

	purposes := map[string]*[32]byte{
		"star/v1/cipher": &key.cipher,
		"star/v1/hash":   &key.hash,
		"star/v1/mac":    &key.mac,
		"star/v1/ticket": &key.ticket,
	}

	for purpose, target := range purposes {
		derived, err := hkdf.Key(sha256.New, root, nil, purpose, 32)
		if err != nil {
			return nil, err
		}

		copy(target[:], derived)
	}

	fingerprint, err := hkdf.Key(sha256.New, root, nil, "star/v1/id", 4)
	if err != nil {
		return nil, err
	}

	key.ID = hex.EncodeToString(fingerprint)
	return key, nil
}
