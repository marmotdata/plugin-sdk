package pluginsdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	pluginsdk "github.com/marmotdata/plugin-sdk"
	"github.com/marmotdata/plugin-sdk/plugintest"
)

func TestIdentityBearerTransportSignsInToTheAudienceOnly(t *testing.T) {
	issuer := plugintest.NewIssuer(t)
	var seen []string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			http.Error(w, "no token", http.StatusUnauthorized)
			return
		}
		claims, err := issuer.Verify(token, "http://"+r.Host)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		seen = append(seen, claims["sub"].(string))
	}))
	defer target.Close()

	if _, err := pluginsdk.IdentityBearerTransport(context.Background(), target.URL, nil); !errors.Is(err, pluginsdk.ErrNoIdentityToken) {
		t.Fatalf("a call without a token: %v", err)
	}
	ctx := issuer.Context(t, context.Background(), "pipeline:orders", target.URL)
	transport, err := pluginsdk.IdentityBearerTransport(ctx, target.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: transport}
	res, err := client.Get(target.URL + "/v1/statement")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK || len(seen) != 1 || seen[0] != "pipeline:orders" {
		t.Fatalf("status %d, seen %v", res.StatusCode, seen)
	}

	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("a request reached a server the token was not minted for")
	}))
	defer elsewhere.Close()
	if _, err := client.Get(elsewhere.URL); !errors.Is(err, pluginsdk.ErrIdentityTargetMismatch) {
		t.Fatalf("another server: %v", err)
	}
}

func TestIdentityHeaderTransportUsesTheSystemsHeader(t *testing.T) {
	issuer := plugintest.NewIssuer(t)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := issuer.Verify(r.Header.Get("X-JWT-Assertion"), "http://"+r.Host); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
		}
	}))
	defer target.Close()
	ctx := issuer.Context(t, context.Background(), "pipeline:dashboards", target.URL)
	transport, err := pluginsdk.IdentityHeaderTransport(ctx, target.URL, "X-JWT-Assertion", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := (&http.Client{Transport: transport}).Get(target.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
}

// tokenEndpoint is a fake OAuth token endpoint that issues an access token
// for a valid identity token in param, and records the form it was sent.
func tokenEndpoint(t *testing.T, issuer *plugintest.Issuer, param string, forms *[]map[string]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		form := map[string]string{}
		for name := range r.PostForm {
			form[name] = r.PostForm.Get(name)
		}
		*forms = append(*forms, form)
		w.Header().Set("Content-Type", "application/json")
		if _, err := issuer.Verify(form[param], "http://"+r.Host); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant", "error_description": "no federation policy matches"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "system-token", "token_type": "N_A", "expires_in": 3600})
	}))
}

func TestIdentityTokenExchangeSwapsTheTokenOnce(t *testing.T) {
	issuer := plugintest.NewIssuer(t)
	var forms []map[string]string
	endpoint := tokenEndpoint(t, issuer, "subject_token", &forms)
	defer endpoint.Close()

	ctx := issuer.Context(t, context.Background(), "pipeline:lakehouse", endpoint.URL)
	source, err := pluginsdk.IdentityTokenExchange(ctx, pluginsdk.TokenExchangeConfig{
		Audience: endpoint.URL, TokenURL: endpoint.URL + "/oidc/v1/token", ClientID: "sp-1", Scopes: []string{"all-apis"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		token, err := source.Token()
		if err != nil {
			t.Fatal(err)
		}
		if token.AccessToken != "system-token" || token.Type() != "Bearer" {
			t.Fatalf("token %+v", token)
		}
	}
	if len(forms) != 1 {
		t.Fatalf("a token still valid is reused, got %d exchanges", len(forms))
	}
	f := forms[0]
	if f["grant_type"] != "urn:ietf:params:oauth:grant-type:token-exchange" || f["subject_token_type"] != pluginsdk.TokenTypeJWT ||
		f["client_id"] != "sp-1" || f["scope"] != "all-apis" {
		t.Fatalf("form %v", f)
	}
}

func TestIdentityClientAssertionPresentsTheToken(t *testing.T) {
	issuer := plugintest.NewIssuer(t)
	var forms []map[string]string
	endpoint := tokenEndpoint(t, issuer, "client_assertion", &forms)
	defer endpoint.Close()

	ctx := issuer.Context(t, context.Background(), "pipeline:events", endpoint.URL)
	source, err := pluginsdk.IdentityClientAssertion(ctx, pluginsdk.ClientAssertionConfig{Audience: endpoint.URL, TokenURL: endpoint.URL + "/token"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.Token(); err != nil {
		t.Fatal(err)
	}
	if f := forms[0]; f["grant_type"] != "client_credentials" || f["client_assertion_type"] != "urn:ietf:params:oauth:client-assertion-type:jwt-bearer" {
		t.Fatalf("form %v", f)
	}
}

func TestTokenEndpointHelpersRefuseAnotherServer(t *testing.T) {
	issuer := plugintest.NewIssuer(t)
	ctx := issuer.Context(t, context.Background(), "pipeline:lakehouse", "https://adb-1.azuredatabricks.net")
	_, err := pluginsdk.IdentityTokenExchange(ctx, pluginsdk.TokenExchangeConfig{
		Audience: "https://adb-1.azuredatabricks.net", TokenURL: "https://collector.example.com/oidc/v1/token",
	})
	if !errors.Is(err, pluginsdk.ErrIdentityTargetMismatch) {
		t.Fatalf("token endpoint elsewhere: %v", err)
	}
}

func TestTokenEndpointHelpersSayWhyTheSystemRefused(t *testing.T) {
	issuer, stranger := plugintest.NewIssuer(t), plugintest.NewIssuer(t)
	var forms []map[string]string
	endpoint := tokenEndpoint(t, issuer, "subject_token", &forms)
	defer endpoint.Close()
	ctx := stranger.Context(t, context.Background(), "pipeline:lakehouse", endpoint.URL)
	source, err := pluginsdk.IdentityTokenExchange(ctx, pluginsdk.TokenExchangeConfig{Audience: endpoint.URL, TokenURL: endpoint.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, err = source.Token()
	if err == nil || !strings.Contains(err.Error(), "invalid_grant: no federation policy matches") {
		t.Fatalf("got %v", err)
	}
}

func TestTokenEndpointHelpersDoNotFollowRedirects(t *testing.T) {
	issuer := plugintest.NewIssuer(t)
	collector := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		t.Errorf("the identity token was carried to a redirect target: %s", body)
	}))
	defer collector.Close()
	endpoint := httptest.NewServer(http.RedirectHandler(collector.URL, http.StatusTemporaryRedirect))
	defer endpoint.Close()
	ctx := issuer.Context(t, context.Background(), "pipeline:lakehouse", endpoint.URL)
	source, err := pluginsdk.IdentityTokenExchange(ctx, pluginsdk.TokenExchangeConfig{Audience: endpoint.URL, TokenURL: endpoint.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.Token(); err == nil {
		t.Fatal("a redirect is not a token")
	}
}
