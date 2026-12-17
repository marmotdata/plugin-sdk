package plugintest

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	pluginsdk "github.com/marmotdata/plugin-sdk"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Issuer is a stand-in for a Marmot server's workload identity issuer, for
// testing a plugin that signs in with Marmot's identity. It serves the
// discovery document and key set a system fetches to trust Marmot, and
// mints tokens shaped as Marmot's are, so a test can run a plugin against
// a fake relying party (an httptest server that calls Verify) without a
// Marmot server or a cloud.
//
//	issuer := plugintest.NewIssuer(t)
//	ctx := issuer.Context(t, context.Background(), "pipeline:orders", target.URL)
//	// the plugin's code reads pluginsdk.IdentityToken(ctx), or the SDK's
//	// helpers do; the fake target checks issuer.Verify(token, target.URL)
//
// A plugin binary under test gets tokens the way the host gives them:
// pass pluginsdk.WithIdentityMinter(ctx, issuer.Minter("pipeline:orders"))
// to Binary.Discover with a config that signs in with Marmot's identity.
type Issuer struct {
	// URL is the issuer, as tokens name it in iss.
	URL string

	key    *rsa.PrivateKey
	keyID  string
	minted atomic.Int64
}

// TokenTTL is how long the tokens Issuer mints are valid, as Marmot's are.
const TokenTTL = 5 * time.Minute

// NewIssuer starts a fake issuer on a local test server, closed when the
// test ends.
func NewIssuer(t testing.TB) *Issuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generating the issuer's key: %v", err)
	}
	sum := sha256.Sum256(key.N.Bytes())
	issuer := &Issuer{key: key, keyID: base64.RawURLEncoding.EncodeToString(sum[:8])}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"issuer": issuer.URL, "jwks_uri": issuer.JWKSURL(),
			"response_types_supported":              []string{"id_token"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("GET /.well-known/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, issuer.JWKS())
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	issuer.URL = server.URL
	return issuer
}

// JWKSURL is where the issuer publishes its public keys.
func (i *Issuer) JWKSURL() string {
	return i.URL + "/.well-known/jwks.json"
}

// JWKS returns the issuer's public key set, for a relying party configured
// with static keys rather than a URL.
func (i *Issuer) JWKS() map[string]any {
	return map[string]any{"keys": []map[string]any{{
		"kty": "RSA", "use": "sig", "alg": "RS256", "kid": i.keyID,
		"n": base64.RawURLEncoding.EncodeToString(i.key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(i.key.E)).Bytes()),
	}}}
}

// Minted reports how many tokens the issuer has minted.
func (i *Issuer) Minted() int {
	return int(i.minted.Load())
}

// Mint returns a token for subject and audience with the claims a Marmot
// pipeline token carries; extra claims are added or replace them.
func (i *Issuer) Mint(subject, audience string, extra map[string]any) string {
	now := time.Now()
	claims := map[string]any{
		"iss": i.URL, "sub": subject, "aud": audience,
		"iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(TokenTTL).Unix(),
		"jti":            fmt.Sprintf("test-%d", i.minted.Add(1)),
		"marmot.io/kind": "pipeline",
	}
	if kind, name, ok := strings.Cut(subject, ":"); ok && kind == "pipeline" {
		claims["marmot.io/pipeline"] = name
	}
	for name, value := range extra {
		claims[name] = value
	}
	header := map[string]any{"alg": "RS256", "typ": "JWT", "kid": i.keyID}
	signing := encodeSegment(header) + "." + encodeSegment(claims)
	digest := sha256.Sum256([]byte(signing))
	signature, err := rsa.SignPKCS1v15(rand.Reader, i.key, crypto.SHA256, digest[:])
	if err != nil {
		panic(fmt.Sprintf("signing a test token: %v", err))
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(signature)
}

// Minter returns a minter for subject, as the host installs for a call.
func (i *Issuer) Minter(subject string) pluginsdk.IdentityMinter {
	return func(_ context.Context, audience string) (string, error) {
		return i.Mint(subject, audience, nil), nil
	}
}

// Handler returns the identity handler of a host that runs the plugin without network access of its own (pluginsdk.OpenOptions.IdentityHandler). Like a real host it mints for subject and for the one audience it derived for the call, and refuses a request for any other.
func (i *Issuer) Handler(subject, audience string) pluginsdk.IdentityHandler {
	return func(_ context.Context, asked string) (string, error) {
		if asked != audience {
			return "", status.Errorf(codes.PermissionDenied, "refused to mint an identity token for %q: this call signs in to %q", asked, audience)
		}
		return i.Mint(subject, audience, nil), nil
	}
}

// Context returns ctx carrying a token file holding a token for subject and
// audience, as the context of a plugin call the host minted for does. The
// file is removed when the test ends.
func (i *Issuer) Context(t testing.TB, ctx context.Context, subject, audience string) context.Context {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(i.Mint(subject, audience, nil)), 0o600); err != nil {
		t.Fatalf("writing the identity token: %v", err)
	}
	return pluginsdk.WithIdentityTokenFile(ctx, path)
}

// Errors Verify returns.
var (
	ErrTokenMalformed = errors.New("the token is not a signed JWT")
	ErrTokenSignature = errors.New("the token is not signed by this issuer")
	ErrTokenClaims    = errors.New("the token's claims are not acceptable")
)

// Verify checks token as a relying party that trusts this issuer would:
// the signature against the issuer's key, the issuer, the audience and the
// lifetime. It returns the token's claims.
func (i *Issuer) Verify(token, audience string) (map[string]any, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, ErrTokenMalformed
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := decodeSegment(parts[0], &header); err != nil {
		return nil, err
	}
	if header.Alg != "RS256" || header.Kid != i.keyID {
		return nil, ErrTokenSignature
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, ErrTokenMalformed
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&i.key.PublicKey, crypto.SHA256, digest[:], signature); err != nil {
		return nil, ErrTokenSignature
	}
	var claims map[string]any
	if err := decodeSegment(parts[1], &claims); err != nil {
		return nil, err
	}
	now := float64(time.Now().Unix())
	switch {
	case claims["iss"] != i.URL:
		return nil, fmt.Errorf("%w: iss is %v", ErrTokenClaims, claims["iss"])
	case claims["aud"] != audience:
		return nil, fmt.Errorf("%w: aud is %v, not %s", ErrTokenClaims, claims["aud"], audience)
	case number(claims["exp"]) <= now, number(claims["nbf"]) > now:
		return nil, fmt.Errorf("%w: the token is not valid now", ErrTokenClaims)
	}
	return claims, nil
}

func number(value any) float64 {
	n, _ := value.(float64)
	return n
}

func encodeSegment(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(fmt.Sprintf("encoding a test token: %v", err))
	}
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodeSegment(segment string, into any) error {
	data, err := base64.RawURLEncoding.DecodeString(segment)
	if err != nil || json.Unmarshal(data, into) != nil {
		return ErrTokenMalformed
	}
	return nil
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
