package plugintest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	pluginsdk "github.com/marmotdata/plugin-sdk"
)

func TestIssuerPublishesWhatARelyingPartyFetches(t *testing.T) {
	issuer := NewIssuer(t)
	res, err := http.Get(issuer.URL + "/.well-known/openid-configuration")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var discovery struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	if err := json.NewDecoder(res.Body).Decode(&discovery); err != nil {
		t.Fatal(err)
	}
	if discovery.Issuer != issuer.URL || discovery.JWKSURI != issuer.JWKSURL() {
		t.Fatalf("discovery %+v", discovery)
	}
	keys, err := http.Get(discovery.JWKSURI)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = keys.Body.Close() }()
	var set struct {
		Keys []map[string]string `json:"keys"`
	}
	if err := json.NewDecoder(keys.Body).Decode(&set); err != nil || len(set.Keys) != 1 || set.Keys[0]["kty"] != "RSA" {
		t.Fatalf("key set %+v %v", set, err)
	}
}

func TestIssuerVerifiesOnlyItsOwnTokensForTheAudience(t *testing.T) {
	issuer, other := NewIssuer(t), NewIssuer(t)
	token := issuer.Mint("pipeline:orders", "https://grafana.example.com", map[string]any{"marmot.io/operation": "discover"})
	claims, err := issuer.Verify(token, "https://grafana.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if claims["sub"] != "pipeline:orders" || claims["marmot.io/pipeline"] != "orders" || claims["marmot.io/operation"] != "discover" {
		t.Fatalf("claims %v", claims)
	}
	if _, err := issuer.Verify(token, "https://elsewhere.example.com"); !errors.Is(err, ErrTokenClaims) {
		t.Fatalf("another audience: %v", err)
	}
	if _, err := other.Verify(token, "https://grafana.example.com"); !errors.Is(err, ErrTokenSignature) {
		t.Fatalf("another issuer: %v", err)
	}
	if _, err := issuer.Verify(token[:len(token)-4]+"AAAA", "https://grafana.example.com"); !errors.Is(err, ErrTokenSignature) {
		t.Fatalf("a changed signature: %v", err)
	}
	expired := issuer.Mint("pipeline:orders", "a", map[string]any{"exp": 1})
	if _, err := issuer.Verify(expired, "a"); !errors.Is(err, ErrTokenClaims) {
		t.Fatalf("expired: %v", err)
	}
}

func TestIssuerContextCarriesATokenTheSDKReads(t *testing.T) {
	issuer := NewIssuer(t)
	ctx := issuer.Context(t, context.Background(), "pipeline:orders", "https://trino.example.com")
	token, err := pluginsdk.IdentityToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := issuer.Verify(token, "https://trino.example.com"); err != nil {
		t.Fatal(err)
	}
	minted, err := issuer.Minter("pipeline:orders")(ctx, "sts.amazonaws.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := issuer.Verify(minted, "sts.amazonaws.com"); err != nil || issuer.Minted() != 2 {
		t.Fatalf("minter: %v, minted %d", err, issuer.Minted())
	}
}
