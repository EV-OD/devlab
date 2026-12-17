package server

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"testing/fstest"
	"time"
)

func TestParseFrontmatter(t *testing.T) {
	meta, body := parseFrontmatter("---\nid: 01\ntitle: A: B\n---\n\n# Hello\n")
	if meta["id"] != "01" || meta["title"] != "A: B" {
		t.Fatalf("meta = %v", meta)
	}
	if body != "# Hello\n" {
		t.Fatalf("body = %q", body)
	}
	meta, body = parseFrontmatter("# No header\n")
	if len(meta) != 0 || body != "# No header\n" {
		t.Fatalf("no-header case: %v %q", meta, body)
	}
}

func TestLoadTicketsSortedWithDefaults(t *testing.T) {
	fsys := fstest.MapFS{
		"02-b/TASK.md": {Data: []byte("---\ntitle: Second\nruns_on: amd1, amd2\nminutes: 45\n---\nbody")},
		"01-a/TASK.md": {Data: []byte("# plain")},
		"notes.txt":    {Data: []byte("ignored")},
	}
	got, err := loadTickets(fsys)
	if err != nil || len(got) != 2 {
		t.Fatalf("got %v, err %v", got, err)
	}
	if got[0].Slug != "01-a" || got[0].ID != "01" || got[0].Title != "01-a" {
		t.Fatalf("first = %+v", got[0])
	}
	if got[1].Minutes != 45 || len(got[1].RunsOn) != 2 {
		t.Fatalf("second = %+v", got[1])
	}
}

func TestToken(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	now := time.Now()
	tok := signToken(secret, now.Add(time.Hour))
	if !verifyToken(secret, tok, now) {
		t.Fatal("valid token rejected")
	}
	if verifyToken(secret, tok, now.Add(2*time.Hour)) {
		t.Fatal("expired token accepted")
	}
	if verifyToken([]byte("another-secret-another-secret-xx"), tok, now) {
		t.Fatal("token verified with the wrong secret")
	}
	if verifyToken(secret, tok+"x", now) || verifyToken(secret, "garbage", now) {
		t.Fatal("tampered token accepted")
	}
}

func TestLimiter(t *testing.T) {
	l := newLimiter()
	now := time.Now()
	for i := 0; i < maxFailures; i++ {
		if l.blocked("a", now) {
			t.Fatal("blocked too early")
		}
		l.add("a", now)
	}
	if !l.blocked("a", now) || l.blocked("b", now) {
		t.Fatal("limiter should block only the failing client")
	}
	if l.blocked("a", now.Add(failWindow+time.Second)) {
		t.Fatal("block should expire")
	}
}

func TestAppendTrim(t *testing.T) {
	b := appendTrim([]byte("abcd"), []byte("efgh"), 6)
	if string(b) != "cdefgh" {
		t.Fatalf("got %q", b)
	}
}

func TestAccessVerify(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	certs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kid": "k1", "kty": "RSA",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	defer certs.Close()
	v := newAccessVerifier("lab", "aud123")
	v.certsURL = certs.URL

	mint := func(k *rsa.PrivateKey, iss string, aud any, exp time.Time) string {
		b64 := func(x any) string { j, _ := json.Marshal(x); return base64.RawURLEncoding.EncodeToString(j) }
		head := b64(map[string]string{"alg": "RS256", "kid": "k1"})
		body := b64(map[string]any{"iss": iss, "aud": aud, "exp": exp.Unix()})
		sum := sha256.Sum256([]byte(head + "." + body))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, sum[:])
		return head + "." + body + "." + base64.RawURLEncoding.EncodeToString(sig)
	}
	now := time.Now()
	iss := "https://lab.cloudflareaccess.com"
	if !v.verify(mint(key, iss, []string{"aud123"}, now.Add(time.Hour)), now) {
		t.Fatal("valid token rejected")
	}
	if v.verify(mint(key, iss, []string{"other"}, now.Add(time.Hour)), now) {
		t.Fatal("wrong audience accepted")
	}
	if v.verify(mint(key, "https://evil.example", []string{"aud123"}, now.Add(time.Hour)), now) {
		t.Fatal("wrong issuer accepted")
	}
	if v.verify(mint(key, iss, []string{"aud123"}, now.Add(-time.Minute)), now) {
		t.Fatal("expired token accepted")
	}
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	if v.verify(mint(other, iss, []string{"aud123"}, now.Add(time.Hour)), now) {
		t.Fatal("token signed by an unknown key accepted")
	}
	if v.verify("", now) || v.verify("a.b.c", now) {
		t.Fatal("garbage accepted")
	}
}

func TestPinnedAlgorithms(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/known_hosts"
	data := "# comment\n10.99.0.2 ssh-ed25519 AAAA\n[10.0.0.5]:2222 ecdsa-sha2-nistp256 AAAA\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := pinnedAlgorithms(path, "10.99.0.2:22"); len(got) != 1 || got[0] != "ssh-ed25519" {
		t.Fatalf("port 22: %v", got)
	}
	if got := pinnedAlgorithms(path, "10.0.0.5:2222"); len(got) != 1 || got[0] != "ecdsa-sha2-nistp256" {
		t.Fatalf("custom port: %v", got)
	}
	if got := pinnedAlgorithms(path, "10.9.9.9:22"); len(got) != 0 {
		t.Fatalf("unknown host: %v", got)
	}
}
