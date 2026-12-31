package envelope

import (
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha512"
	"io"

	"github.com/haukened/gone/v3/internal/domain"
)

// NewRequestKey returns the secrets of a new request (docs/protocol.md
// §4.4): a fresh ECDH P-384 key pair and a random link secret. The public
// key and the link secret go in the reply link; the private key never leaves
// the requester, and the link secret is never sent to the server.
//
// Returns the private key and link secret, or an error if the system RNG
// fails.
func NewRequestKey() (*ecdh.PrivateKey, []byte, error) {
	return newRequestKeyFrom(rand.Reader)
}

// newRequestKeyFrom is NewRequestKey with an injectable link secret source.
//
// Parameters:
//   - r: randomness source for the link secret.
//
// Returns the private key and link secret, or the RNG error.
func newRequestKeyFrom(r io.Reader) (*ecdh.PrivateKey, []byte, error) {
	secret, err := randomBytes(r, domain.V4LinkSecretSize)
	if err != nil {
		return nil, nil, err
	}
	priv, err := ecdh.P384().GenerateKey(rand.Reader)
	return priv, secret, err
}

// SealV4 encrypts a reply under protocol v4: a fresh ephemeral P-384 key
// agrees a shared secret with pubR, HKDF-SHA-384 derives the AES-256-GCM key
// from it and the link secret, and the ephemeral public key is prefixed to
// the ciphertext as the authenticated header.
//
// Parameters:
//   - pubR: the requester's uncompressed P-384 public key (97 bytes).
//   - linkSecret: the 32-byte secret from the reply link.
//   - plaintext: bytes to encrypt (raw or a GONE2 envelope).
//
// Returns the nonce and blob (pubE || ciphertext || tag), or ErrInvalidKey,
// or an RNG error.
func SealV4(pubR, linkSecret, plaintext []byte) (nonce, blob []byte, err error) {
	eph, err := ecdh.P384().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	return sealV4With(rand.Reader, eph, pubR, linkSecret, plaintext)
}

// sealV4With is SealV4 with an injectable ephemeral key and nonce source so
// vectors can be reproduced exactly.
//
// Parameters:
//   - r: nonce randomness source.
//   - eph: ephemeral P-384 private key.
//   - pubR: the requester's public key.
//   - linkSecret: the link secret.
//   - plaintext: bytes to encrypt.
//
// Returns the nonce and blob, or ErrInvalidKey or the read error.
func sealV4With(r io.Reader, eph *ecdh.PrivateKey, pubR, linkSecret, plaintext []byte) (nonce, blob []byte, err error) {
	if len(linkSecret) != domain.V4LinkSecretSize {
		return nil, nil, ErrInvalidKey
	}
	peer, err := ecdh.P384().NewPublicKey(pubR)
	if nonce, err = keyedNonce(r, err); err != nil {
		return nil, nil, err
	}
	hdr := eph.PublicKey().Bytes()
	aead, err := v4AEAD(eph, peer, linkSecret, hdr, pubR)
	if err != nil {
		return nil, nil, err
	}
	return nonce, aead.Seal(hdr, nonce, plaintext, v4AAD(hdr)), nil
}

// OpenV4 authenticates and decrypts a v4 reply blob with the requester's
// private key and link secret. Every failure, including a short blob, an
// invalid ephemeral point, a wrong link secret, or a failed authentication,
// returns the single generic ErrDecrypt.
//
// Parameters:
//   - priv: the requester's P-384 private key.
//   - linkSecret: the 32-byte secret put in the reply link.
//   - nonce: NonceSize-byte nonce from X-Gone-Nonce.
//   - blob: pubE || ciphertext || tag as stored by the server.
//
// Returns the plaintext or ErrDecrypt.
func OpenV4(priv *ecdh.PrivateKey, linkSecret, nonce, blob []byte) ([]byte, error) {
	if priv == nil || priv.Curve() != ecdh.P384() || !v4SizesOK(linkSecret, nonce, blob) {
		return nil, ErrDecrypt
	}
	hdr := blob[:domain.V4HeaderSize]
	peer, err := ecdh.P384().NewPublicKey(hdr)
	if err != nil {
		return nil, ErrDecrypt
	}
	aead, err := v4AEAD(priv, peer, linkSecret, hdr, priv.PublicKey().Bytes())
	if err != nil {
		return nil, ErrDecrypt
	}
	pt, err := aead.Open(nil, nonce, blob[domain.V4HeaderSize:], v4AAD(hdr))
	if err != nil {
		return nil, ErrDecrypt
	}
	return pt, nil
}

// v4SizesOK reports whether the inputs of OpenV4 have valid lengths.
//
// Parameters:
//   - linkSecret: the link secret; exactly V4LinkSecretSize bytes.
//   - nonce: the nonce; exactly NonceSize bytes.
//   - blob: the reply; at least the header and the tag.
//
// Returns true if all three do.
func v4SizesOK(linkSecret, nonce, blob []byte) bool {
	return len(linkSecret) == domain.V4LinkSecretSize && len(nonce) == domain.NonceSize &&
		len(blob) >= domain.V4HeaderSize+domain.TagSize
}

// deriveV4Key runs ECDH between priv and peer and derives the AEAD key from
// the shared secret and the link secret: HKDF-SHA-384(IKM = Z || S,
// salt = empty, info = V4HKDFInfo || pubE || pubR). Both parts have fixed
// lengths, so the concatenation is unambiguous.
//
// Parameters:
//   - priv: own private key (ephemeral when sealing, requester when opening).
//   - peer: the other side's public key.
//   - linkSecret: the link secret S.
//   - pubE: the ephemeral public key bytes.
//   - pubR: the requester's public key bytes.
//
// Returns the 32-byte AEAD key or an ECDH/KDF error.
func deriveV4Key(priv *ecdh.PrivateKey, peer *ecdh.PublicKey, linkSecret, pubE, pubR []byte) ([]byte, error) {
	z, err := priv.ECDH(peer)
	if err != nil {
		return nil, err
	}
	defer clear(z)
	ikm := make([]byte, 0, len(z)+len(linkSecret))
	ikm = append(append(ikm, z...), linkSecret...)
	defer clear(ikm)
	info := domain.V4HKDFInfo + string(pubE) + string(pubR)
	return hkdf.Key(sha512.New384, ikm, nil, info, domain.KeySize)
}

// v4AEAD derives the v4 key and builds its AES-256-GCM AEAD, wiping the key
// before returning.
//
// Parameters:
//   - priv: own private key.
//   - peer: the other side's public key.
//   - linkSecret: the link secret.
//   - pubE: the ephemeral public key bytes.
//   - pubR: the requester's public key bytes.
//
// Returns the AEAD or an ECDH/KDF/cipher error.
func v4AEAD(priv *ecdh.PrivateKey, peer *ecdh.PublicKey, linkSecret, pubE, pubR []byte) (cipher.AEAD, error) {
	k, err := deriveV4Key(priv, peer, linkSecret, pubE, pubR)
	if err != nil {
		return nil, err
	}
	defer clear(k)
	return newGCM(k)
}

// v4AAD returns the v4 associated data: "gone:v4" || hdr.
//
// Parameters:
//   - hdr: the raw V4HeaderSize-byte header (pubE).
//
// Returns a fresh AAD slice.
func v4AAD(hdr []byte) []byte {
	return append([]byte(domain.AADv4), hdr...)
}
