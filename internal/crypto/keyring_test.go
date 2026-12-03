package crypto_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"testing"

	"github.com/google/uuid"

	"github.com/errorlenshq/errorlens/internal/crypto"
	"github.com/errorlenshq/errorlens/internal/testutil"
)

func TestKeyring(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	key := make([]byte, 32)
	rand.Read(key)
	k, err := crypto.NewKeyring(d, key)
	if err != nil {
		t.Fatal(err)
	}
	orgA, orgB := uuid.New(), uuid.New()
	for _, o := range []uuid.UUID{orgA, orgB} {
		if _, err := d.Pool.Exec(ctx, `INSERT INTO organizations (id, name, slug) VALUES ($1, $2, $2)`, o, o.String()); err != nil {
			t.Fatal(err)
		}
	}

	ct, err := k.Seal(ctx, orgA, []byte(`{"secret":"x"}`), []byte("event-1"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ct, []byte("secret")) {
		t.Fatal("ciphertext contains plaintext")
	}
	pt, err := k.Open(ctx, orgA, ct, []byte("event-1"))
	if err != nil || string(pt) != `{"secret":"x"}` {
		t.Fatalf("open = %q, %v", pt, err)
	}
	if _, err := k.Open(ctx, orgB, ct, []byte("event-1")); err == nil {
		t.Fatal("another org's key decrypted the data")
	}
	if _, err := k.Open(ctx, orgA, ct, []byte("event-2")); err == nil {
		t.Fatal("ciphertext moved to another row still decrypts")
	}

	// A fresh keyring with the same master key reads existing data.
	k2, _ := crypto.NewKeyring(d, key)
	if pt, err := k2.Open(ctx, orgA, ct, []byte("event-1")); err != nil || string(pt) != `{"secret":"x"}` {
		t.Fatalf("restart open = %q, %v", pt, err)
	}
	// A wrong master key cannot.
	wrong := make([]byte, 32)
	rand.Read(wrong)
	k3, _ := crypto.NewKeyring(d, wrong)
	if _, err := k3.Open(ctx, orgA, ct, []byte("event-1")); err == nil {
		t.Fatal("wrong master key decrypted data")
	}
}

func TestParseMasterKey(t *testing.T) {
	if k, err := crypto.ParseMasterKey(""); k != nil || err != nil {
		t.Fatal("empty key should disable encryption")
	}
	if _, err := crypto.ParseMasterKey("short"); err == nil {
		t.Fatal("short key accepted")
	}
	good := base64.StdEncoding.EncodeToString(make([]byte, 32))
	if k, err := crypto.ParseMasterKey(good); err != nil || len(k) != 32 {
		t.Fatal("valid key rejected")
	}
}

func TestMasterKeyRotation(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	newKey := func() []byte { b := make([]byte, 32); rand.Read(b); return b }
	oldKey, nextKey := newKey(), newKey()
	org1, org2 := uuid.New(), uuid.New()
	for _, o := range []uuid.UUID{org1, org2} {
		if _, err := d.Pool.Exec(ctx, `INSERT INTO organizations (id, name, slug) VALUES ($1, 'x', $2)`, o, o.String()); err != nil {
			t.Fatal(err)
		}
	}
	k1, _ := crypto.NewKeyring(d, oldKey)
	ct1, _ := k1.Seal(ctx, org1, []byte("payload one"), []byte("e1"))
	ct2, _ := k1.Seal(ctx, org2, []byte("payload two"), []byte("e2"))

	newOnly := func() *crypto.Keyring { k, _ := crypto.NewKeyring(d, nextKey); return k }
	if _, err := newOnly().Open(ctx, org1, ct1, []byte("e1")); err == nil {
		t.Fatal("the new key alone opened data wrapped with the old key")
	}

	// During the rotation (new key + previous key), using an organization's key moves it to the new key.
	rot, _ := crypto.NewKeyring(d, nextKey, oldKey)
	if pt, err := rot.Open(ctx, org1, ct1, []byte("e1")); err != nil || string(pt) != "payload one" {
		t.Fatalf("open during rotation: %q %v", pt, err)
	}
	if pt, err := newOnly().Open(ctx, org1, ct1, []byte("e1")); err != nil || string(pt) != "payload one" {
		t.Fatalf("org1 wasn't moved to the new key: %v", err)
	}
	if _, err := newOnly().Open(ctx, org2, ct2, []byte("e2")); err == nil {
		t.Fatal("org2 moved without being used")
	}

	// A wrong previous key fails and changes nothing.
	wrong, _ := crypto.NewKeyring(d, nextKey, newKey())
	if _, err := wrong.RotateAll(ctx); err == nil {
		t.Fatal("rotation with a wrong previous key succeeded")
	}
	// The command moves everything left, once.
	rot2, _ := crypto.NewKeyring(d, nextKey, oldKey)
	if n, err := rot2.RotateAll(ctx); err != nil || n != 1 {
		t.Fatalf("RotateAll = %d, %v; want 1 (org2)", n, err)
	}
	if n, err := rot2.RotateAll(ctx); err != nil || n != 0 {
		t.Fatalf("second RotateAll = %d, %v; want 0", n, err)
	}
	for org, ct := range map[uuid.UUID][]byte{org1: ct1, org2: ct2} {
		aad := []byte("e1")
		want := "payload one"
		if org == org2 {
			aad, want = []byte("e2"), "payload two"
		}
		if pt, err := newOnly().Open(ctx, org, ct, aad); err != nil || string(pt) != want {
			t.Fatalf("after rotation, %s: %q %v", org, pt, err)
		}
	}
	// The old key alone no longer works; without a previous key there's nothing to rotate.
	if _, err := k1.RotateAll(ctx); err == nil {
		t.Fatal("RotateAll without a previous key")
	}
	fresh, _ := crypto.NewKeyring(d, oldKey)
	if _, err := fresh.Open(ctx, org2, ct2, []byte("e2")); err == nil {
		t.Fatal("the old key still opens rotated data")
	}
}
