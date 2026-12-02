package tampering

import (
	"errors"

	"github.com/tubblelive/star/internal/keyring"
)

var ErrTampered = errors.New("record failed its integrity check")

type Seal struct {
	MAC *string `json:"-" db:"mac"`
}

func (s *Seal) seal() *Seal {
	return s
}

type Sealable interface {
	SealTable() string
	SealID() string
	seal() *Seal
}

type Owned interface {
	Sealable
	SealOwner() string
}

type Keyed interface {
	SealKey() string
}

type Disposable interface {
	SealDisposable()
}

func KeyColumn(row Sealable) string {
	if keyed, ok := row.(Keyed); ok {
		return keyed.SealKey()
	}

	return "id"
}

func MAC(row Sealable) *string {
	return row.seal().MAC
}

func Sign(keys *keyring.Keyring, row Sealable) string {
	return keys.MAC(Canonical(row, nil))
}

func Verify(keys *keyring.Keyring, row Sealable) bool {
	return VerifyColumns(keys, row, nil)
}

func VerifyColumns(keys *keyring.Keyring, row Sealable, columns []string) bool {
	mac := row.seal().MAC
	return mac != nil && keys.VerifyMAC(Canonical(row, columns), *mac)
}

func IsCurrent(keys *keyring.Keyring, row Sealable) bool {
	mac := row.seal().MAC
	return mac != nil && keys.IsCurrent(*mac)
}
