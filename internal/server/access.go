package server

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

// accessVerifier checks the signed token Cloudflare Access adds to every
// request it lets through (header Cf-Access-Jwt-Assertion). A request that did
// not go through Access has no valid token, so the site stays closed even if the
// tunnel is reachable some other way or a client forges the header.
type accessVerifier struct {
	team     string // "myteam" for https://myteam.cloudflareaccess.com
	aud      string // the Access application's AUD tag
	certsURL string // overridable in tests

	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	fetched time.Time
	client  *http.Client
}

func newAccessVerifier(team, aud string) *accessVerifier {
	return &accessVerifier{
		team: team, aud: aud,
		certsURL: fmt.Sprintf("https://%s.cloudflareaccess.com/cdn-cgi/access/certs", team),
		client:   &http.Client{Timeout: 8 * time.Second},
	}
}

func (a *accessVerifier) issuer() string {
	return fmt.Sprintf("https://%s.cloudflareaccess.com", a.team)
}

func (a *accessVerifier) key(kid string) (*rsa.PublicKey, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	// Refresh hourly, and at most every 30 s when an unknown key id shows up (key rotation).
	stale := time.Since(a.fetched) > time.Hour
	if k, ok := a.keys[kid]; ok && !stale {
		return k, nil
	}
	if time.Since(a.fetched) < 30*time.Second && a.keys != nil {
		if k, ok := a.keys[kid]; ok {
			return k, nil
		}
		return nil, fmt.Errorf("unknown signing key")
	}
	resp, err := a.client.Get(a.certsURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var doc struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range doc.Keys {
		if k.Kty != "RSA" {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	a.keys, a.fetched = keys, time.Now()
	if k, ok := keys[kid]; ok {
		return k, nil
	}
	return nil, fmt.Errorf("unknown signing key")
}

// verify reports whether the token is a valid, unexpired Access token for this application.
func (a *accessVerifier) verify(token string, now time.Time) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	var head struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if !decodeJSON(parts[0], &head) || head.Alg != "RS256" {
		return false
	}
	var claims struct {
		Iss string          `json:"iss"`
		Aud json.RawMessage `json:"aud"` // a string or a list of strings
		Exp int64           `json:"exp"`
		Nbf int64           `json:"nbf"`
	}
	if !decodeJSON(parts[1], &claims) {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	key, err := a.key(head.Kid)
	if err != nil {
		return false
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig) != nil {
		return false
	}
	if claims.Iss != a.issuer() || now.Unix() >= claims.Exp || (claims.Nbf != 0 && now.Unix() < claims.Nbf-60) {
		return false
	}
	var one string
	var many []string
	if json.Unmarshal(claims.Aud, &many) != nil {
		if json.Unmarshal(claims.Aud, &one) != nil {
			return false
		}
		many = []string{one}
	}
	for _, x := range many {
		if x == a.aud {
			return true
		}
	}
	return false
}

func decodeJSON(seg string, v any) bool {
	b, err := base64.RawURLEncoding.DecodeString(seg)
	return err == nil && json.Unmarshal(b, v) == nil
}
