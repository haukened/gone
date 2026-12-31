package cli

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/haukened/gone/v3/internal/cli/reqdb"
	"github.com/haukened/gone/v3/internal/domain"
	"github.com/haukened/gone/v3/internal/envelope"
)

// saveAsV3 rewrites te's saved request the way a gone without protocol v4
// made it: a P-256 key and a v3 reply link with the same fill token.
//
// Parameters:
//   - t: the test.
//   - te: the requester.
//
// Returns the v3 reply link.
func saveAsV3(t *testing.T, te *testEnv) string {
	t.Helper()
	row := savedRows(t, te)[0]
	link, err := envelope.ParseReplyLink(row.ReplyLink)
	if err != nil {
		t.Fatal(err)
	}
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	link.Fragment = envelope.ReplyFragment{Version: domain.ProtocolV3, PublicKey: priv.PublicKey().Bytes(), Fill: link.Fragment.Fill}
	row.PrivateKey, row.ReplyLink = priv.Bytes(), link.String()
	putRow(t, te, row)
	return row.ReplyLink
}

// putRow saves row in te's request database.
//
// Parameters:
//   - t: the test.
//   - te: the requester.
//   - row: the row.
func putRow(t *testing.T, te *testEnv, row reqdb.Row) {
	t.Helper()
	db, err := reqdb.Open(filepath.Join(te.configDir, configDirName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err = db.Put(context.Background(), row); err != nil {
		t.Fatal(err)
	}
}

// TestRequestMadeBeforeV4 answers and opens a request that was waiting when
// gone was upgraded.
func TestRequestMadeBeforeV4(t *testing.T) {
	te := newTestEnv(t)
	srv := newGoneServer(t, te)
	id := requestJSON(t, te, srv.URL)["id"]
	link := saveAsV3(t, te)
	if r := replier(t, te); replyWith(r, link, "old but fine") != exitOK {
		t.Fatalf("reply: %s", r.stderr)
	}
	te.reset()
	if code := te.run("request", "open", id); code != exitOK || te.stdout.String() != "old but fine" {
		t.Fatalf("open exit %d: %q %s", code, te.stdout, te.stderr)
	}
}

// TestRequestRefusesOtherVersion checks a v4 request does not open a reply
// the server labels v3, and keeps the request.
func TestRequestRefusesOtherVersion(t *testing.T) {
	te := newTestEnv(t)
	srv := newGoneServer(t, te)
	created := requestJSON(t, te, srv.URL)
	saved := savedRows(t, te)[0]
	link := saveAsV3(t, te)
	if r := replier(t, te); replyWith(r, link, "downgraded") != exitOK {
		t.Fatalf("reply: %s", r.stderr)
	}
	putRow(t, te, saved)
	te.reset()
	if code := te.run("request", "open", created["id"]); code != exitIntegrity || te.stdout.Len() != 0 {
		t.Fatalf("open exit %d: %q %s", code, te.stdout, te.stderr)
	}
	if rows := savedRows(t, te); len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
}

// TestRequestOpenDamagedRow checks a saved request whose link can't be read
// is reported before the reply is claimed.
func TestRequestOpenDamagedRow(t *testing.T) {
	te := newTestEnv(t)
	srv := newGoneServer(t, te)
	created := requestJSON(t, te, srv.URL)
	if r := replier(t, te); replyWith(r, created["link"], "x") != exitOK {
		t.Fatalf("reply: %s", r.stderr)
	}
	good := savedRows(t, te)[0]
	bad := good
	bad.ReplyLink = "damaged"
	putRow(t, te, bad)
	te.reset()
	if code := te.run("request", "open", created["id"]); code != exitIO || !strings.Contains(te.stderr.String(), "saved request") {
		t.Fatalf("open exit %d: %s", code, te.stderr)
	}
	putRow(t, te, good)
	te.reset()
	if code := te.run("request", "open", created["id"]); code != exitOK || te.stdout.String() != "x" {
		t.Fatalf("open after repair exit %d: %q %s", code, te.stdout, te.stderr)
	}
}

// TestRequestOldServer checks no request is made on a server that would
// refuse its reply, whether or not it has a policy route.
func TestRequestOldServer(t *testing.T) {
	for name, policy := range map[string]string{
		"v3.12": `{"passphrase_required":false,"max_files":10,"sign_in_required":false}`,
		"older": "",
	} {
		t.Run(name, func(t *testing.T) {
			te := newTestEnv(t)
			srv := newTLS(t, te, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/policy" {
					t.Errorf("sent %s %s", r.Method, r.URL.Path)
				}
				if policy == "" {
					http.NotFound(w, r)
					return
				}
				_, _ = io.WriteString(w, policy)
			}))
			if code := te.run("request", "-s", srv.URL); code != exitUsage || !strings.Contains(te.stderr.String(), "older version of Gone") {
				t.Fatalf("exit %d: %s", code, te.stderr)
			}
			if rows := savedRows(t, te); len(rows) != 0 {
				t.Fatalf("a refused request was saved: %+v", rows)
			}
		})
	}
}

// TestLinkSecretNeverSent records everything both sides send during a whole
// request and checks the link secret and public key are not in it.
func TestLinkSecretNeverSent(t *testing.T) {
	te := newTestEnv(t)
	var mu sync.Mutex
	var sent bytes.Buffer
	h := newGoneHandler(t)
	srv := newTLS(t, te, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		mu.Lock()
		sent.WriteString(r.RequestURI + "\n")
		_ = r.Header.Write(&sent)
		sent.Write(body)
		mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	created := requestJSON(t, te, srv.URL)
	if r := replier(t, te); replyWith(r, created["link"], "x") != exitOK {
		t.Fatalf("reply: %s", r.stderr)
	}
	te.reset()
	if code := te.run("request", "open", created["id"]); code != exitOK {
		t.Fatalf("open exit %d: %s", code, te.stderr)
	}
	link, err := envelope.ParseReplyLink(created["link"])
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(sent.String(), link.Fragment.Fill.String()) {
		t.Fatal("the recording is missing the fill token")
	}
	for name, b := range map[string][]byte{"link secret": link.Fragment.LinkSecret, "public key": link.Fragment.PublicKey} {
		if bytes.Contains(sent.Bytes(), b) || strings.Contains(sent.String(), domain.EncodeB64URL(b)) {
			t.Errorf("the %s was sent to the server", name)
		}
	}
}
