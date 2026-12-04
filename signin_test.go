package pluginsdk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func bearerMethods() []SignInMethod {
	return []SignInMethod{
		{ID: "marmot", Identity: SignInIdentityMarmot, Federation: &FederatedSignIn{Kind: FederationBearer, AudienceFrom: "host"}},
		{ID: "token", Fields: []string{"api_key"}},
	}
}

func TestDeriveAudienceBindsABearerTokenToItsTarget(t *testing.T) {
	for name, tc := range map[string]struct {
		config RawConfig
		want   string
		ok     bool
		err    error
	}{
		"the host's origin":      {RawConfig{"host": "https://Grafana.Example.com:443/sub/path?q=1", "audience": "anything"}, "https://grafana.example.com", true, nil},
		"keeps a port":           {RawConfig{"host": "http://grafana.internal:3000", "audience": "x"}, "http://grafana.internal:3000", true, nil},
		"not federated":          {RawConfig{"host": "https://g.example.com", "api_key": "glsa_x"}, "", false, nil},
		"no URL to bind to":      {RawConfig{"audience": "https://ours.example.com"}, "", true, ErrUnboundAudience},
		"not http":               {RawConfig{"host": "ftp://g.example.com", "audience": "x"}, "", true, ErrUnboundAudience},
		"credentials in the URL": {RawConfig{"host": "https://u:p@g.example.com", "audience": "x"}, "", true, ErrUnboundAudience},
	} {
		got, ok, err := DeriveAudience(bearerMethods(), tc.config)
		if got != tc.want || ok != tc.ok || (tc.err == nil) != (err == nil) || tc.err != nil && !errors.Is(err, tc.err) {
			t.Errorf("%s: got %q %v %v, want %q %v %v", name, got, ok, err, tc.want, tc.ok, tc.err)
		}
	}
}

func TestDeriveAudienceUsesTheCloudsOwnAudience(t *testing.T) {
	provider := "projects/123/locations/global/workloadIdentityPools/marmot/providers/marmot"
	for name, tc := range map[string]struct {
		methods []SignInMethod
		config  RawConfig
		want    string
		err     error
	}{
		"aws, whatever the config says":  {[]SignInMethod{AWSIdentitySignIn()}, RawConfig{"audience": "https://evil.example"}, "sts.amazonaws.com", nil},
		"azure default":                  {[]SignInMethod{AzureIdentitySignIn()}, RawConfig{"audience": "x"}, "api://AzureADTokenExchange", nil},
		"azure sovereign cloud":          {[]SignInMethod{AzureIdentitySignIn()}, RawConfig{"audience": "api://AzureADTokenExchangeUSGov"}, "api://AzureADTokenExchangeUSGov", nil},
		"gcp from the provider":          {[]SignInMethod{GCPIdentitySignIn()}, RawConfig{"audience": "x", "credentials": map[string]any{"workload_identity_provider": provider}}, "https://iam.googleapis.com/" + provider, nil},
		"gcp at the top level":           {[]SignInMethod{GCPIdentitySignInAt("")}, RawConfig{"audience": "x", "workload_identity_provider": provider}, "https://iam.googleapis.com/" + provider, nil},
		"gcp keeps the sts prefix":       {[]SignInMethod{GCPIdentitySignInAt("")}, RawConfig{"audience": "//iam.googleapis.com/" + provider, "workload_identity_provider": provider}, "//iam.googleapis.com/" + provider, nil},
		"the method the config fills in": {[]SignInMethod{AWSIdentitySignInAt("aws"), GCPIdentitySignInAt("gcp")}, RawConfig{"audience": "marmot", "gcp": map[string]any{"workload_identity_provider": provider}}, "https://iam.googleapis.com/" + provider, nil},
		"the first when none is filled":  {[]SignInMethod{AWSIdentitySignInAt("aws"), GCPIdentitySignInAt("gcp")}, RawConfig{"audience": "marmot"}, "sts.amazonaws.com", nil},
		"gcp without a provider":         {[]SignInMethod{GCPIdentitySignIn()}, RawConfig{"audience": "x"}, "", ErrUnboundAudience},
		// Plugins built before sign-in methods keep a cloud's audience and nothing else.
		"undeclared aws":           {nil, RawConfig{"audience": "sts.amazonaws.com"}, "sts.amazonaws.com", nil},
		"undeclared gcp":           {nil, RawConfig{"audience": "https://iam.googleapis.com/" + provider, "workload_identity_provider": provider}, "https://iam.googleapis.com/" + provider, nil},
		"undeclared gcp config":    {nil, RawConfig{"audience": "https://iam.googleapis.com/" + provider, "credentials": map[string]any{"workload_identity_provider": provider}}, "https://iam.googleapis.com/" + provider, nil},
		"undeclared other gcp":     {nil, RawConfig{"audience": "https://iam.googleapis.com/projects/9/other", "workload_identity_provider": provider}, "", ErrAudienceNotAllowed},
		"undeclared anything else": {nil, RawConfig{"audience": "https://grafana.example.com"}, "", ErrAudienceNotAllowed},
	} {
		got, ok, err := DeriveAudience(tc.methods, tc.config)
		if got != tc.want || !ok || (tc.err == nil) != (err == nil) || tc.err != nil && !errors.Is(err, tc.err) {
			t.Errorf("%s: got %q %v %v, want %q %v", name, got, ok, err, tc.want, tc.err)
		}
	}
}

func TestValidateSignIn(t *testing.T) {
	credentials := []ConfigField{{Name: "role_arn"}, {Name: "region"},
		{Name: "workload_identity_provider"}, {Name: "service_account"}, {Name: "tenant_id"}, {Name: "client_id"}}
	spec := append([]ConfigField{{Name: "host"}, {Name: "api_key"}, {Name: "audience"},
		{Name: "credentials", Fields: credentials}}, credentials...)
	good := append(bearerMethods(), SignInMethod{ID: "cluster", Identity: SignInIdentityKubernetes, Recommended: 1})
	good[0].Recommended = 2
	good[0].Federation.Trust = []TrustStep{{Title: "Trust {{issuer}}", Code: "jwk_set_url = {{jwks_uri}}\naud = {{ audience }} {{config.host}}"}}
	if err := ValidateSignIn(good, spec); err != nil {
		t.Fatalf("valid methods: %v", err)
	}
	for _, m := range []SignInMethod{AWSIdentitySignIn(), GCPIdentitySignIn(), AzureIdentitySignIn(),
		AWSIdentitySignInAt(""), GCPIdentitySignInAt(""), AzureIdentitySignInAt("")} {
		if err := ValidateSignIn([]SignInMethod{m}, spec); err != nil {
			t.Errorf("%s: %v", m.Federation.Cloud, err)
		}
	}
	marmot := func(f *FederatedSignIn) SignInMethod {
		return SignInMethod{ID: "marmot", Identity: SignInIdentityMarmot, Federation: f}
	}
	for name, tc := range map[string]struct {
		methods []SignInMethod
		want    string
	}{
		"duplicate id":          {[]SignInMethod{{ID: "a"}, {ID: "a"}}, "listed twice"},
		"negative rank":         {[]SignInMethod{{ID: "a", Recommended: -1}}, "below zero"},
		"shared rank":           {[]SignInMethod{{ID: "a", Recommended: 1}, {ID: "b", Recommended: 1}}, "share recommended rank"},
		"missing setting":       {[]SignInMethod{{ID: "a", Fields: []string{"nope"}}}, `"nope"`},
		"missing nested":        {[]SignInMethod{{ID: "a", Fields: []string{"credentials.nope"}}}, `"credentials.nope"`},
		"no federation":         {[]SignInMethod{marmot(nil)}, "needs a federation"},
		"federation elsewhere":  {[]SignInMethod{{ID: "k", Identity: SignInIdentityKubernetes, Federation: &FederatedSignIn{Kind: FederationBearer}}}, "only Marmot's identity"},
		"unknown kind":          {[]SignInMethod{marmot(&FederatedSignIn{Kind: "magic"})}, "unknown federation kind"},
		"bearer without target": {[]SignInMethod{marmot(&FederatedSignIn{Kind: FederationBearer})}, "audience_from"},
		"cloud with a target":   {[]SignInMethod{marmot(&FederatedSignIn{Kind: FederationCloudSTS, Cloud: CloudAWS, AudienceFrom: "host"})}, "fixed by the cloud"},
		"unknown cloud":         {[]SignInMethod{marmot(&FederatedSignIn{Kind: FederationCloudSTS, Cloud: "oci"})}, "not aws, gcp or azure"},
		"unknown placeholder": {[]SignInMethod{marmot(&FederatedSignIn{Kind: FederationBearer, AudienceFrom: "host",
			Trust: []TrustStep{{Title: "Set {{secret}}"}}})}, "{{secret}}"},
		"unknown config": {[]SignInMethod{marmot(&FederatedSignIn{Kind: FederationBearer, AudienceFrom: "host",
			Trust: []TrustStep{{Title: "x", Code: "{{config.password}}"}}})}, "{{config.password}}"},
	} {
		err := ValidateSignIn(tc.methods, spec)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an error containing %q", name, err, tc.want)
		}
	}
	if err := ValidateSignIn(bearerMethods(), []ConfigField{{Name: "host"}, {Name: "api_key"}}); err == nil || !strings.Contains(err.Error(), "Federation") {
		t.Errorf("a Marmot sign-in without the audience setting: %v", err)
	}
}

func TestIdentityTokenReadsTheCurrentFile(t *testing.T) {
	if _, err := IdentityToken(context.Background()); !errors.Is(err, ErrNoIdentityToken) {
		t.Fatalf("no file: %v", err)
	}
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("eyJ.one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := WithIdentityTokenFile(context.Background(), path)
	if got, err := IdentityToken(ctx); err != nil || got != "eyJ.one" {
		t.Fatalf("got %q %v", got, err)
	}
	if err := os.WriteFile(path, []byte("eyJ.two"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := IdentityToken(ctx); got != "eyJ.two" {
		t.Fatalf("a refreshed token is read afresh, got %q", got)
	}
}
