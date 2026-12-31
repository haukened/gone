package integration_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/haukened/gone/v3/internal/domain"
	"github.com/haukened/gone/v3/internal/envelope"
)

// interopPayload packs a case as the browser and CLI both do.
func interopPayload(t *testing.T, tc interopCase) []byte {
	t.Helper()
	p := envelope.Payload{Message: []byte(tc.message)}
	for _, f := range tc.files {
		p.Files = append(p.Files, envelope.File{Name: f.Name, Type: f.Type, Data: f.Data})
	}
	pt, err := envelope.Pack(p)
	if err != nil {
		t.Fatal(err)
	}
	return pt
}

// replyVersions are the protocol versions both reply interop tests cover.
var replyVersions = []uint8{domain.ProtocolV3, domain.ProtocolV4}

// TestInteropReplyBrowserToGo seals a reply with the reply page's code and
// opens it with internal/envelope, under both reply versions.
func TestInteropReplyBrowserToGo(t *testing.T) {
	requireNode(t)
	for _, version := range replyVersions {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) { interopBrowserToGo(t, version) })
	}
}

func interopBrowserToGo(t *testing.T, version uint8) {
	priv, frag := requestKeys(t, version, strings.Repeat("A", 43))
	for _, tc := range interopCases[:2] {
		t.Run(tc.name, func(t *testing.T) {
			sealed := bridge(t, jsMsg{Op: "sealReply", Version: version, Key: domain.EncodeB64URL(frag.PublicKey),
				Secret: domain.EncodeB64URL(frag.LinkSecret), Message: tc.message, Files: tc.files})
			pt, err := envelope.OpenReply(frag, priv.Bytes(), sealed.Nonce, sealed.Body)
			if err != nil {
				t.Fatalf("OpenReply: %v", err)
			}
			p, err := envelope.Unpack(pt)
			if err != nil {
				t.Fatal(err)
			}
			got := jsMsg{Message: string(p.Message)}
			for _, f := range p.Files {
				got.Files = append(got.Files, jsFile{Name: f.Name, Type: f.Type, Data: f.Data})
			}
			assertPayload(t, got, tc)
		})
	}
}

// TestInteropReplyGoToBrowser seals a reply with internal/envelope to a key
// made by the browser code, and opens it with the request page's code, under
// both reply versions.
func TestInteropReplyGoToBrowser(t *testing.T) {
	requireNode(t)
	for _, version := range replyVersions {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) { interopGoToBrowser(t, version) })
	}
}

func interopGoToBrowser(t *testing.T, version uint8) {
	key := bridge(t, jsMsg{Op: "requestKey", Version: version})
	frag := envelope.ReplyFragment{Version: version}
	var err error
	if frag.PublicKey, err = domain.DecodeB64URL(key.Key); err != nil {
		t.Fatal(err)
	}
	if version == domain.ProtocolV4 {
		if frag.LinkSecret, err = domain.DecodeB64URL(key.Secret); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range interopCases[:2] {
		t.Run(tc.name, func(t *testing.T) {
			nonce, blob, err := envelope.SealReply(frag, interopPayload(t, tc))
			if err != nil {
				t.Fatal(err)
			}
			got := bridge(t, jsMsg{Op: "openReply", Version: version, Key: key.Key, Secret: key.Secret, Private: key.Private, Nonce: nonce, Body: blob})
			assertPayload(t, got, tc)
		})
	}
}
