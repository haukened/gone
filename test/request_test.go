package integration_test

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/haukened/gone/v4/internal/app"
	"github.com/haukened/gone/v4/internal/config"
	"github.com/haukened/gone/v4/internal/domain"
	"github.com/haukened/gone/v4/internal/envelope"
	"github.com/haukened/gone/v4/internal/httpx"
)

// newRequestServer serves the real router over a temporary store with
// secret requests enabled and no rate limits.
func newRequestServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(newRequestHandler(t))
	t.Cleanup(srv.Close)
	return srv
}

// newRequestHandler is the real router over a temporary store with secret
// requests enabled and no rate limits.
func newRequestHandler(t *testing.T) http.Handler {
	t.Helper()
	return newRequestHandlerAt(t, t.TempDir())
}

// newRequestHandlerAt is newRequestHandler with its store under dir.
func newRequestHandlerAt(t *testing.T, dir string) http.Handler {
	t.Helper()
	cfg := config.DefaultAppConfig
	svc := newServiceAt(t, &cfg, dir)
	svc.Requests = svc.Store.(app.RequestStore)
	h := httpx.New(svc, cfg.MaxBytes, nil)
	h.MinTTL, h.MaxTTL = cfg.MinTTL, cfg.MaxTTL
	h.Requests = svc
	return h.Router()
}

type createdRequest struct {
	ID          string `json:"id"`
	ManageToken string `json:"manage_token"`
	FillToken   string `json:"fill_token"`
}

// reply is a fully read and closed HTTP response.
type reply struct {
	code   int
	header http.Header
	body   []byte
}

func requestDo(t *testing.T, method, url string, body []byte, headers ...string) reply {
	t.Helper()
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return reply{code: resp.StatusCode, header: resp.Header, body: b}
}

func requestCreate(t *testing.T, base string) createdRequest {
	t.Helper()
	resp := requestDo(t, http.MethodPost, base+"/api/request", nil, "X-Gone-TTL", "30m")
	if resp.code != http.StatusCreated {
		t.Fatalf("create = %d", resp.code)
	}
	var c createdRequest
	if err := json.Unmarshal(resp.body, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// requestKeys makes a requester's key pair and the fragment of its reply
// link for a protocol version.
func requestKeys(t *testing.T, version uint8, fill string) (*ecdh.PrivateKey, envelope.ReplyFragment) {
	t.Helper()
	f := envelope.ReplyFragment{Version: version, Fill: domain.FillToken(fill)}
	var priv *ecdh.PrivateKey
	var err error
	if version == domain.ProtocolV3 {
		priv, err = ecdh.P256().GenerateKey(rand.Reader)
	} else {
		priv, f.LinkSecret, err = envelope.NewRequestKey()
	}
	if err != nil {
		t.Fatal(err)
	}
	f.PublicKey = priv.PublicKey().Bytes()
	return priv, f
}

// requestReply seals plaintext for frag and PUTs it as the request's reply,
// returning the status code.
func requestReply(t *testing.T, base string, c createdRequest, frag envelope.ReplyFragment, plaintext []byte) int {
	t.Helper()
	nonce, blob, err := envelope.SealReply(frag, plaintext)
	if err != nil {
		t.Fatal(err)
	}
	resp := requestDo(t, http.MethodPut, base+"/api/request/"+c.ID+"/reply", blob,
		"X-Gone-Version", strconv.Itoa(int(frag.Version)), "X-Gone-Nonce", domain.EncodeB64URL(nonce), httpx.HeaderFill, c.FillToken,
		"Content-Length", strconv.Itoa(len(blob)))
	return resp.code
}

func requestState(t *testing.T, base string, c createdRequest) string {
	t.Helper()
	resp := requestDo(t, http.MethodGet, base+"/api/request/"+c.ID+"/status", nil, httpx.HeaderManage, c.ManageToken)
	if resp.code == http.StatusNotFound {
		return "gone"
	}
	var st struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(resp.body, &st); err != nil {
		t.Fatal(err)
	}
	return st.State
}

// TestRequestRoundTrip runs a whole request over HTTP: the requester's key
// stays here, the server only sees ciphertext, and the reply opens once. It
// covers v4 and the v3 requests that were waiting when a server is upgraded.
func TestRequestRoundTrip(t *testing.T) {
	for _, version := range []uint8{domain.ProtocolV3, domain.ProtocolV4} {
		t.Run("v"+strconv.Itoa(int(version)), func(t *testing.T) { requestRoundTrip(t, version) })
	}
}

func requestRoundTrip(t *testing.T, version uint8) {
	srv := newRequestServer(t)
	c := requestCreate(t, srv.URL)
	priv, frag := requestKeys(t, version, c.FillToken)
	link, err := envelope.ParseReplyLink(srv.URL + "/reply/" + c.ID + "#" + frag.String())
	if err != nil {
		t.Fatalf("ParseReplyLink: %v", err)
	}
	if resp := requestDo(t, http.MethodGet, srv.URL+"/api/request/"+c.ID, nil, httpx.HeaderFill, c.FillToken); resp.code != http.StatusOK {
		t.Fatalf("open check = %d", resp.code)
	}
	if got := requestState(t, srv.URL, c); got != "waiting" {
		t.Fatalf("state = %q", got)
	}
	pt, err := envelope.Pack(envelope.Payload{Message: []byte("db password"), Files: []envelope.File{{Name: "k.txt", Type: "text/plain", Data: []byte("key")}}})
	if err != nil {
		t.Fatal(err)
	}
	if code := requestReply(t, srv.URL, c, link.Fragment, pt); code != http.StatusCreated {
		t.Fatalf("reply = %d", code)
	}
	if code := requestReply(t, srv.URL, c, link.Fragment, pt); code != http.StatusNotFound {
		t.Fatalf("second reply = %d, want 404", code)
	}
	if got := requestState(t, srv.URL, c); got != "ready" {
		t.Fatalf("state after reply = %q", got)
	}
	if resp := requestDo(t, http.MethodGet, srv.URL+"/api/secret/"+c.ID, nil); resp.code != http.StatusNotFound {
		t.Fatalf("reply claimable via secret route: %d", resp.code)
	}
	if resp := requestDo(t, http.MethodGet, srv.URL+"/api/request/"+c.ID+"/reply", nil, httpx.HeaderManage, c.FillToken); resp.code != http.StatusNotFound {
		t.Fatalf("reply claimable with the fill token: %d", resp.code)
	}
	requestOpenReply(t, srv.URL, c, priv, frag)
	if got := requestState(t, srv.URL, c); got != "gone" {
		t.Fatalf("state after open = %q", got)
	}
}

// requestOpenReply claims, decrypts, checks and acknowledges the reply.
func requestOpenReply(t *testing.T, base string, c createdRequest, priv *ecdh.PrivateKey, frag envelope.ReplyFragment) {
	t.Helper()
	resp := requestDo(t, http.MethodGet, base+"/api/request/"+c.ID+"/reply", nil, httpx.HeaderManage, c.ManageToken)
	if resp.code != http.StatusOK || resp.header.Get("X-Gone-Version") != strconv.Itoa(int(frag.Version)) {
		t.Fatalf("claim = %d version %q", resp.code, resp.header.Get("X-Gone-Version"))
	}
	blob := resp.body
	nonce, err := domain.DecodeB64URL(resp.header.Get("X-Gone-Nonce"))
	if err != nil {
		t.Fatal(err)
	}
	pt, err := envelope.OpenReply(frag, priv.Bytes(), nonce, blob)
	if err != nil {
		t.Fatalf("OpenReply: %v", err)
	}
	p, err := envelope.Unpack(pt)
	if err != nil || string(p.Message) != "db password" || len(p.Files) != 1 || string(p.Files[0].Data) != "key" {
		t.Fatalf("payload = %+v, %v", p, err)
	}
	ack := requestDo(t, http.MethodDelete, base+"/api/request/"+c.ID+"/reply", nil, httpx.HeaderClaim, resp.header.Get(httpx.HeaderClaim))
	if ack.code != http.StatusNoContent {
		t.Fatalf("ack = %d", ack.code)
	}
}

func TestRequestCancel(t *testing.T) {
	srv := newRequestServer(t)
	c := requestCreate(t, srv.URL)
	if resp := requestDo(t, http.MethodPost, srv.URL+"/api/request/"+c.ID+"/revoke", nil, httpx.HeaderManage, c.ManageToken); resp.code != http.StatusNoContent {
		t.Fatalf("cancel = %d", resp.code)
	}
	if resp := requestDo(t, http.MethodGet, srv.URL+"/api/request/"+c.ID, nil, httpx.HeaderFill, c.FillToken); resp.code != http.StatusNotFound {
		t.Fatalf("open check after cancel = %d", resp.code)
	}
	_, frag := requestKeys(t, domain.ProtocolV4, c.FillToken)
	if code := requestReply(t, srv.URL, c, frag, []byte("x")); code != http.StatusNotFound {
		t.Fatalf("reply after cancel = %d", code)
	}
}
