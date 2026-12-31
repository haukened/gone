package envelope

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/haukened/gone/v4/internal/domain"
)

func TestReplyLinkRoundTrip(t *testing.T) {
	pub, secret := p384Key(t, seq(1, 48)).PublicKey().Bytes(), seq(0x80, 32)
	f, err := NewReplyFragment(pub, secret, testManageToken)
	if err != nil {
		t.Fatalf("NewReplyFragment: %v", err)
	}
	if f.Version != domain.ProtocolV4 || !bytes.Equal(f.LinkSecret, secret) {
		t.Fatalf("fragment = %+v", f)
	}
	id := strings.Repeat("ab", 16)
	raw := "https://gone.example/reply/" + id + "#" + f.String()
	l, err := ParseReplyLink(raw)
	if err != nil {
		t.Fatalf("ParseReplyLink: %v", err)
	}
	if l.String() != raw || l.Origin != "https://gone.example" || l.ID.String() != id {
		t.Fatalf("link = %+v", l)
	}
	if !bytes.Equal(l.Fragment.PublicKey, pub) || l.Fragment.Fill.String() != testManageToken {
		t.Fatalf("fragment = %+v", l.Fragment)
	}
}

func TestNewReplyFragmentInvalid(t *testing.T) {
	pub, secret := p384Key(t, seq(1, 48)).PublicKey().Bytes(), seq(0x80, 32)
	if _, err := NewReplyFragment(p256Key(t, seq(1, 32)).PublicKey().Bytes(), secret, testManageToken); !errors.Is(err, ErrInvalidFragment) {
		t.Fatalf("P-256 key: %v", err)
	}
	if _, err := NewReplyFragment(pub, secret[:31], testManageToken); !errors.Is(err, ErrInvalidFragment) {
		t.Fatalf("short link secret: %v", err)
	}
	if _, err := NewReplyFragment(pub[:96], secret, testManageToken); !errors.Is(err, ErrInvalidFragment) {
		t.Fatalf("short key: %v", err)
	}
	if _, err := NewReplyFragment(pub, secret, "short"); !errors.Is(err, ErrInvalidFragment) {
		t.Fatalf("short fill: %v", err)
	}
}

func TestParseReplyLinkInvalid(t *testing.T) {
	pub := domain.EncodeB64URL(p256Key(t, seq(1, 32)).PublicKey().Bytes())
	frag := "v3:" + pub + "." + testManageToken
	id := strings.Repeat("ab", 16)
	cases := []struct {
		raw string
		err error
	}{
		{"https://gone.example/secret/" + id + "#" + frag, ErrInvalidLink},
		{"https://gone.example/reply/nope#" + frag, ErrInvalidLink},
		{"https://gone.example/reply/" + id + "?x#" + frag, ErrInvalidLink},
		{"ftp://gone.example/reply/" + id + "#" + frag, ErrInvalidLink},
		{"https://gone.example/reply/" + id + "#v3:" + pub, ErrInvalidFragment},
		{"https://gone.example/reply/" + id + "#v1:" + pub + "." + testManageToken, domain.ErrInvalidVersion},
	}
	for _, c := range cases {
		if _, err := ParseReplyLink(c.raw); !errors.Is(err, c.err) {
			t.Errorf("ParseReplyLink(%q) = %v, want %v", c.raw, err, c.err)
		}
	}
}
