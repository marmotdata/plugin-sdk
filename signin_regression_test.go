package pluginsdk

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

// The sign-in paths of plugins that run with network access of their own, which is every core plugin, must not change when a sandboxed plugin gains a way to sign in. Each case here pins one of those paths outside a sandbox, next to the tests of the path itself in federation_test.go, aws_test.go, gcp_test.go, azure_test.go and identity_test.go.

func unbrokered(t *testing.T) (context.Context, string) {
	t.Helper()
	t.Setenv(BrokeredNetEnv, "")
	// A manifest that declares nothing must make no difference outside a sandbox.
	setServedPermissions(&Permissions{})
	t.Cleanup(func() { setServedPermissions(nil) })
	file := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(file, []byte("host-file-token\n"), 0o600))
	return WithIdentityTokenFile(context.Background(), file), file
}

func TestUnbrokeredIdentityStillComesFromTheHostsFile(t *testing.T) {
	ctx, file := unbrokered(t)
	const audience = "https://warehouse.example.com"

	// The SDK's server passes the host's file on, and refuses a federated config that came without one with the same error as before.
	got, err := withIdentity(context.Background(), RawConfig{"audience": audience}, file)
	require.NoError(t, err)
	path, ok := IdentityTokenFile(got)
	require.True(t, ok)
	assert.Equal(t, file, path)
	_, err = withIdentity(context.Background(), RawConfig{"audience": audience}, "")
	require.ErrorIs(t, err, ErrNoIdentityToken)
	assert.NotErrorIs(t, err, ErrAmbientCredentials)
	plain, err := withIdentity(context.Background(), RawConfig{}, "")
	require.NoError(t, err)
	_, ok = IdentityTokenFile(plain)
	assert.False(t, ok)

	token, err := IdentityToken(ctx)
	require.NoError(t, err)
	assert.Equal(t, "host-file-token", token)
	_, err = IdentityToken(context.Background())
	assert.Equal(t, ErrNoIdentityToken, err)
}

func TestUnbrokeredFederationHelpersKeepTheirDefaults(t *testing.T) {
	ctx, _ := unbrokered(t)
	const audience = "https://warehouse.example.com"

	for name, build := range map[string]func(context.Context) (http.RoundTripper, error){
		"bearer": func(ctx context.Context) (http.RoundTripper, error) {
			return IdentityBearerTransport(ctx, audience, nil)
		},
		"header": func(ctx context.Context) (http.RoundTripper, error) {
			return IdentityHeaderTransport(ctx, audience, "X-JWT-Assertion", "", nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			transport, err := build(ctx)
			require.NoError(t, err)
			assert.Same(t, http.DefaultTransport, transport.(*identityTransport).base, "a nil base is the standard library's transport")
			_, err = build(context.Background())
			assert.Equal(t, ErrNoIdentityToken, err)
		})
	}

	for name, build := range map[string]func(context.Context) (oauth2.TokenSource, error){
		"client assertion": func(ctx context.Context) (oauth2.TokenSource, error) {
			return IdentityClientAssertion(ctx, ClientAssertionConfig{Audience: audience, TokenURL: audience + "/oauth/token"})
		},
		"token exchange": func(ctx context.Context) (oauth2.TokenSource, error) {
			return IdentityTokenExchange(ctx, TokenExchangeConfig{Audience: audience, TokenURL: audience + "/oauth/token"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			source, err := build(ctx)
			require.NoError(t, err)
			require.NotNil(t, source)
			_, err = build(context.Background())
			assert.Equal(t, ErrNoIdentityToken, err)
		})
	}
}

func TestUnbrokeredCloudCredentialsKeepTheirSources(t *testing.T) {
	ctx, _ := unbrokered(t)
	bare := context.Background()

	t.Run("aws", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		envFile := filepath.Join(home, "env-credentials")
		require.NoError(t, os.WriteFile(envFile, []byte("[warehouse]\naws_access_key_id = AKIAFROMENVFILE\naws_secret_access_key = secret\n"), 0o600))
		otherFile := filepath.Join(home, "other-credentials")
		require.NoError(t, os.WriteFile(otherFile, []byte("[warehouse]\naws_access_key_id = AKIAFROMFIELD\naws_secret_access_key = secret\n"), 0o600))
		t.Setenv("AWS_SHARED_CREDENTIALS_FILE", envFile)
		t.Setenv("AWS_CONFIG_FILE", filepath.Join(home, "none"))
		for _, name := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_PROFILE"} {
			t.Setenv(name, "")
		}

		// A profile is still read from where the AWS SDK looks, and the files a sandboxed plugin names are ignored.
		cfg, err := (&AWSConfig{Credentials: AWSCredentials{UseDefault: true, Profile: "warehouse", Region: "eu-west-1", SharedCredentialsFiles: []string{otherFile}}}).NewAWSConfig(bare)
		require.NoError(t, err)
		got, err := cfg.Credentials.Retrieve(bare)
		require.NoError(t, err)
		assert.Equal(t, "AKIAFROMENVFILE", got.AccessKeyID)
		_, isSDKClient := cfg.HTTPClient.(*http.Client)
		assert.False(t, isSDKClient, "outside a sandbox the AWS SDK keeps its own HTTP client")

		// Static keys, a role with Marmot's identity and the error for a role without a token are as they were.
		cfg, err = (&AWSConfig{Credentials: AWSCredentials{ID: "AKIAEXAMPLE", Secret: "secret", Region: "eu-west-1"}}).NewAWSConfig(bare)
		require.NoError(t, err)
		got, err = cfg.Credentials.Retrieve(bare)
		require.NoError(t, err)
		assert.Equal(t, "AKIAEXAMPLE", got.AccessKeyID)
		role := AWSConfig{Credentials: AWSCredentials{RoleARN: "arn:aws:iam::123456789012:role/marmot", Region: "eu-west-1"}}
		_, err = role.NewAWSConfig(ctx)
		require.NoError(t, err)
		_, err = role.NewAWSConfig(bare)
		assert.Equal(t, ErrNoIdentityToken, err)
	})

	t.Run("gcp", func(t *testing.T) {
		federated := GCPCredentials{WorkloadIdentityProvider: "projects/123456789012/locations/global/workloadIdentityPools/marmot/providers/marmot"}
		source, err := federated.TokenSource(ctx)
		require.NoError(t, err)
		require.NotNil(t, source)
		_, err = federated.TokenSource(bare)
		assert.Equal(t, ErrNoIdentityToken, err)
	})

	t.Run("azure", func(t *testing.T) {
		federated := AzureCredentials{TenantID: "11111111-2222-3333-4444-555555555555", ClientID: "66666666-7777-8888-9999-000000000000"}
		credential, err := federated.Credential(ctx)
		require.NoError(t, err)
		require.NotNil(t, credential)
		_, err = federated.Credential(bare)
		assert.Equal(t, ErrNoIdentityToken, err)
		// The server's own credential is still what use_default means.
		credential, err = (&AzureCredentials{UseDefault: true}).Credential(bare)
		require.NoError(t, err)
		require.NotNil(t, credential)
	})
}

func TestUnbrokeredHostStillMintsIntoAFile(t *testing.T) {
	unbrokered(t)
	var audiences []string
	ctx := WithIdentityMinter(context.Background(), func(_ context.Context, audience string) (string, error) {
		audiences = append(audiences, audience)
		return "minted", nil
	})
	// A plugin the host does not sandbox gets its token as before, whether or not the host could answer a sandboxed one.
	for _, client := range []*grpcClient{{}, {identity: true}} {
		path, stop, err := client.identityFor(ctx, RawConfig{"audience": "sts.amazonaws.com"})
		require.NoError(t, err)
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, "minted", string(data))
		require.NoError(t, stop())
	}
	assert.Equal(t, []string{"sts.amazonaws.com", "sts.amazonaws.com"}, audiences)
}
