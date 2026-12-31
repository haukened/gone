package envelope

import (
	"bytes"
	"crypto/ecdh"
	"strings"
	"testing"

	"github.com/haukened/gone/v4/internal/domain"
)

// aeadV4Case is one protocol v4 vector. Private keys are raw P-384 scalars;
// shared and aead_key are the ECDH and HKDF intermediates for debugging ports.
type aeadV4Case struct {
	Name       string `json:"name"`
	PrivR      string `json:"priv_r"`
	PubR       string `json:"pub_r"`
	LinkSecret string `json:"link_secret"`
	PrivE      string `json:"priv_e,omitempty"`
	PubE       string `json:"pub_e,omitempty"`
	Nonce      string `json:"nonce"`
	Plaintext  string `json:"plaintext,omitempty"`
	Shared     string `json:"shared,omitempty"`
	AEADKey    string `json:"aead_key,omitempty"`
	Blob       string `json:"blob"`
	Error      string `json:"error,omitempty"`
}

// aeadV4SealError is a requester key or link secret every sender must refuse
// before encrypting (docs/protocol.md §4.4).
type aeadV4SealError struct {
	Name       string `json:"name"`
	PubR       string `json:"pub_r"`
	LinkSecret string `json:"link_secret"`
	Plaintext  string `json:"plaintext"`
	Error      string `json:"error"`
}

type aeadV4Vectors struct {
	Description string            `json:"description"`
	AAD         string            `json:"aad"`
	HKDFInfo    string            `json:"hkdf_info"`
	Cases       []aeadV4Case      `json:"cases"`
	SealErrors  []aeadV4SealError `json:"seal_errors"`
}

// p384Key builds a deterministic P-384 private key from a raw scalar.
//
// Parameters:
//   - t: the test handle.
//   - d: 48-byte scalar.
//
// Returns the private key.
func p384Key(t *testing.T, d []byte) *ecdh.PrivateKey {
	t.Helper()
	k, err := ecdh.P384().NewPrivateKey(d)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// buildAEADV4 seals the positive v4 cases deterministically and appends
// negative cases derived from the first blob.
//
// Parameters:
//   - t: the test handle.
//
// Returns the v4 vectors.
func buildAEADV4(t *testing.T) aeadV4Vectors {
	privR, secret, nonce := p384Key(t, seq(0x01, 48)), seq(0x80, domain.V4LinkSecretSize), seq(0xb0, domain.NonceSize)
	gone2, err := Pack(Payload{Message: []byte("here you go"), Files: []File{{Name: "id.txt", Type: "text/plain", Data: []byte("ok")}}})
	if err != nil {
		t.Fatal(err)
	}
	v := aeadV4Vectors{
		Description: "Protocol v4 (docs/protocol.md 4.4); hex fields; private keys are raw P-384 scalars; blob = pubE || ct || tag",
		AAD:         domain.AADv4,
		HKDFInfo:    domain.V4HKDFInfo,
	}
	for _, p := range []struct {
		name  string
		d, pt []byte
	}{
		{"text reply", seq(0x40, 48), []byte("gone v4 vector")},
		{"GONE2 reply", seq(0x60, 48), gone2},
		{"empty plaintext", seq(0x20, 48), nil},
	} {
		v.Cases = append(v.Cases, sealV4Vector(t, p.name, privR, p384Key(t, p.d), secret, nonce, p.pt))
	}
	v.Cases = append(v.Cases, aeadV4Negatives(t, privR, secret, nonce, v.Cases[0])...)
	v.SealErrors = buildAEADV4SealErrors(t, privR.PublicKey().Bytes(), secret)
	return v
}

// sealV4Vector produces one positive v4 case with its intermediates.
//
// Parameters:
//   - t: the test handle.
//   - name: case name.
//   - privR: requester key.
//   - eph: ephemeral key.
//   - secret: link secret.
//   - nonce: fixed nonce.
//   - pt: plaintext.
//
// Returns the case.
func sealV4Vector(t *testing.T, name string, privR, eph *ecdh.PrivateKey, secret, nonce, pt []byte) aeadV4Case {
	pubR, pubE := privR.PublicKey().Bytes(), eph.PublicKey().Bytes()
	gotNonce, blob, err := sealV4With(bytes.NewReader(nonce), eph, pubR, secret, pt)
	if err != nil || !bytes.Equal(gotNonce, nonce) {
		t.Fatalf("seal %s: %v", name, err)
	}
	z, err := eph.ECDH(privR.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	k, err := deriveV4Key(eph, privR.PublicKey(), secret, pubE, pubR)
	if err != nil {
		t.Fatal(err)
	}
	return aeadV4Case{
		Name: name, PrivR: hx(privR.Bytes()), PubR: hx(pubR), LinkSecret: hx(secret), PrivE: hx(eph.Bytes()),
		PubE: hx(pubE), Nonce: hx(nonce), Plaintext: hx(pt), Shared: hx(z), AEADKey: hx(k), Blob: hx(blob),
	}
}

// sealV4Raw seals with hdr in place of the ephemeral point's uncompressed
// encoding and secret as given, unchecked, so a lenient reader would open it.
//
// Parameters:
//   - t: the test handle.
//   - eph: the ephemeral private key.
//   - peer: the requester public key.
//   - secret: the link secret.
//   - hdr: the bytes written as pubE.
//   - nonce: fixed nonce.
//   - pt: plaintext.
//
// Returns the blob.
func sealV4Raw(t *testing.T, eph *ecdh.PrivateKey, peer *ecdh.PublicKey, secret, hdr, nonce, pt []byte) []byte {
	aead, err := v4AEAD(eph, peer, secret, hdr, peer.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return aead.Seal(bytes.Clone(hdr), nonce, pt, v4AAD(hdr))
}

// hybridP384 returns the SEC 1 hybrid encoding of an uncompressed P-384
// point, which docs/protocol.md §4.4 does not allow.
//
// Parameters:
//   - uncompressed: a 97-byte 0x04 point.
//
// Returns the hybrid encoding.
func hybridP384(uncompressed []byte) []byte {
	h := bytes.Clone(uncompressed)
	h[0] = 0x06 | uncompressed[96]&1
	return h
}

// aeadV4Negatives records the reader's verdict on corrupted inputs. Every v4
// failure is the generic "decrypt".
//
// Parameters:
//   - t: the test handle.
//   - privR: requester key.
//   - secret: the link secret used by base.
//   - nonce: the nonce used by base.
//   - base: the first positive case.
//
// Returns the negative cases.
func aeadV4Negatives(t *testing.T, privR *ecdh.PrivateKey, secret, nonce []byte, base aeadV4Case) []aeadV4Case {
	blob, eph, pt := hexBytes(base.Blob), p384Key(t, hexBytes(base.PrivE)), hexBytes(base.Plaintext)
	mut := func(i int, x byte) []byte { b := bytes.Clone(blob); b[i] ^= x; return b }
	peer, pubE := privR.PublicKey(), eph.PublicKey().Bytes()
	var out []aeadV4Case
	for _, n := range []struct {
		name                string
		key                 *ecdh.PrivateKey
		secret, nonce, blob []byte
	}{
		{"wrong requester key", p384Key(t, seq(0x02, 48)), secret, nonce, blob},
		{"wrong link secret", privR, seq(0x81, 32), nonce, blob},
		{"all-zero link secret", privR, make([]byte, 32), nonce, blob},
		{"missing link secret", privR, nil, nonce, sealV4Raw(t, eph, peer, nil, pubE, nonce, pt)},
		{"flipped ciphertext bit", privR, secret, nonce, mut(len(blob)-1, 0x01)},
		{"ephemeral point not on curve", privR, secret, nonce, mut(96, 0x01)},
		{"compressed ephemeral point", privR, secret, nonce, mut(0, 0x06)},
		{"wrong nonce", privR, secret, seq(0xb1, domain.NonceSize), blob},
		{"truncated blob", privR, secret, nonce, blob[:domain.V4HeaderSize+domain.TagSize-1]},
		{"hybrid ephemeral point", privR, secret, nonce, sealV4Raw(t, eph, peer, secret, hybridP384(pubE), nonce, pt)},
	} {
		_, err := OpenV4(n.key, n.secret, n.nonce, n.blob)
		if err == nil {
			t.Fatalf("%s: opened", n.name)
		}
		out = append(out, aeadV4Case{
			Name: n.name, PrivR: hx(n.key.Bytes()), PubR: hx(n.key.PublicKey().Bytes()), LinkSecret: hx(n.secret),
			Nonce: hx(n.nonce), Blob: hx(n.blob), Error: errCode(err),
		})
	}
	return out
}

// buildAEADV4SealErrors records SealV4's verdict on bad requester keys and
// link secrets.
//
// Parameters:
//   - t: the test handle.
//   - pubR: a valid uncompressed requester key to derive the bad ones from.
//   - secret: a valid link secret.
//
// Returns the cases.
func buildAEADV4SealErrors(t *testing.T, pubR, secret []byte) []aeadV4SealError {
	offCurve := bytes.Clone(pubR)
	offCurve[96] ^= 0x01
	pt := []byte("never sealed")
	var out []aeadV4SealError
	for _, k := range []struct {
		name        string
		key, secret []byte
	}{
		{"requester point not on curve", offCurve, secret},
		{"compressed requester point", append([]byte{0x02 | pubR[96]&1}, pubR[1:49]...), secret},
		{"hybrid requester point", hybridP384(pubR), secret},
		{"requester point at infinity", []byte{0x00}, secret},
		{"all-zero requester point", make([]byte, domain.V4PublicKeySize), secret},
		{"P-256 requester point", p256Key(t, seq(0x01, 32)).PublicKey().Bytes(), secret},
		{"missing link secret", pubR, nil},
		{"short link secret", pubR, secret[:31]},
	} {
		_, _, err := SealV4(k.key, k.secret, pt)
		if err == nil {
			t.Fatalf("%s: sealed", k.name)
		}
		out = append(out, aeadV4SealError{Name: k.name, PubR: hx(k.key), LinkSecret: hx(k.secret), Plaintext: hx(pt), Error: errCode(err)})
	}
	return out
}

// fragmentV4Inputs are the v4 reply fragment cases.
//
// Parameters:
//   - t: the test handle.
//
// Returns the inputs.
func fragmentV4Inputs(t *testing.T) []string {
	raw := p384Key(t, seq(0x01, 48)).PublicKey().Bytes()
	pub, secret, fill := domain.EncodeB64URL(raw), domain.EncodeB64URL(seq(0x80, 32)), strings.Repeat("A", 43)
	p256 := domain.EncodeB64URL(p256Key(t, seq(0x01, 32)).PublicKey().Bytes())
	compressed := domain.EncodeB64URL(append([]byte{0x02}, seq(0, 96)...))
	good := pub + "." + secret + "." + fill
	return []string{
		"v4:" + good,
		"v4:" + pub,
		"v4:" + pub + "." + fill,
		"v4:" + pub + "." + secret + ".",
		"v4:" + pub + ".." + fill,
		"v4:." + secret + "." + fill,
		"v4:" + good + "." + fill,
		"v4:" + good + "=",
		"v4:" + pub + "." + secret[:42] + "." + fill,
		"v4:" + pub + "." + secret + "A." + fill,
		"v4:" + pub + "." + secret[:42] + "_." + fill,
		"v4:" + pub + "." + secret + "." + fill[:42],
		"v4:" + pub + "." + secret + "." + fill[:42] + "B",
		"v4:" + pub[:129] + "." + secret + "." + fill,
		"v4:" + pub[:129] + "_." + secret + "." + fill,
		"v4:" + p256 + "." + secret + "." + fill,
		"v4:" + p256 + "." + fill,
		"v4:" + compressed + "." + secret + "." + fill,
		"v4:" + domain.EncodeB64URL(hybridP384(raw)) + "." + secret + "." + fill,
		"v4:" + pub + "%2E" + secret + "." + fill,
		"v04:" + good,
		"V4:" + good,
		"v2:" + good,
		"v5:" + good,
		"v256:" + good,
		"v5:",
		"v4:" + strings.Repeat("A", 600),
	}
}
