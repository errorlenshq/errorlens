// Package crypto implements envelope encryption for stored event payloads.
//
// Each organization has its own random 256-bit data key (DEK). DEKs are
// stored wrapped (AES-256-GCM) by the server's master key (KEK), which is
// never stored in the database. Without the master key, a database dump
// does not reveal event contents.
package crypto

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/db"
)

const version byte = 1

// Keyring encrypts and decrypts per-organization data.
type Keyring struct {
	kek  cipher.AEAD
	prev cipher.AEAD // previous master key during a rotation; nil otherwise
	db   *db.DB
	mu   sync.RWMutex
	deks map[uuid.UUID]cipher.AEAD
}

// ParseMasterKey decodes a base64 32-byte key. "" returns nil (encryption off).
func ParseMasterKey(b64 string) ([]byte, error) {
	if b64 == "" {
		return nil, nil
	}
	k, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(k) != 32 {
		return nil, errors.New("ERRORLENS_ENCRYPTION_KEY must be 32 random bytes, base64-encoded (e.g. `openssl rand -base64 32`)")
	}
	return k, nil
}

// NewKeyring returns a keyring, or nil when masterKey is nil. previous, when given, is the master key being
// rotated away from: organization keys still wrapped with it are re-wrapped with masterKey as they're used.
func NewKeyring(d *db.DB, masterKey []byte, previous ...[]byte) (*Keyring, error) {
	if masterKey == nil {
		return nil, nil
	}
	aead, err := newAEAD(masterKey)
	if err != nil {
		return nil, err
	}
	k := &Keyring{kek: aead, db: d, deks: map[uuid.UUID]cipher.AEAD{}}
	if len(previous) > 0 && previous[0] != nil {
		if k.prev, err = newAEAD(previous[0]); err != nil {
			return nil, err
		}
	}
	return k, nil
}

// unwrap opens an organization's wrapped key with the current master key, or the previous one during a
// rotation; rewrapped is set when the previous key was needed (the caller stores the new wrapping).
func (k *Keyring) unwrap(org uuid.UUID, wrapped []byte) (raw, rewrapped []byte, err error) {
	if raw, err = open(k.kek, wrapped, org[:]); err == nil {
		return raw, nil, nil
	}
	if k.prev == nil {
		return nil, nil, fmt.Errorf("unwrap organization key (wrong ERRORLENS_ENCRYPTION_KEY?): %w", err)
	}
	if raw, err = open(k.prev, wrapped, org[:]); err != nil {
		return nil, nil, fmt.Errorf("unwrap organization key with both the current and the previous master key: %w", err)
	}
	rewrapped, err = seal(k.kek, raw, org[:])
	return raw, rewrapped, err
}

// rewrap stores an organization key wrapped with the current master key, only if the row still holds the
// old wrapping (so concurrent servers never overwrite each other).
func (k *Keyring) rewrap(ctx context.Context, tx pgx.Tx, org uuid.UUID, old, new []byte) error {
	_, err := tx.Exec(ctx, `UPDATE org_keys SET wrapped_dek = $3 WHERE org_id = $1 AND wrapped_dek = $2`, org, old, new)
	return err
}

// RotateAll re-wraps every organization key that still uses the previous master key and verifies each one.
// It returns how many keys were re-wrapped. Afterwards the previous key can be removed from the settings.
func (k *Keyring) RotateAll(ctx context.Context) (int, error) {
	if k.prev == nil {
		return 0, errors.New("set ERRORLENS_ENCRYPTION_KEY_PREVIOUS to the old key and ERRORLENS_ENCRYPTION_KEY to the new one")
	}
	n := 0
	err := k.db.System(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT org_id, wrapped_dek FROM org_keys FOR UPDATE`)
		if err != nil {
			return err
		}
		type row struct {
			org     uuid.UUID
			wrapped []byte
		}
		var all []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.org, &r.wrapped); err != nil {
				return err
			}
			all = append(all, r)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, r := range all {
			raw, rewrapped, err := k.unwrap(r.org, r.wrapped)
			if err != nil {
				return fmt.Errorf("organization %s: %w", r.org, err)
			}
			if rewrapped == nil {
				continue // already on the current key
			}
			if check, err := open(k.kek, rewrapped, r.org[:]); err != nil || string(check) != string(raw) {
				return fmt.Errorf("organization %s: verification after re-wrapping failed", r.org)
			}
			if err := k.rewrap(ctx, tx, r.org, r.wrapped, rewrapped); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	k.mu.Lock()
	k.deks = map[uuid.UUID]cipher.AEAD{}
	k.mu.Unlock()
	return n, nil
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func seal(a cipher.AEAD, plaintext, aad []byte) ([]byte, error) {
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := append([]byte{version}, nonce...)
	return a.Seal(out, nonce, plaintext, aad), nil
}

func open(a cipher.AEAD, ct, aad []byte) ([]byte, error) {
	n := a.NonceSize()
	if len(ct) < 1+n || ct[0] != version {
		return nil, errors.New("unsupported ciphertext")
	}
	return a.Open(nil, ct[1:1+n], ct[1+n:], aad)
}

// dek returns the organization's data key, creating it on first use.
func (k *Keyring) dek(ctx context.Context, org uuid.UUID) (cipher.AEAD, error) {
	k.mu.RLock()
	a, ok := k.deks[org]
	k.mu.RUnlock()
	if ok {
		return a, nil
	}
	var wrapped, raw []byte
	err := k.db.System(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT wrapped_dek FROM org_keys WHERE org_id = $1`, org).Scan(&wrapped)
		if err == nil {
			// During a rotation, move this organization's key to the new master key as soon as it's used.
			var rewrapped []byte
			if raw, rewrapped, err = k.unwrap(org, wrapped); err != nil || rewrapped == nil {
				return err
			}
			return k.rewrap(ctx, tx, org, wrapped, rewrapped)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		fresh := make([]byte, 32)
		if _, err := rand.Read(fresh); err != nil {
			return err
		}
		w, err := seal(k.kek, fresh, org[:])
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO org_keys (org_id, wrapped_dek) VALUES ($1, $2) ON CONFLICT DO NOTHING`, org, w); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT wrapped_dek FROM org_keys WHERE org_id = $1`, org).Scan(&wrapped); err != nil {
			return err
		}
		raw, _, err = k.unwrap(org, wrapped)
		return err
	})
	if err != nil {
		return nil, err
	}
	if a, err = newAEAD(raw); err != nil {
		return nil, err
	}
	k.mu.Lock()
	k.deks[org] = a
	k.mu.Unlock()
	return a, nil
}

// Seal encrypts data for org. aad binds the ciphertext to its row (e.g. event id).
func (k *Keyring) Seal(ctx context.Context, org uuid.UUID, data, aad []byte) ([]byte, error) {
	a, err := k.dek(ctx, org)
	if err != nil {
		return nil, err
	}
	return seal(a, data, aad)
}

// Open decrypts data sealed for org with the same aad.
func (k *Keyring) Open(ctx context.Context, org uuid.UUID, ct, aad []byte) ([]byte, error) {
	a, err := k.dek(ctx, org)
	if err != nil {
		return nil, err
	}
	return open(a, ct, aad)
}
