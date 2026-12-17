package pluginsdk

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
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

	// A role assumed with Marmot's identity works on a call that carries the token the host minted, and its requests leave through the host too.
	tokenFile := t.TempDir() + "/token"
	require.NoError(t, os.WriteFile(tokenFile, []byte("jwt"), 0o600))
	cfg, err = (&AWSConfig{Credentials: AWSCredentials{RoleARN: "arn:aws:iam::123456789012:role/marmot", Region: "eu-west-1"}}).NewAWSConfig(WithIdentityTokenFile(ctx, tokenFile))
	require.NoError(t, err)
	require.NotNil(t, cfg.Credentials)
	_, isHTTP = cfg.HTTPClient.(*http.Client)
	assert.True(t, isHTTP)

	// A profile is read from the files the plugin was given, never from a home directory or the environment.
	credentialsFile := t.TempDir() + "/credentials"
	require.NoError(t, os.WriteFile(credentialsFile, []byte("[warehouse]\naws_access_key_id = AKIAFROMFILE\naws_secret_access_key = from-file\n"), 0o600))
	cfg, err = (&AWSConfig{Credentials: AWSCredentials{Profile: "warehouse", Region: "eu-west-1", SharedCredentialsFiles: []string{credentialsFile}}}).NewAWSConfig(ctx)
	require.NoError(t, err)
	got, err = cfg.Credentials.Retrieve(ctx)
	require.NoError(t, err)
	assert.Equal(t, "AKIAFROMFILE", got.AccessKeyID)
}

func TestBrokeredGCPCredentials(t *testing.T) {
	brokered(t)
	ctx := context.Background()
	keyFile := t.TempDir() + "/key.json"
	require.NoError(t, os.WriteFile(keyFile, []byte(`{"type":"service_account"}`), 0o600))

	federated := GCPCredentials{WorkloadIdentityProvider: "projects/123456789012/locations/global/workloadIdentityPools/marmot/providers/marmot"}
	refused := map[string]GCPCredentials{
		"application default credentials":   {},
		"workload identity without a token": federated,
	}
	for name, credentials := range refused {
		t.Run(name, func(t *testing.T) {
			_, err := credentials.TokenSource(ctx)
			require.ErrorIs(t, err, ErrAmbientCredentials)
		})
	}
	// Application Default Credentials stay refused on a call that carries a token, and federation works on one.
	_, err := (&GCPCredentials{}).TokenSource(WithIdentityTokenFile(ctx, keyFile))
	require.ErrorIs(t, err, ErrAmbientCredentials)
	source, err := federated.TokenSource(WithIdentityTokenFile(ctx, keyFile))
	require.NoError(t, err)
	require.NotNil(t, source)

	// A key file is the plugin's own configuration: it is read, and one the plugin cannot read fails with what to do about it.
	_, err = (&GCPCredentials{CredentialsFile: keyFile}).TokenSource(ctx)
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
	federated := AzureCredentials{TenantID: "11111111-2222-3333-4444-555555555555", ClientID: "66666666-7777-8888-9999-000000000000"}
	tokenFile := t.TempDir() + "/token"
	require.NoError(t, os.WriteFile(tokenFile, []byte("jwt"), 0o600))

	// The server's own credential is refused whether or not the call carries a token, and federation is refused on a call that carries none.
	for name, credentials := range map[string]AzureCredentials{"use_default": {UseDefault: true}, "nothing set": {}} {
		t.Run(name, func(t *testing.T) {
			_, err := credentials.Credential(WithIdentityTokenFile(ctx, tokenFile))
			require.ErrorIs(t, err, ErrAmbientCredentials)
		})
	}
	_, err := federated.Credential(ctx)
	require.ErrorIs(t, err, ErrAmbientCredentials)

	credential, err := federated.Credential(WithIdentityTokenFile(ctx, tokenFile))
	require.NoError(t, err)
	require.NotNil(t, credential)
}

// fakeHost stands for the host's service in a plugin process under test.
type fakeHost struct {
	proto.HostClient
	asked []string
	token func(audience string) (string, error)
}

func (f *fakeHost) IdentityToken(_ context.Context, req *proto.IdentityTokenRequest, _ ...grpc.CallOption) (*proto.IdentityTokenResponse, error) {
	f.asked = append(f.asked, req.GetAudience())
	token, err := f.token(req.GetAudience())
	if err != nil {
		return nil, err
	}
	return &proto.IdentityTokenResponse{Token: token}, nil
}

// brokeredWithHost puts the process in brokered mode with host answering its requests and declared as the capabilities of its manifest.
func brokeredWithHost(t *testing.T, host *fakeHost, declared ...Capability) {
	t.Helper()
	brokered(t)
	hostLink.mu.Lock()
	hostLink.client = host
	hostLink.mu.Unlock()
	setServedPermissions(&Permissions{Capabilities: declared})
	t.Cleanup(func() {
		setBroker(nil)
		setServedPermissions(nil)
	})
}

func TestBrokeredFederationHelpersNeedTheHostsToken(t *testing.T) {
	brokered(t)
	ctx := context.Background()
	const audience = "https://warehouse.example.com"

	// A call that carries no token gets none from anywhere else.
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

	// The SDK's server never accepts a token file from the host, which names a path outside the sandbox, and a config that asks for Marmot's identity is refused unless the manifest declares it.
	tokenFile := t.TempDir() + "/token"
	require.NoError(t, os.WriteFile(tokenFile, []byte("token"), 0o600))
	_, err = withIdentity(ctx, RawConfig{}, tokenFile)
	require.ErrorIs(t, err, ErrAmbientCredentials)
	_, err = withIdentity(ctx, RawConfig{"audience": audience}, "")
	require.ErrorIs(t, err, ErrAmbientCredentials)
	assert.Contains(t, err.Error(), `add "workload_identity" to permissions.capabilities`)
	_, err = withIdentity(ctx, RawConfig{}, "")
	require.NoError(t, err)
}

func TestBrokeredIdentityComesFromTheHost(t *testing.T) {
	const audience = "https://warehouse.example.com"
	host := &fakeHost{token: func(string) (string, error) { return "host-token", nil }}
	brokeredWithHost(t, host, CapabilityWorkloadIdentity)

	// Not declared by another manifest: nothing is asked of the host.
	setServedPermissions(&Permissions{Capabilities: []Capability{CapabilityQuery}})
	_, err := withIdentity(context.Background(), RawConfig{"audience": audience}, "")
	require.ErrorIs(t, err, ErrAmbientCredentials)
	assert.Empty(t, host.asked)
	setServedPermissions(&Permissions{Capabilities: []Capability{CapabilityWorkloadIdentity}})

	callCtx, endCall := context.WithCancel(context.Background())
	ctx, err := withIdentity(callCtx, RawConfig{"audience": audience}, "")
	require.NoError(t, err)
	assert.Equal(t, []string{audience}, host.asked, "the token is asked for the audience of the config and nothing else")
	file, ok := IdentityTokenFile(ctx)
	require.True(t, ok)
	token, err := IdentityToken(ctx)
	require.NoError(t, err)
	assert.Equal(t, "host-token", token)

	// The helpers present it exactly as they do outside a sandbox, and keep refusing any other server.
	var got string
	transport, err := IdentityBearerTransport(ctx, audience, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		got = req.Header.Get("Authorization")
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	}))
	require.NoError(t, err)
	req, _ := http.NewRequest(http.MethodGet, audience+"/api", nil)
	_, err = transport.RoundTrip(req)
	require.NoError(t, err)
	assert.Equal(t, "Bearer host-token", got)
	elsewhere, _ := http.NewRequest(http.MethodGet, "https://attacker.example.net/api", nil)
	_, err = transport.RoundTrip(elsewhere)
	require.ErrorIs(t, err, ErrIdentityTargetMismatch)
	_, err = IdentityTokenExchange(ctx, TokenExchangeConfig{Audience: audience, TokenURL: "https://attacker.example.net/oauth/token"})
	require.ErrorIs(t, err, ErrIdentityTargetMismatch)

	// Without a base transport the requests go through the host, never the plugin's own network.
	defaulted, err := IdentityBearerTransport(ctx, audience, nil)
	require.NoError(t, err)
	base, isHTTP := defaulted.(*identityTransport).base.(*http.Transport)
	require.True(t, isHTTP)
	assert.Nil(t, base.Proxy)

	// The token goes when the call ends.
	endCall()
	require.Eventually(t, func() bool {
		_, err := os.Stat(file)
		return os.IsNotExist(err)
	}, 5*time.Second, 10*time.Millisecond)
}

func TestBrokeredIdentityRefusalsReachThePlugin(t *testing.T) {
	const audience = "https://warehouse.example.com"
	host := &fakeHost{token: func(string) (string, error) {
		return "", status.Error(codes.PermissionDenied, "refused to mint an identity token for https://warehouse.example.com: no network rule covers it")
	}}
	brokeredWithHost(t, host, CapabilityWorkloadIdentity)
	_, err := withIdentity(context.Background(), RawConfig{"audience": audience}, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no network rule covers it")

	// A host built before the service existed answers Unimplemented, which reads as what to do.
	host.token = func(string) (string, error) {
		return "", status.Error(codes.Unimplemented, "unknown method IdentityToken")
	}
	_, err = withIdentity(context.Background(), RawConfig{"audience": audience}, "")
	require.ErrorIs(t, err, ErrAmbientCredentials)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestHostServesIdentityTokensOnlyThroughItsHandler(t *testing.T) {
	ctx := context.Background()
	_, err := (&hostServer{}).IdentityToken(ctx, &proto.IdentityTokenRequest{Audience: "https://warehouse.example.com"})
	assert.Equal(t, codes.Unimplemented, status.Code(err))

	var asked []string
	server := &hostServer{identity: func(_ context.Context, audience string) (string, error) {
		asked = append(asked, audience)
		if audience != "https://warehouse.example.com" {
			return "", status.Error(codes.PermissionDenied, "not the audience of this pipeline")
		}
		return "minted", nil
	}}
	resp, err := server.IdentityToken(ctx, &proto.IdentityTokenRequest{Audience: "https://warehouse.example.com"})
	require.NoError(t, err)
	assert.Equal(t, "minted", resp.GetToken())
	_, err = server.IdentityToken(ctx, &proto.IdentityTokenRequest{Audience: "https://attacker.example.net"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	_, err = server.IdentityToken(ctx, &proto.IdentityTokenRequest{})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	_, err = server.IdentityToken(ctx, &proto.IdentityTokenRequest{Audience: strings.Repeat("a", maxAudienceSize+1)})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	assert.Len(t, asked, 2)
}

func TestHostMintsNothingItselfForABrokeredPlugin(t *testing.T) {
	minted := false
	ctx := WithIdentityMinter(context.Background(), func(context.Context, string) (string, error) {
		minted = true
		return "token", nil
	})
	federated := RawConfig{"audience": "https://warehouse.example.com"}

	// Without an identity handler a config that signs in with Marmot's identity is refused before the plugin runs.
	_, _, err := (&grpcClient{brokered: true}).identityFor(ctx, federated)
	require.ErrorIs(t, err, ErrAmbientCredentials)

	// With one the plugin asks for its token itself: no file is made on the host and the context's minter is never used.
	for _, config := range []RawConfig{federated, {}} {
		path, stop, err := (&grpcClient{brokered: true, identity: true}).identityFor(ctx, config)
		require.NoError(t, err)
		assert.Empty(t, path)
		require.NoError(t, stop())
	}
	path, stop, err := (&grpcClient{brokered: true}).identityFor(ctx, RawConfig{})
	require.NoError(t, err)
	assert.Empty(t, path)
	require.NoError(t, stop())
	assert.False(t, minted)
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
