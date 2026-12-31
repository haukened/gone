package envelope

import (
	"bytes"
	"crypto/ecdh"
	"errors"
	"testing"

	"github.com/haukened/gone/v3/internal/domain"
)

func TestSealV4RoundTrip(t *testing.T) {
	priv, secret, err := NewRequestKey()
	if err != nil || len(secret) != domain.V4LinkSecretSize {
		t.Fatalf("NewRequestKey: %d-byte secret, %v", len(secret), err)
	}
	pub, pt := priv.PublicKey().Bytes(), []byte("the database password")
	nonce, blob, err := SealV4(pub, secret, pt)
	if err != nil {
		t.Fatalf("SealV4: %v", err)
	}
	if len(nonce) != domain.NonceSize || len(blob) != domain.V4HeaderSize+len(pt)+domain.TagSize {
		t.Fatalf("nonce %d blob %d", len(nonce), len(blob))
	}
	got, err := OpenV4(priv, secret, nonce, blob)
	if err != nil || !bytes.Equal(got, pt) {
		t.Fatalf("OpenV4 = %q, %v", got, err)
	}
	_, blob2, err := SealV4(pub, secret, pt)
	if err != nil || bytes.Equal(blob[:domain.V4HeaderSize], blob2[:domain.V4HeaderSize]) {
		t.Fatalf("ephemeral key reused: %v", err)
	}
	_, secret2, err := NewRequestKey()
	if err != nil || bytes.Equal(secret, secret2) {
		t.Fatalf("link secret reused: %v", err)
	}
}

func TestNewRequestKeyReadError(t *testing.T) {
	if _, _, err := newRequestKeyFrom(errReader{}); err == nil {
		t.Fatal("want link secret read error")
	}
}

func TestSealV4InvalidInput(t *testing.T) {
	good, secret := p384Key(t, seq(1, 48)).PublicKey().Bytes(), seq(0x80, 32)
	cases := []struct {
		name        string
		pub, secret []byte
	}{
		{"nil key", nil, secret},
		{"zero key", make([]byte, 97), secret},
		{"off curve", append([]byte{0x04}, make([]byte, 96)...), secret},
		{"P-256 key", p256Key(t, seq(1, 32)).PublicKey().Bytes(), secret},
		{"no link secret", good, nil},
		{"short link secret", good, secret[:31]},
	}
	for _, c := range cases {
		if _, _, err := SealV4(c.pub, c.secret, []byte("x")); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("%s: SealV4 = %v", c.name, err)
		}
	}
}

func TestSealV4NonceReadError(t *testing.T) {
	pub, eph := p384Key(t, seq(1, 48)).PublicKey().Bytes(), p384Key(t, seq(2, 48))
	if _, _, err := sealV4With(errReader{}, eph, pub, seq(0x80, 32), nil); err == nil {
		t.Fatal("want nonce read error")
	}
}

func TestOpenV4Rejects(t *testing.T) {
	priv, secret := p384Key(t, seq(1, 48)), seq(0x80, 32)
	nonce, blob, err := SealV4(priv.PublicKey().Bytes(), secret, []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name                string
		key                 *ecdh.PrivateKey
		secret, nonce, blob []byte
	}{
		{"nil key", nil, secret, nonce, blob},
		{"other curve", p256Key(t, seq(1, 32)), secret, nonce, blob},
		{"no link secret", priv, nil, nonce, blob},
		{"wrong link secret", priv, seq(0x81, 32), nonce, blob},
		{"short nonce", priv, secret, nonce[:11], blob},
		{"short blob", priv, secret, nonce, blob[:domain.V4HeaderSize+domain.TagSize-1]},
	}
	for _, c := range cases {
		if _, err := OpenV4(c.key, c.secret, c.nonce, c.blob); !errors.Is(err, ErrDecrypt) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestDeriveV4KeyECDHError(t *testing.T) {
	// A low-order X25519 point makes ECDH fail; P-384 has no such points,
	// so this covers the error branch with another curve.
	priv, err := ecdh.X25519().NewPrivateKey(seq(1, 32))
	if err != nil {
		t.Fatal(err)
	}
	peer, err := ecdh.X25519().NewPublicKey(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v4AEAD(priv, peer, nil, nil, nil); err == nil {
		t.Fatal("want ECDH error")
	}
}

// TestReplyVersions seals and opens through SealReply and OpenReply under
// both versions, and checks a reply never opens under the other one.
func TestReplyVersions(t *testing.T) {
	k3, k4 := p256Key(t, seq(1, 32)), p384Key(t, seq(1, 48))
	f3 := ReplyFragment{Version: domain.ProtocolV3, PublicKey: k3.PublicKey().Bytes(), Fill: testManageToken}
	f4 := ReplyFragment{Version: domain.ProtocolV4, PublicKey: k4.PublicKey().Bytes(), LinkSecret: seq(0x80, 32), Fill: testManageToken}
	for _, c := range []struct {
		f, other      ReplyFragment
		key, otherKey []byte
	}{{f3, f4, k3.Bytes(), k4.Bytes()}, {f4, f3, k4.Bytes(), k3.Bytes()}} {
		nonce, blob, err := SealReply(c.f, []byte("reply"))
		if err != nil {
			t.Fatalf("v%d: %v", c.f.Version, err)
		}
		if pt, err := OpenReply(c.f, c.key, nonce, blob); err != nil || string(pt) != "reply" {
			t.Errorf("v%d: OpenReply = %q, %v", c.f.Version, pt, err)
		}
		if _, err := OpenReply(c.other, c.otherKey, nonce, blob); !errors.Is(err, ErrDecrypt) {
			t.Errorf("v%d reply opened as v%d: %v", c.f.Version, c.other.Version, err)
		}
		if _, err := OpenReply(c.f, c.otherKey, nonce, blob); !errors.Is(err, ErrDecrypt) {
			t.Errorf("v%d: key of the wrong size: %v", c.f.Version, err)
		}
	}
}
