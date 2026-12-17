package pluginsdk

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/marmotdata/plugin-sdk/proto"
)

func brokered(t *testing.T) {
	t.Helper()
	t.Setenv(BrokeredNetEnv, brokeredNetValue)
	setBroker(nil)
}

func TestBrokeredFollowsTheEnvironment(t *testing.T) {
	t.Setenv(BrokeredNetEnv, "")
	assert.False(t, Brokered())
	t.Setenv(BrokeredNetEnv, "direct")
	assert.False(t, Brokered())
	t.Setenv(BrokeredNetEnv, brokeredNetValue)
	assert.True(t, Brokered())
}

func TestHelpersUseTheStandardLibraryWithoutABroker(t *testing.T) {
	t.Setenv(BrokeredNetEnv, "")
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "orders_daily")
	}))
	t.Cleanup(server.Close)

	resp, err := HTTPClient(ctx).Get(server.URL)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, resp.Body.Close())
	require.NoError(t, err)
	assert.Equal(t, "orders_daily", string(body))

	conn, err := Dialer(ctx)(ctx, "tcp", server.Listener.Addr().String())
	require.NoError(t, err)
	_, isTCP := conn.(*net.TCPConn)
	assert.True(t, isTCP, "a plugin with its own network access gets a plain TCP connection")
	require.NoError(t, conn.Close())

	addresses, err := LookupHost(ctx, "localhost")
	require.NoError(t, err)
	assert.NotEmpty(t, addresses, "lookups go to the system resolver")

	assert.NotNil(t, HTTPTransport(ctx).Proxy, "the environment's proxy settings keep applying")
	assert.Empty(t, GRPCDialOptions(ctx))
}

func TestBrokeredHelpersNeverFallBackToTheStandardLibrary(t *testing.T) {
	brokered(t)
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a brokered plugin reached a server without the host")
	}))
	t.Cleanup(server.Close)

	// No host is connected in this test, so every attempt has to fail rather than dial directly.
	_, err := Dialer(ctx)(ctx, "tcp", server.Listener.Addr().String())
	require.Error(t, err)
	var opErr *net.OpError
	require.ErrorAs(t, err, &opErr)
	assert.Equal(t, "dial", opErr.Op)

	_, err = HTTPClient(ctx).Get(server.URL) //nolint:bodyclose // the request fails before there is a body
	require.Error(t, err)

	assert.Nil(t, HTTPTransport(ctx).Proxy, "a brokered plugin uses no proxy of its own")
	assert.Len(t, GRPCDialOptions(ctx), 2)

	_, err = LookupHost(ctx, "localhost")
	require.Error(t, err, "a brokered plugin never asks the system resolver")
	_, _, err = LookupSRV(ctx, "mongodb", "tcp", "cluster0.example.net")
	require.Error(t, err)
	_, err = LookupTXT(ctx, "cluster0.example.net")
	var dnsErr *net.DNSError
	require.ErrorAs(t, err, &dnsErr)

	for _, network := range []string{"udp", "unixgram", "ip4:icmp"} {
		_, err := Dialer(ctx)(ctx, network, "192.0.2.1:53")
		require.Error(t, err, network)
		assert.Contains(t, err.Error(), "only TCP and Unix socket")
	}
	for _, socket := range []string{"relative/db.sock", "@abstract", ""} {
		_, err := Dialer(ctx)(ctx, "unix", socket)
		require.Error(t, err, socket)
		assert.Contains(t, err.Error(), "absolute path")
	}
	for _, address := range []string{"db.example.com", "db.example.com:postgres", "db.example.com:0", ":5432"} {
		_, err := Dialer(ctx)(ctx, "tcp", address)
		require.Error(t, err, address)
	}
}

func TestBrokeredAWSCredentials(t *testing.T) {
	brokered(t)
	ctx := context.Background()

	refused := map[string]AWSCredentials{
		"default chain":       {Region: "eu-west-1"},
		"use_default":         {UseDefault: true, Region: "eu-west-1"},
		"use_default and key": {UseDefault: true, ID: "AKIAEXAMPLE", Secret: "secret", Region: "eu-west-1"},
		"profile":             {Profile: "warehouse", Region: "eu-west-1"},
		"profile and key":     {Profile: "warehouse", ID: "AKIAEXAMPLE", Secret: "secret", Region: "eu-west-1"},
		"role_arn":            {RoleARN: "arn:aws:iam::123456789012:role/marmot", Region: "eu-west-1"},
		"key without secret":  {ID: "AKIAEXAMPLE", Region: "eu-west-1"},
	}
	for name, credentials := range refused {
		t.Run(name, func(t *testing.T) {
			_, err := (&AWSConfig{Credentials: credentials}).NewAWSConfig(ctx)
			require.ErrorIs(t, err, ErrAmbientCredentials)
		})
	}

	// Keys set in the environment of the process are not the plugin's own configuration.
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIAFROMENV")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "from-env")
	_, err := (&AWSConfig{Credentials: AWSCredentials{Region: "eu-west-1"}}).NewAWSConfig(ctx)
	require.ErrorIs(t, err, ErrAmbientCredentials)
	status := DetectAWSCredentials(ctx)
	assert.False(t, status.Available)
	assert.Empty(t, status.Sources)

	cfg, err := (&AWSConfig{Credentials: AWSCredentials{ID: "AKIAEXAMPLE", Secret: "secret", Region: "eu-west-1"}}).NewAWSConfig(ctx)
	require.NoError(t, err)
	got, err := cfg.Credentials.Retrieve(ctx)
	require.NoError(t, err)
	assert.Equal(t, "AKIAEXAMPLE", got.AccessKeyID, "the keys of the config are used, not the environment's")
	client, isHTTP := cfg.HTTPClient.(*http.Client)
	require.True(t, isHTTP, "requests must go through the SDK's client")
	transport, isTransport := client.Transport.(*http.Transport)
	require.True(t, isTransport)
	assert.Nil(t, transport.Proxy)

	// A second role on top of the plugin's own keys stays available.
	_, err = (&AWSConfig{Credentials: AWSCredentials{ID: "AKIAEXAMPLE", Secret: "secret", Region: "eu-west-1", ThenAssume: &AWSAssumeRole{RoleARN: "arn:aws:iam::123456789012:role/reader"}}}).NewAWSConfig(ctx)
	require.NoError(t, err)
}

func TestBrokeredGCPCredentials(t *testing.T) {
	brokered(t)
	ctx := context.Background()
	keyFile := t.TempDir() + "/key.json"
	require.NoError(t, os.WriteFile(keyFile, []byte(`{"type":"service_account"}`), 0o600))

	refused := map[string]GCPCredentials{
		"application default credentials": {},
		"workload identity":               {WorkloadIdentityProvider: "projects/123456789012/locations/global/workloadIdentityPools/marmot/providers/marmot"},
	}
	for name, credentials := range refused {
		t.Run(name, func(t *testing.T) {
			_, err := credentials.TokenSource(WithIdentityTokenFile(ctx, keyFile))
			require.ErrorIs(t, err, ErrAmbientCredentials)
		})
	}

	// A key file is the plugin's own configuration: it is read, and one the plugin cannot read fails with what to do about it.
	_, err := (&GCPCredentials{CredentialsFile: keyFile}).TokenSource(ctx)
	if err != nil {
		assert.NotErrorIs(t, err, ErrAmbientCredentials)
	}
	_, err = (&GCPCredentials{CredentialsFile: keyFile + ".missing"}).TokenSource(ctx)
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrAmbientCredentials)
	assert.Contains(t, err.Error(), "set credentials_json")

	// A key in the config gets as far as being parsed: this one is not a key, and the error says so rather than refusing the method.
	_, err = (&GCPCredentials{CredentialsJSON: `{"type":"service_account"}`}).TokenSource(ctx)
	if err != nil {
		assert.NotErrorIs(t, err, ErrAmbientCredentials)
	}
}

func TestBrokeredAzureCredentials(t *testing.T) {
	brokered(t)
	ctx := context.Background()
	for name, credentials := range map[string]AzureCredentials{
		"use_default":     {UseDefault: true},
		"nothing set":     {},
		"federated":       {TenantID: "11111111-2222-3333-4444-555555555555", ClientID: "66666666-7777-8888-9999-000000000000"},
		"tenant id alone": {TenantID: "11111111-2222-3333-4444-555555555555"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := credentials.Credential(WithIdentityTokenFile(ctx, "/nonexistent/token"))
			require.ErrorIs(t, err, ErrAmbientCredentials)
		})
	}
}

func TestBrokeredFederationHelpersAreRefused(t *testing.T) {
	brokered(t)
	tokenFile := t.TempDir() + "/token"
	require.NoError(t, os.WriteFile(tokenFile, []byte("token"), 0o600))
	ctx := WithIdentityTokenFile(context.Background(), tokenFile)
	const audience = "https://warehouse.example.com"

	_, err := IdentityToken(ctx)
	require.ErrorIs(t, err, ErrAmbientCredentials)
	_, err = IdentityBearerTransport(ctx, audience, nil)
	require.ErrorIs(t, err, ErrAmbientCredentials)
	_, err = IdentityHeaderTransport(ctx, audience, "X-JWT-Assertion", "", nil)
	require.ErrorIs(t, err, ErrAmbientCredentials)
	_, err = IdentityClientAssertion(ctx, ClientAssertionConfig{Audience: audience, TokenURL: audience + "/oauth/token"})
	require.ErrorIs(t, err, ErrAmbientCredentials)
	_, err = IdentityTokenExchange(ctx, TokenExchangeConfig{Audience: audience, TokenURL: audience + "/oauth/token"})
	require.ErrorIs(t, err, ErrAmbientCredentials)

	// The SDK's server refuses the call before the plugin's code runs, whether the host sent a token file or the config only asks for one.
	_, err = withIdentity(context.Background(), RawConfig{}, tokenFile)
	require.ErrorIs(t, err, ErrAmbientCredentials)
	_, err = withIdentity(context.Background(), RawConfig{"audience": audience}, "")
	require.ErrorIs(t, err, ErrAmbientCredentials)
	_, err = withIdentity(context.Background(), RawConfig{}, "")
	require.NoError(t, err)
}

func TestHostRefusesToMintForABrokeredPlugin(t *testing.T) {
	minted := false
	ctx := WithIdentityMinter(context.Background(), func(context.Context, string) (string, error) {
		minted = true
		return "token", nil
	})
	client := &grpcClient{brokered: true}

	_, _, err := client.identityFor(ctx, RawConfig{"audience": "https://warehouse.example.com"})
	require.ErrorIs(t, err, ErrAmbientCredentials)
	assert.False(t, minted)

	path, stop, err := client.identityFor(ctx, RawConfig{})
	require.NoError(t, err)
	assert.Empty(t, path)
	require.NoError(t, stop())
}

func TestConnDeadline(t *testing.T) {
	d := newConnDeadline()
	assert.False(t, isDone(d.wait()), "no deadline never expires")

	d.set(time.Now().Add(-time.Second))
	assert.True(t, isDone(d.wait()), "a deadline in the past has expired")

	d.set(time.Time{})
	assert.False(t, isDone(d.wait()), "clearing an expired deadline makes the connection usable again")

	d.set(time.Now().Add(20 * time.Millisecond))
	waiting := d.wait()
	assert.False(t, isDone(waiting))
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("the deadline did not fire")
	}

	// A deadline moved before it fires does not fire at the old time.
	d.set(time.Now().Add(30 * time.Millisecond))
	moved := d.wait()
	d.set(time.Now().Add(time.Hour))
	time.Sleep(80 * time.Millisecond)
	assert.False(t, isDone(moved))
	assert.False(t, isDone(d.wait()))
}

// frames is a Dial stream that hands the server one first frame.
type frames struct {
	proto.Host_DialServer
	first *proto.NetFrame
}

func (f *frames) Recv() (*proto.NetFrame, error) { return f.first, nil }
func (f *frames) Context() context.Context       { return context.Background() }

func TestHostRefusesMalformedDials(t *testing.T) {
	called := false
	server := &hostServer{
		dial:     func(context.Context, string, int) (net.Conn, error) { called = true; return nil, io.EOF },
		dialUnix: func(context.Context, string) (net.Conn, error) { called = true; return nil, io.EOF },
	}
	for name, first := range map[string]*proto.NetFrame{
		"nothing named":             {},
		"host without port":         {Host: "db.example.com"},
		"port out of range":         {Host: "db.example.com", Port: 70000},
		"data in the first frame":   {Host: "db.example.com", Port: 5432, Data: []byte("x")},
		"relative socket":           {Unix: "run/db.sock"},
		"abstract socket":           {Unix: "@marmot"},
		"abstract socket, nul form": {Unix: "\x00marmot"},
		"nul inside a socket path":  {Unix: "/run/db\x00.sock"},
		"socket and host together":  {Unix: "/run/db.sock", Host: "db.example.com", Port: 5432},
	} {
		t.Run(name, func(t *testing.T) {
			err := server.Dial(&frames{first: first})
			assert.Equal(t, codes.InvalidArgument, status.Code(err))
		})
	}
	assert.False(t, called, "a malformed dial must not reach a handler")
}
