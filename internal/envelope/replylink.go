package envelope

import (
	"strconv"
	"strings"

	"github.com/haukened/gone/v3/internal/domain"
)

// ReplyFragment is a validated reply-link fragment (protocol §7.4): the
// protocol version, the requester's public key, the link secret (v4 only)
// and the request's fill token.
type ReplyFragment struct {
	// Version is domain.ProtocolV3 or domain.ProtocolV4.
	Version uint8
	// PublicKey is the requester's uncompressed public key, first byte 0x04:
	// 97 bytes on P-384 for v4, 65 bytes on P-256 for v3. Whether it is a
	// point on the curve is checked when sealing.
	PublicKey []byte
	// LinkSecret is the 32-byte v4 link secret, nil for v3. It must never be
	// sent to the server.
	LinkSecret []byte
	// Fill authorizes the reply; send it only in X-Gone-Fill.
	Fill domain.FillToken
}

// String renders the fragment without the leading '#':
// "v4:" b64u(pubR) "." b64u(linkSecret) "." fillToken, or for v3
// "v3:" b64u(pubR) "." fillToken.
//
// Returns the canonical fragment text.
func (f ReplyFragment) String() string {
	parts := []string{domain.EncodeB64URL(f.PublicKey)}
	if f.Version != domain.ProtocolV3 {
		parts = append(parts, domain.EncodeB64URL(f.LinkSecret))
	}
	return "v" + strconv.Itoa(int(f.Version)) + ":" + strings.Join(append(parts, f.Fill.String()), ".")
}

// ParseReplyFragment parses a raw, still percent-encoded reply fragment
// without its leading '#'. It checks the grammar and lengths only.
//
// Parameters:
//   - s: fragment text, e.g. "v4:<130 chars>.<43 chars>.<43 chars>".
//
// Returns the fragment; domain.ErrInvalidVersion for a fragment of another
// version; or ErrInvalidFragment for anything else.
func ParseReplyFragment(s string) (ReplyFragment, error) {
	version, payload, err := splitReplyVersion(s)
	if err != nil {
		return ReplyFragment{}, err
	}
	keySize, wantParts := domain.V4PublicKeySize, 3
	if version == domain.ProtocolV3 {
		keySize, wantParts = domain.V3PublicKeySize, 2
	}
	parts := strings.Split(payload, ".")
	if len(parts) != wantParts {
		return ReplyFragment{}, ErrInvalidFragment
	}
	f := ReplyFragment{Version: version}
	if f.PublicKey, err = decodeSized(parts[0], keySize); err != nil || f.PublicKey[0] != 0x04 {
		return ReplyFragment{}, ErrInvalidFragment
	}
	if version != domain.ProtocolV3 {
		if f.LinkSecret, err = decodeSized(parts[1], domain.V4LinkSecretSize); err != nil {
			return ReplyFragment{}, err
		}
	}
	if f.Fill, err = domain.ParseFillToken(parts[wantParts-1]); err != nil {
		return ReplyFragment{}, ErrInvalidFragment
	}
	return f, nil
}

// decodeSized decodes strict base64url that must hold exactly n bytes.
//
// Parameters:
//   - s: the encoded text.
//   - n: the required decoded length.
//
// Returns the bytes or ErrInvalidFragment.
func decodeSized(s string, n int) ([]byte, error) {
	b, err := domain.DecodeB64URL(s)
	if err != nil || len(b) != n {
		return nil, ErrInvalidFragment
	}
	return b, nil
}

// splitReplyVersion splits the "v" version ":" prefix off a reply fragment.
//
// Parameters:
//   - s: fragment text without '#'.
//
// Returns the version and the text after the prefix; domain.ErrInvalidVersion
// for another canonical version; or ErrInvalidFragment.
func splitReplyVersion(s string) (uint8, string, error) {
	if len(s) > maxFragmentLen || !strings.HasPrefix(s, "v") {
		return 0, "", ErrInvalidFragment
	}
	verStr, payload, found := strings.Cut(s[1:], ":")
	if !found || !isCanonicalDecimal(verStr) {
		return 0, "", ErrInvalidFragment
	}
	version, err := domain.ParseReplyVersion(verStr)
	return version, payload, err
}

// ReplyLink is a parsed reply link: the link a requester gives to the person
// who holds the secret.
type ReplyLink struct {
	// Origin is scheme://host[:port], with no path, user info, query or fragment.
	Origin string
	// ID is the request ID.
	ID domain.SecretID
	// Fragment carries the requester's public key, the link secret and the
	// fill token.
	Fragment ReplyFragment
}

// String renders the link as <origin>/reply/<id>#<fragment>.
//
// Returns the link text.
func (l ReplyLink) String() string {
	return l.Origin + "/reply/" + l.ID.String() + "#" + l.Fragment.String()
}

// NewReplyFragment validates and builds the fragment of a new request, which
// is always v4. The key and link secret are copied.
//
// Parameters:
//   - pub: the requester's uncompressed P-384 public key.
//   - linkSecret: the request's 32-byte link secret.
//   - fill: the fill token returned by the server.
//
// Returns the fragment or ErrInvalidFragment.
func NewReplyFragment(pub, linkSecret []byte, fill string) (ReplyFragment, error) {
	return ParseReplyFragment(ReplyFragment{
		Version: domain.LatestReplyVersion, PublicKey: pub, LinkSecret: linkSecret, Fill: domain.FillToken(fill),
	}.String())
}

// ParseReplyLink parses an absolute reply link. The path must be exactly
// /reply/<id>; the fragment is matched raw (still percent-encoded).
//
// Parameters:
//   - raw: the full link.
//
// Returns the link; domain.ErrInvalidVersion for another fragment version; or
// ErrInvalidLink / ErrInvalidFragment.
func ParseReplyLink(raw string) (ReplyLink, error) {
	u, err := parseSecretLinkURL(raw)
	if err != nil {
		return ReplyLink{}, ErrInvalidLink
	}
	idStr, ok := strings.CutPrefix(u.EscapedPath(), "/reply/")
	id, idErr := domain.ParseID(idStr)
	if !ok || idErr != nil {
		return ReplyLink{}, ErrInvalidLink
	}
	f, err := ParseReplyFragment(u.EscapedFragment())
	if err != nil {
		return ReplyLink{}, err
	}
	return ReplyLink{Origin: originOf(u), ID: id, Fragment: f}, nil
}
