package server

import (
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
