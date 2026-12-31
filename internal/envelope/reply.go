package envelope

import (
	"crypto/ecdh"

	"github.com/haukened/gone/v4/internal/domain"
)

// SealReply encrypts a reply under the protocol version its link asks for.
//
// Parameters:
//   - f: the parsed reply-link fragment.
//   - plaintext: bytes to encrypt.
//
// Returns the nonce and blob, or ErrInvalidKey when the link's public key is
// not on the curve, or an RNG error.
func SealReply(f ReplyFragment, plaintext []byte) (nonce, blob []byte, err error) {
	if f.Version == domain.ProtocolV3 {
		return SealV3(f.PublicKey, plaintext)
	}
	return SealV4(f.PublicKey, f.LinkSecret, plaintext)
}

// OpenReply decrypts a reply with the requester's saved private key, under
// the version of the link the requester made. The server's word is never
// taken for the version.
//
// Parameters:
//   - f: the fragment of the requester's own reply link.
//   - scalar: the raw private key on that version's curve.
//   - nonce: nonce from X-Gone-Nonce.
//   - blob: the reply as stored by the server.
//
// Returns the plaintext or ErrDecrypt.
func OpenReply(f ReplyFragment, scalar, nonce, blob []byte) ([]byte, error) {
	curve := ecdh.P384()
	if f.Version == domain.ProtocolV3 {
		curve = ecdh.P256()
	}
	priv, err := curve.NewPrivateKey(scalar)
	if err != nil {
		return nil, ErrDecrypt
	}
	if f.Version == domain.ProtocolV3 {
		return OpenV3(priv, nonce, blob)
	}
	return OpenV4(priv, f.LinkSecret, nonce, blob)
}
