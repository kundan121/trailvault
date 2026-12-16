// Package sync copies sessions between machines through storage the user
// already has (a shared folder for now), encrypted with age.
//
// Every machine writes only to its own directory in the store and never
// changes a file once written, so two machines can't overwrite each other.
// Sessions are redacted before they are encrypted, and encrypted before they
// leave the machine.
package sync

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"filippo.io/age"
)

// Key encrypts and decrypts bundles. It is either an age X25519 identity
// kept in a file, or a passphrase.
type Key struct {
	recipient age.Recipient
	identity  age.Identity
}

// scryptWorkFactor is age's default. Tests lower it.
var scryptWorkFactor = 18

// MinPassphrase is the shortest passphrase accepted.
const MinPassphrase = 12

// GenerateIdentity writes a new age identity to path and returns its public
// key. It refuses to replace an existing file.
func GenerateIdentity(path string) (string, error) {
	id, err := age.GenerateX25519Identity()
	if err != nil {
		return "", err
	}
	pub := id.Recipient().String()
	content := fmt.Sprintf("# trailvault sync key, created %s\n# public key: %s\n# Copy this file to your other machines. Anyone who has it can read your synced sessions.\n%s\n",
		time.Now().UTC().Format(time.RFC3339), pub, id.String())
	if err := writeNew(path, []byte(content)); err != nil {
		return "", err
	}
	return pub, nil
}

// CopyIdentity checks that src holds an age identity and writes it to dst,
// for a machine joining an existing sync folder.
func CopyIdentity(src, dst string) (string, error) {
	data, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	k, err := parseIdentity(data)
	if err != nil {
		return "", fmt.Errorf("%s: %w", src, err)
	}
	if err := writeNew(dst, data); err != nil {
		return "", err
	}
	return k.recipient.(*age.X25519Recipient).String(), nil
}

// LoadIdentity reads the identity file written by GenerateIdentity.
func LoadIdentity(path string) (*Key, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	k, err := parseIdentity(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return k, nil
}

func parseIdentity(data []byte) (*Key, error) {
	ids, err := age.ParseIdentities(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if len(ids) != 1 {
		return nil, fmt.Errorf("want one age identity, found %d", len(ids))
	}
	x, ok := ids[0].(*age.X25519Identity)
	if !ok {
		return nil, errors.New("not an age X25519 identity")
	}
	return &Key{recipient: x.Recipient(), identity: x}, nil
}

// PassphraseKey derives a key from a passphrase with age's scrypt mode.
// Every machine must use the same passphrase.
func PassphraseKey(pass string) (*Key, error) {
	if len([]rune(pass)) < MinPassphrase {
		return nil, fmt.Errorf("passphrase must be at least %d characters", MinPassphrase)
	}
	r, err := age.NewScryptRecipient(pass)
	if err != nil {
		return nil, err
	}
	r.SetWorkFactor(scryptWorkFactor)
	id, err := age.NewScryptIdentity(pass)
	if err != nil {
		return nil, err
	}
	return &Key{recipient: r, identity: id}, nil
}

// Encrypt seals plain for this key.
func (k *Key) Encrypt(plain []byte) ([]byte, error) {
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, k.recipient)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(plain); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ErrWrongKey means a bundle was not encrypted for this key.
var ErrWrongKey = errors.New("not encrypted for this key (is it the same key or passphrase as on the other machine?)")

// Decrypt opens data sealed by Encrypt.
func (k *Key) Decrypt(data []byte) ([]byte, error) {
	r, err := age.Decrypt(bytes.NewReader(data), k.identity)
	if err != nil {
		var noMatch *age.NoIdentityMatchError
		if errors.As(err, &noMatch) || strings.Contains(err.Error(), "incorrect passphrase") {
			return nil, ErrWrongKey
		}
		return nil, err
	}
	return io.ReadAll(r)
}

// writeNew creates path with mode 0600 and fails if it already exists.
func writeNew(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	cerr := f.Close()
	return errors.Join(werr, cerr)
}
