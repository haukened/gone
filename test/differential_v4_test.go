package integration_test

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/haukened/gone/v3/internal/domain"
	"github.com/haukened/gone/v3/internal/envelope"
)

// v4Nonce is the fixed nonce of the hand-sealed v4 cases.
var v4Nonce = bytes.Repeat([]byte{0x44}, domain.NonceSize)

// v4Keys are the fixed requester and ephemeral keys and link secret of the
// v4 cases.
type v4Keys struct {
	req, eph *ecdh.PrivateKey
	secret   []byte
}

// newV4Keys builds the fixed keys for the v4 cases.
//
// Parameters:
//   - t: the test.
//
// Returns the keys.
func newV4Keys(t *testing.T) v4Keys {
	t.Helper()
	req, err := ecdh.P384().NewPrivateKey(bytes.Repeat([]byte{0x11}, 48))
	if err != nil {
		t.Fatal(err)
	}
	eph, err := ecdh.P384().NewPrivateKey(bytes.Repeat([]byte{0x22}, 48))
	if err != nil {
		t.Fatal(err)
	}
	return v4Keys{req: req, eph: eph, secret: bytes.Repeat([]byte{0x55}, domain.V4LinkSecretSize)}
}

// jwk renders the requester key as the JWK the bridge's openReply imports.
//
// Parameters:
//   - t: the test.
//
// Returns the JWK JSON.
func (k v4Keys) jwk(t *testing.T) string {
	t.Helper()
	pub, b64 := k.req.PublicKey().Bytes(), base64.RawURLEncoding.EncodeToString
	out, err := json.Marshal(map[string]string{
		"kty": "EC", "crv": "P-384", "d": b64(k.req.Bytes()), "x": b64(pub[1:49]), "y": b64(pub[49:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// seal encrypts pt to the requester like envelope.SealV4, written out from
// docs/protocol.md §4.4 with header in place of the ephemeral point's
// uncompressed encoding.
//
// Parameters:
//   - t: the test.
//   - header: the bytes written as pubE.
//   - secret: the link secret mixed in.
//   - pt: plaintext.
//
// Returns the blob, sealed under v4Nonce.
func (k v4Keys) seal(t *testing.T, header, secret, pt []byte) []byte {
	t.Helper()
	pubR := k.req.PublicKey()
	z, err := k.eph.ECDH(pubR)
	if err != nil {
		t.Fatal(err)
	}
	info := "gone:v4 aead key" + string(header) + string(pubR.Bytes())
	key, err := hkdf.Key(sha512.New384, append(z, secret...), nil, info, 32)
	if err != nil {
		t.Fatal(err)
	}
	return newGCM(t, key).Seal(bytes.Clone(header), v4Nonce, pt, append([]byte("gone:v4"), header...))
}

// openCase opens blob with OpenV4 and with cryptoV4.js decryptV4.
//
// Parameters:
//   - t: the test.
//   - name: case name.
//   - secret: the requester's link secret.
//   - blob: the v4 blob.
//
// Returns the case.
func (k v4Keys) openCase(t *testing.T, name string, secret, blob []byte) diffCase {
	b64 := base64.RawURLEncoding.EncodeToString
	return diffCase{
		name: name,
		goV:  func(*testing.T) verdict { return goPayload(envelope.OpenV4(k.req, secret, v4Nonce, blob)) },
		js: diffReq{
			Op: "openReply", Version: 4, Key: b64(k.req.PublicKey().Bytes()), Secret: b64(secret),
			Private: k.jwk(t), Nonce: v4Nonce, Body: blob,
		},
		jsValue: jsPayload,
	}
}

// sealCase seals with SealV4 and with cryptoV4.js encryptV4. A sealed
// reply's value is what the Go requester opens it as.
//
// Parameters:
//   - name: case name.
//   - pubR: the requester public key given to both senders.
//   - secret: the link secret given to both senders.
//
// Returns the case.
func (k v4Keys) sealCase(name string, pubR, secret []byte) diffCase {
	const msg = "sealed reply"
	b64 := base64.RawURLEncoding.EncodeToString
	return diffCase{
		name: name,
		goV: func(*testing.T) verdict {
			nonce, blob, err := envelope.SealV4(pubR, secret, []byte(msg))
			if err != nil {
				return goVerdict("", err)
			}
			return goPayload(envelope.OpenV4(k.req, k.secret, nonce, blob))
		},
		js: diffReq{Op: "sealReply", Version: 4, Key: b64(pubR), Secret: b64(secret), Message: msg},
		jsValue: func(_ *testing.T, r diffReply) string {
			if v := goPayload(envelope.OpenV4(k.req, k.secret, r.Nonce, r.Body)); v.ok {
				return v.value
			}
			return "unopenable"
		},
	}
}

// v4Cases are v4 body, key and link secret boundaries (docs/protocol.md
// §4.4).
//
// Parameters:
//   - t: the test.
//
// Returns the cases.
func v4Cases(t *testing.T) []diffCase {
	k := newV4Keys(t)
	u, pubR := k.eph.PublicKey().Bytes(), k.req.PublicKey().Bytes()
	compressed := func(p []byte) []byte { return append([]byte{0x02 | p[96]&1}, p[1:49]...) }
	hybrid := func(p []byte) []byte { return withByte(p, 0, 0x06|p[96]&1) }
	blob := k.seal(t, u, k.secret, []byte("v4 differential"))
	return []diffCase{
		k.openCase(t, "pubE uncompressed", k.secret, blob),
		k.openCase(t, "body 113 bytes", k.secret, k.seal(t, u, k.secret, nil)),
		k.openCase(t, "body 112 bytes", k.secret, blob[:112]),
		k.openCase(t, "wrong link secret", withByte(k.secret, 31, 0), blob),
		k.openCase(t, "sealed without a link secret", k.secret, k.seal(t, u, nil, []byte("none"))),
		k.openCase(t, "short link secret, sealed with it", k.secret[:31], k.seal(t, u, k.secret[:31], []byte("short"))),
		k.openCase(t, "pubE compressed, sealed with it", k.secret, k.seal(t, compressed(u), k.secret, []byte("compressed"))),
		k.openCase(t, "pubE hybrid, sealed with it", k.secret, k.seal(t, hybrid(u), k.secret, []byte("hybrid"))),
		k.openCase(t, "pubE point at infinity", k.secret, append(make([]byte, 97), blob[97:]...)),
		k.openCase(t, "pubE X off the curve", k.secret, withByte(blob, 1, blob[1]^0x01)),
		k.sealCase("seal valid", pubR, k.secret),
		k.sealCase("seal pubR X off the curve", withByte(pubR, 1, pubR[1]^0x01), k.secret),
		k.sealCase("seal pubR compressed", compressed(pubR), k.secret),
		k.sealCase("seal pubR hybrid", hybrid(pubR), k.secret),
		k.sealCase("seal pubR point at infinity", []byte{0x00}, k.secret),
		k.sealCase("seal pubR 97 zero bytes", make([]byte, 97), k.secret),
		k.sealCase("seal link secret 31 bytes", pubR, k.secret[:31]),
		k.sealCase("seal link secret 33 bytes", pubR, append(bytes.Clone(k.secret), 0)),
	}
}

// TestDifferentialV4 feeds the same v4 blobs, keys and link secrets to
// OpenV4/SealV4 and to cryptoV4.js and fails when they disagree.
//
// Parameters:
//   - t: the test.
func TestDifferentialV4(t *testing.T) {
	runDiff(t, v4Cases(t))
}
