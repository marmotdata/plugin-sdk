package pluginsdk

import (
	"fmt"
	"net/url"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2/google"
)

func hostOf(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	require.NotEmpty(t, u.Hostname(), raw)
	return u.Hostname()
}

// The hosts the Google Cloud helper asks for tokens are read from the helper itself and from the Google library, so a sign-in that stops covering one of them fails here.
func googleHelperHosts(t *testing.T) []string {
	t.Helper()
	key, err := google.JWTConfigFromJSON([]byte(`{"type":"service_account","client_email":"reader@warehouse.iam.gserviceaccount.com","private_key":"k","private_key_id":"1"}`))
	require.NoError(t, err)
	return []string{hostOf(t, gcpSTSTokenURL), hostOf(t, fmt.Sprintf(gcpImpersonationURLFmt, "reader@warehouse.iam.gserviceaccount.com")), hostOf(t, key.TokenURL)}
}

func entraAuthorityHosts(t *testing.T) []string {
	t.Helper()
	return []string{hostOf(t, cloud.AzurePublic.ActiveDirectoryAuthorityHost), hostOf(t, cloud.AzureGovernment.ActiveDirectoryAuthorityHost), hostOf(t, cloud.AzureChina.ActiveDirectoryAuthorityHost)}
}

func TestGoogleCloudSignInAllowsTheTokenEndpointsAndNothingElse(t *testing.T) {
	with := Permissions{SignIn: []HostSignIn{{Type: HostSignInGoogleCloud}}}
	require.NoError(t, with.Validate())
	for _, host := range googleHelperHosts(t) {
		assert.True(t, with.Allows(nil, host, 443), host)
		assert.True(t, with.Allows(nil, "STS.googleapis.com.", 443))
		assert.True(t, with.AllowsName(nil, host), host)
		assert.False(t, with.Allows(nil, host, 80), "%s on another port", host)
		assert.False(t, Permissions{}.Allows(nil, host, 443), "%s without the sign-in", host)
		for _, other := range []string{HostSignInAWS, HostSignInEntraID, HostSignInGitHub} {
			assert.False(t, Permissions{SignIn: []HostSignIn{{Type: other}}}.Allows(nil, host, 443), "%s with the %s sign-in", host, other)
		}
	}
	for _, host := range []string{"storage.googleapis.com", "bigquery.googleapis.com", "googleapis.com", "sts.googleapis.com.attacker.net", "attacker-sts.googleapis.com", "eu.sts.googleapis.com", "metadata.google.internal", "169.254.169.254", "accounts.google.com", "login.microsoftonline.com", "sts.amazonaws.com"} {
		assert.False(t, with.Allows(nil, host, 443), host)
		assert.False(t, with.AllowsName(nil, host), host)
	}
}

func TestEntraIDSignInAllowsTheSignInEndpointsAndNothingElse(t *testing.T) {
	with := Permissions{SignIn: []HostSignIn{{Type: HostSignInEntraID}}}
	require.NoError(t, with.Validate())
	for _, host := range entraAuthorityHosts(t) {
		assert.True(t, with.Allows(nil, host, 443), host)
		assert.True(t, with.AllowsName(nil, host), host)
		assert.False(t, with.Allows(nil, host, 8443), "%s on another port", host)
		assert.False(t, Permissions{}.Allows(nil, host, 443), "%s without the sign-in", host)
		for _, other := range []string{HostSignInAWS, HostSignInGoogleCloud, HostSignInGitHub} {
			assert.False(t, Permissions{SignIn: []HostSignIn{{Type: other}}}.Allows(nil, host, 443), "%s with the %s sign-in", host, other)
		}
	}
	for _, host := range []string{"management.azure.com", "graph.microsoft.com", "warehouse.blob.core.windows.net", "microsoftonline.com", "login.microsoftonline.com.attacker.net", "attacker-login.microsoftonline.com", "eu.login.microsoftonline.com", "169.254.169.254", "sts.googleapis.com"} {
		assert.False(t, with.Allows(nil, host, 443), host)
		assert.False(t, with.AllowsName(nil, host), host)
	}
}

func TestCloudSignInsInAManifest(t *testing.T) {
	m, err := ParseManifest([]byte(manifestWith("  sign_in:\n    - type: gcp\n    - type: azure\n    - type: aws\n  capabilities: [workload_identity]\n")))
	require.NoError(t, err)
	assert.Equal(t, []HostSignIn{{Type: HostSignInGoogleCloud}, {Type: HostSignInEntraID}, {Type: HostSignInAWS}}, m.Permissions.SignIn)
	assert.Equal(t, "type: gcp", m.Permissions.SignIn[0].String())
	assert.Equal(t, "type: azure", m.Permissions.SignIn[1].String())
	assert.True(t, m.Permissions.HasSignIn(HostSignInGoogleCloud))

	refused := map[string]struct{ manifest, want string }{
		"gcp with a URL":     {manifestWith("  sign_in:\n    - type: gcp\n      token_url: https://sts.googleapis.com/v1/token\n"), "the gcp sign-in takes no other settings"},
		"azure with a field": {manifestWith("  sign_in:\n    - type: azure\n      token_field: token\n"), "the azure sign-in takes no other settings"},
		"azure with scopes":  {manifestWith("  sign_in:\n    - type: azure\n      scopes: [read]\n"), "takes no other settings"},
		"gcp twice":          {manifestWith("  sign_in:\n    - type: gcp\n    - type: gcp\n"), "the gcp sign-in is listed twice"},
		"azure twice":        {manifestWith("  sign_in:\n    - type: azure\n    - type: aws\n    - type: azure\n"), "the azure sign-in is listed twice"},
		"unknown type":       {manifestWith("  sign_in:\n    - type: google\n"), `"google" is not a type of sign-in; the types are oauth2, github, aws, gcp and azure`},
		"no type":            {manifestWith("  sign_in:\n    - token_field: token\n"), "a sign-in needs a type: oauth2, github, aws, gcp or azure"},
	}
	for name, c := range refused {
		t.Run(name, func(t *testing.T) {
			_, err := ParseManifest([]byte(c.manifest))
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
		})
	}
}

func TestCloudSignInsCountAsGrowth(t *testing.T) {
	approved := Permissions{SignIn: []HostSignIn{{Type: HostSignInAWS}}}
	next := Permissions{SignIn: []HostSignIn{{Type: HostSignInAWS}, {Type: HostSignInGoogleCloud}, {Type: HostSignInEntraID}}}
	growth := approved.Diff(next)
	assert.Equal(t, []HostSignIn{{Type: HostSignInGoogleCloud}, {Type: HostSignInEntraID}}, growth.SignIn)
	assert.False(t, growth.Empty())
	assert.False(t, approved.Covers(next))
	assert.True(t, next.Covers(approved))
	assert.False(t, approved.Equal(next))
	assert.True(t, next.Equal(Permissions{SignIn: []HostSignIn{{Type: HostSignInEntraID}, {Type: HostSignInGoogleCloud}, {Type: HostSignInAWS}}}))
	assert.False(t, Permissions{SignIn: []HostSignIn{{Type: HostSignInGoogleCloud}}}.Covers(Permissions{SignIn: []HostSignIn{{Type: HostSignInEntraID}}}))
}

func TestImpliedNetworkListsWhatEachSignInAllows(t *testing.T) {
	assert.Empty(t, Permissions{}.ImpliedNetwork())
	assert.Empty(t, Permissions{SignIn: []HostSignIn{{Type: HostSignInGitHub}, {Type: HostSignInOAuth2}}}.ImpliedNetwork())

	p := Permissions{SignIn: []HostSignIn{{Type: HostSignInEntraID}, {Type: HostSignInGitHub}, {Type: HostSignInGoogleCloud}, {Type: HostSignInAWS}}}
	implied := p.ImpliedNetwork()
	var bySignIn = map[string][]string{}
	var order []string
	for _, endpoint := range implied {
		assert.Equal(t, 443, endpoint.Port)
		if len(order) == 0 || order[len(order)-1] != endpoint.SignIn {
			order = append(order, endpoint.SignIn)
		}
		bySignIn[endpoint.SignIn] = append(bySignIn[endpoint.SignIn], endpoint.Host)
	}
	assert.Equal(t, []string{HostSignInEntraID, HostSignInGoogleCloud, HostSignInAWS}, order, "in the order the sign-ins are declared")
	assert.ElementsMatch(t, googleHelperHosts(t), bySignIn[HostSignInGoogleCloud])
	assert.ElementsMatch(t, entraAuthorityHosts(t), bySignIn[HostSignInEntraID])
	require.Len(t, bySignIn[HostSignInAWS], 1)
	assert.Contains(t, bySignIn[HostSignInAWS][0], "amazonaws.com")

	// Every exact host the list shows is one the sign-in really allows, and nothing is shown for a sign-in that is not declared.
	for _, endpoint := range implied {
		if endpoint.SignIn == HostSignInAWS {
			continue
		}
		assert.True(t, p.Allows(nil, endpoint.Host, endpoint.Port), endpoint.Host)
		assert.False(t, Permissions{}.Allows(nil, endpoint.Host, endpoint.Port), endpoint.Host)
	}
}
