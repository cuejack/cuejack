package push

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/cuejack/cuejack/internal/redact"
	"github.com/cuejack/cuejack/internal/task"
)

const (
	testKeyID  = "ABC123DEFG"
	testTeamID = "TEAM456XYZ"
)

// newTestKey generates a throwaway P-256 key as a .p8 file holds it. No
// real key is in a test (boundary 6).
func newTestKey(t testing.TB) (pemBytes []byte, priv *ecdsa.PrivateKey) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), priv
}

// secrets are the texts of key that must reach no output: the PEM body
// and the private scalar, in the encodings a careless format would give.
func secrets(t testing.TB, pemBytes []byte, priv *ecdsa.PrivateKey) []string {
	t.Helper()
	block, _ := pem.Decode(pemBytes)
	body := base64.StdEncoding.EncodeToString(block.Bytes)
	d := priv.D.Bytes()
	return []string{body[:24], body[len(body)-24:], base64.StdEncoding.EncodeToString(d), base64.RawURLEncoding.EncodeToString(d),
		new(big.Int).SetBytes(d).Text(16), priv.D.String(), "BEGIN PRIVATE KEY"}
}

// sent is one request as the fake Apple took it.
type sent struct {
	Proto   int
	Token   string
	Bearer  string
	Header  http.Header
	Payload []byte
}

// fakeAPNs is Apple's HTTP/2 endpoint for tests: it records each request
// and answers what answer says (nil: 200).
type fakeAPNs struct {
	t      testing.TB
	server *httptest.Server
	mu     sync.Mutex
	got    []sent
	answer func(n int, s sent) (status int, reason string)
	hold   chan struct{}
	// id replaces the apns-id of each answer; during runs while request n
	// is in flight, before its answer.
	id     string
	during func(n int, s sent)
}

// testAPNsID is an apns-id as Apple gives one.
const testAPNsID = "0f8fad5b-d9cb-469f-a165-70867728950e"

func newFakeAPNs(t testing.TB) *fakeAPNs {
	f := &fakeAPNs{t: t}
	f.server = httptest.NewUnstartedServer(http.HandlerFunc(f.serve))
	f.server.EnableHTTP2 = true
	f.server.StartTLS()
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeAPNs) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	s := sent{Proto: r.ProtoMajor, Token: strings.TrimPrefix(r.URL.Path, "/3/device/"), Header: r.Header.Clone(), Payload: body,
		Bearer: strings.TrimPrefix(r.Header.Get("authorization"), "bearer ")}
	f.mu.Lock()
	f.got = append(f.got, s)
	n, answer, hold, id, during := len(f.got), f.answer, f.hold, f.id, f.during
	f.mu.Unlock()
	if during != nil {
		during(n, s)
	}
	if hold != nil {
		select {
		case <-hold:
		case <-r.Context().Done():
			return
		}
	}
	status, reason := http.StatusOK, ""
	if answer != nil {
		status, reason = answer(n, s)
	}
	if id == "" {
		id = testAPNsID
	}
	w.Header().Set("apns-id", id)
	w.WriteHeader(status)
	if reason != "" {
		_ = json.NewEncoder(w).Encode(map[string]string{"reason": reason})
	}
}

func (f *fakeAPNs) requests() []sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sent(nil), f.got...)
}

func (f *fakeAPNs) answers(fn func(n int, s sent) (int, string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answer = fn
}

// sender makes a Sender of key that talks only to the fake.
func (f *fakeAPNs) sender(key *Key) *Sender {
	s := NewSender(key)
	// The production client and its redirect policy, with the fake's
	// certificates.
	s.client.Transport = f.server.Client().Transport
	s.hosts = map[string]string{task.PushProduction: f.server.URL, task.PushSandbox: f.server.URL}
	return s
}

// claims checks a provider token against the public key and returns its
// header and claims.
func claims(t testing.TB, bearer string, pub *ecdsa.PublicKey) (kid, iss string, iat int64) {
	t.Helper()
	parts := strings.Split(bearer, ".")
	if len(parts) != 3 {
		t.Fatalf("a provider token has three parts, got %d", len(parts))
	}
	dec := func(s string) []byte {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var header struct{ Alg, Kid string }
	var body struct {
		Iss string
		Iat int64
	}
	if json.Unmarshal(dec(parts[0]), &header) != nil || json.Unmarshal(dec(parts[1]), &body) != nil || header.Alg != "ES256" {
		t.Fatalf("header or claims: %s %s", dec(parts[0]), dec(parts[1]))
	}
	sig := dec(parts[2])
	if len(sig) != 64 {
		t.Fatalf("an ES256 signature is 64 bytes, got %d", len(sig))
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("the provider token's signature does not verify")
	}
	return header.Kid, body.Iss, body.Iat
}

func deviceToken(n byte) redact.Secret {
	return redact.NewSecret(strings.Repeat(string("0123456789abcdef"[n%16]), 64))
}

func mustKey(t testing.TB) (*Key, []byte, *ecdsa.PrivateKey) {
	t.Helper()
	pemBytes, priv := newTestKey(t)
	key, err := ParseKey(pemBytes, testKeyID, testTeamID, "")
	if err != nil {
		t.Fatal(err)
	}
	return key, pemBytes, priv
}
