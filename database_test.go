package pluginsdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"

	pluginsdk "github.com/marmotdata/plugin-sdk"
	"github.com/marmotdata/plugin-sdk/plugintest"
)

const (
	dbRoleARN  = "arn:aws:iam::123456789012:role/marmot-rds"
	dbProvider = "projects/123456789012/locations/global/workloadIdentityPools/marmot/providers/marmot"
	dbAccount  = "marmot-reader@warehouse.iam.gserviceaccount.com"
	dbTenant   = "11111111-2222-3333-4444-555555555555"
	dbClient   = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
)

func TestFederateDatabaseTakesOneCloud(t *testing.T) {
	aws := &pluginsdk.AWSDatabaseIdentity{RoleARN: dbRoleARN, Region: "eu-west-2"}
	gcp := &pluginsdk.GCPDatabaseIdentity{WorkloadIdentityProvider: dbProvider, ServiceAccount: dbAccount}
	azure := &pluginsdk.AzureDatabaseIdentity{TenantID: dbTenant, ClientID: dbClient}
	var none *pluginsdk.AWSDatabaseIdentity

	for name, tc := range map[string]struct {
		ids  []pluginsdk.DatabaseIdentity
		want string
	}{
		"aws":   {[]pluginsdk.DatabaseIdentity{aws, (*pluginsdk.GCPDatabaseIdentity)(nil)}, "sts.amazonaws.com"},
		"gcp":   {[]pluginsdk.DatabaseIdentity{none, gcp}, "https://iam.googleapis.com/" + dbProvider},
		"azure": {[]pluginsdk.DatabaseIdentity{azure}, "api://AzureADTokenExchange"},
	} {
		raw := pluginsdk.RawConfig{"audience": "marmot"}
		if err := pluginsdk.FederateDatabase(raw, tc.ids...); err != nil || pluginsdk.Audience(raw) != tc.want {
			t.Errorf("%s: audience %q, %v", name, pluginsdk.Audience(raw), err)
		}
	}

	raw := pluginsdk.RawConfig{"password": "x"}
	if err := pluginsdk.FederateDatabase(raw, none); err != nil || pluginsdk.Federated(raw) {
		t.Errorf("a password config: %v %v", raw, err)
	}
	if err := pluginsdk.FederateDatabase(pluginsdk.RawConfig{}, aws, gcp); err == nil {
		t.Error("two clouds at once")
	}
	if err := pluginsdk.FederateDatabase(pluginsdk.RawConfig{"audience": "marmot"}, none); err == nil {
		t.Error("an audience with no cloud")
	}
	err := pluginsdk.FederateDatabase(pluginsdk.RawConfig{}, &pluginsdk.GCPDatabaseIdentity{WorkloadIdentityProvider: dbProvider})
	var errs pluginsdk.ValidationErrors
	if !errors.As(err, &errs) || errs.Errors[0].Field != "gcp.service_account" {
		t.Errorf("cloud sql without a service account: %v", err)
	}
	err = pluginsdk.FederateDatabase(pluginsdk.RawConfig{}, &pluginsdk.AWSDatabaseIdentity{RoleARN: dbRoleARN})
	if !errors.As(err, &errs) || errs.Errors[0].Field != "aws.region" {
		t.Errorf("rds without a region: %v", err)
	}
}

func TestDatabaseSignInMethodsAreValid(t *testing.T) {
	spec := pluginsdk.GenerateConfigSpec(struct {
		pluginsdk.Federation `json:",inline"`
		User                 string                           `json:"user"`
		Password             string                           `json:"password"`
		AWS                  *pluginsdk.AWSDatabaseIdentity   `json:"aws,omitempty"`
		GCP                  *pluginsdk.GCPDatabaseIdentity   `json:"gcp,omitempty"`
		Azure                *pluginsdk.AzureDatabaseIdentity `json:"azure,omitempty"`
	}{})
	methods := []pluginsdk.SignInMethod{pluginsdk.AWSDatabaseSignIn(), pluginsdk.GCPDatabaseSignIn(), pluginsdk.AzureDatabaseSignIn(),
		{ID: "password", Fields: []string{"password"}}}
	if err := pluginsdk.ValidateSignIn(methods, spec); err != nil {
		t.Fatal(err)
	}
	config := pluginsdk.RawConfig{"audience": "marmot", "azure": map[string]any{"tenant_id": dbTenant, "client_id": dbClient}}
	if got, _, err := pluginsdk.DeriveAudience(methods, config); err != nil || got != "api://AzureADTokenExchange" {
		t.Fatalf("the filled-in method decides: %q %v", got, err)
	}
}

func TestDatabasePasswordIsAnRDSTokenSignedWithTheRolesCredentials(t *testing.T) {
	issuer := plugintest.NewIssuer(t)
	sts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("Action") != "AssumeRoleWithWebIdentity" || r.Form.Get("RoleArn") != dbRoleARN {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		if _, err := issuer.Verify(r.Form.Get("WebIdentityToken"), "sts.amazonaws.com"); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/xml")
		_, _ = fmt.Fprint(w, `<AssumeRoleWithWebIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/">
<AssumeRoleWithWebIdentityResult><Credentials>
<AccessKeyId>ASIAMARMOTTEST</AccessKeyId><SecretAccessKey>secret</SecretAccessKey>
<SessionToken>session</SessionToken><Expiration>2099-01-01T00:00:00Z</Expiration>
</Credentials></AssumeRoleWithWebIdentityResult></AssumeRoleWithWebIdentityResponse>`)
	}))
	defer sts.Close()
	t.Setenv("AWS_ENDPOINT_URL_STS", sts.URL)
	t.Setenv("AWS_CONFIG_FILE", "/nonexistent")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", "/nonexistent")

	ctx := issuer.Context(t, context.Background(), "pipeline:orders", "sts.amazonaws.com")
	aws := &pluginsdk.AWSDatabaseIdentity{RoleARN: dbRoleARN, Region: "eu-west-2"}
	password, ok, err := pluginsdk.DatabasePassword(ctx, "orders.abc.eu-west-2.rds.amazonaws.com:5432", "marmot_reader", "", aws)
	if err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
	token, err := url.Parse("https://" + password)
	if err != nil {
		t.Fatal(err)
	}
	q := token.Query()
	if token.Host != "orders.abc.eu-west-2.rds.amazonaws.com:5432" || q.Get("Action") != "connect" || q.Get("DBUser") != "marmot_reader" ||
		!strings.HasPrefix(q.Get("X-Amz-Credential"), "ASIAMARMOTTEST/") || !strings.Contains(q.Get("X-Amz-Credential"), "/eu-west-2/rds-db/") {
		t.Fatalf("token %s", password)
	}
}

func TestDatabasePasswordIsACloudSQLTokenOfTheServiceAccount(t *testing.T) {
	issuer := plugintest.NewIssuer(t)
	google := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/token":
			_ = r.ParseForm()
			if _, err := issuer.Verify(r.Form.Get("subject_token"), "https://iam.googleapis.com/"+dbProvider); err != nil {
				http.Error(w, err.Error(), http.StatusForbidden)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "federated", "token_type": "Bearer", "expires_in": 3600})
		case strings.Contains(r.URL.Path, dbAccount+":generateAccessToken"):
			var body struct {
				Scope []string `json:"scope"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if r.Header.Get("Authorization") != "Bearer federated" || len(body.Scope) != 1 || body.Scope[0] != pluginsdk.GCPCloudSQLLoginScope {
				http.Error(w, "unexpected impersonation", http.StatusForbidden)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": "cloudsql-login", "expireTime": "2099-01-01T00:00:00Z"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer google.Close()
	stsURL, impersonation := *pluginsdk.GCPSTSTokenURL, *pluginsdk.GCPImpersonationURLFmt
	*pluginsdk.GCPSTSTokenURL = google.URL + "/v1/token"
	*pluginsdk.GCPImpersonationURLFmt = google.URL + "/v1/projects/-/serviceAccounts/%s:generateAccessToken"
	defer func() { *pluginsdk.GCPSTSTokenURL, *pluginsdk.GCPImpersonationURLFmt = stsURL, impersonation }()

	// The exchange asks for the provider's own audience.
	ctx := issuer.Context(t, context.Background(), "pipeline:orders", "https://iam.googleapis.com/"+dbProvider)
	gcp := &pluginsdk.GCPDatabaseIdentity{WorkloadIdentityProvider: dbProvider, ServiceAccount: dbAccount}
	password, ok, err := pluginsdk.DatabasePassword(ctx, "", "marmot-reader@warehouse.iam", "", (*pluginsdk.AWSDatabaseIdentity)(nil), gcp)
	if err != nil || !ok || password != "cloudsql-login" {
		t.Fatalf("%q %v %v", password, ok, err)
	}
}

func TestDatabasePasswordIsAnEntraToken(t *testing.T) {
	issuer := plugintest.NewIssuer(t)
	var entra *httptest.Server
	entra = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		base := entra.URL + "/" + dbTenant
		switch r.URL.Path {
		case "/" + dbTenant + "/v2.0/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token_endpoint": base + "/oauth2/v2.0/token", "authorization_endpoint": base + "/oauth2/v2.0/authorize",
				"issuer": base + "/v2.0",
			})
		case "/" + dbTenant + "/oauth2/v2.0/token":
			_ = r.ParseForm()
			if _, err := issuer.Verify(r.Form.Get("client_assertion"), "api://AzureADTokenExchange"); err != nil || r.Form.Get("client_id") != dbClient ||
				!strings.HasPrefix(r.Form.Get("scope"), pluginsdk.AzureOSSRDBMSScope+" ") {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_client", "error_description": fmt.Sprint(err, r.Form)})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "entra-db", "token_type": "Bearer", "expires_in": 3600})
		default:
			http.NotFound(w, r)
		}
	}))
	defer entra.Close()
	before := *pluginsdk.AzureClientOptions
	*pluginsdk.AzureClientOptions = azcore.ClientOptions{
		Cloud:     cloud.Configuration{ActiveDirectoryAuthorityHost: entra.URL + "/"},
		Transport: entra.Client(),
	}
	defer func() { *pluginsdk.AzureClientOptions = before }()

	ctx := issuer.Context(t, context.Background(), "pipeline:orders", "api://AzureADTokenExchange")
	azure := &pluginsdk.AzureDatabaseIdentity{TenantID: dbTenant, ClientID: dbClient}
	password, ok, err := pluginsdk.DatabasePassword(ctx, "", "marmot-reader", pluginsdk.AzureOSSRDBMSScope, azure)
	if err != nil || !ok || password != "entra-db" {
		t.Fatalf("%q %v %v", password, ok, err)
	}
}

func TestDatabasePasswordWithoutAnIdentityIsThePluginsOwn(t *testing.T) {
	_, ok, err := pluginsdk.DatabasePassword(context.Background(), "h:5432", "u", "", (*pluginsdk.AWSDatabaseIdentity)(nil))
	if ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
}
