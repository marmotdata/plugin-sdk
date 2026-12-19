package plugintest

import (
	"context"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	pluginsdk "github.com/marmotdata/plugin-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

// dialLog is a DialHandler that records what the plugin asked for before handing over to next.
type dialLog struct {
	mu    sync.Mutex
	dials []string
	next  pluginsdk.DialHandler
}

func (l *dialLog) handle(ctx context.Context, host string, port int) (net.Conn, error) {
	l.mu.Lock()
	l.dials = append(l.dials, net.JoinHostPort(host, strconv.Itoa(port)))
	l.mu.Unlock()
	return l.next(ctx, host, port)
}

func (l *dialLog) seen() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.dials...)
}

func netManifest(t *testing.T) *pluginsdk.Manifest {
	t.Helper()
	data, err := os.ReadFile("testdata/netplugin/marmot-plugin.yaml")
	require.NoError(t, err)
	manifest, err := pluginsdk.ParseManifest(data)
	require.NoError(t, err)
	return manifest
}

// tlsServer serves body over HTTPS and returns its URL, written with the name localhost so the test can tell a name from an address, and the certificate to trust.
func tlsServer(t *testing.T, body string) (string, string) {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	u, err := url.Parse(server.URL)
	require.NoError(t, err)
	// httptest's certificate is valid for example.com as well as 127.0.0.1, and the handler below maps that name to the server.
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	return "https://example.com:" + u.Port() + "/", string(caPEM)
}

// loopbackFor resolves every name to this machine, standing in for the host's own resolution.
func loopbackFor(permissions pluginsdk.Permissions, config pluginsdk.RawConfig) pluginsdk.DialHandler {
	return func(ctx context.Context, host string, port int) (net.Conn, error) {
		if !permissions.Allows(config, host, port) {
			return nil, status.Errorf(codes.PermissionDenied, "connection to %s:%d is not allowed by the plugin's permissions", host, port)
		}
		var dialer net.Dialer
		return dialer.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	}
}

func TestManifestReachesMeta(t *testing.T) {
	ctx := context.Background()
	manifest := netManifest(t)

	meta, err := Build(t, "testdata/netplugin").Meta(ctx)
	require.NoError(t, err)
	assert.Equal(t, "net", meta.ID, "an empty Meta.ID is filled from the manifest's name")
	assert.Equal(t, "Net", meta.Name)
	assert.Equal(t, "Test plugin for brokered networking", meta.Description)
	require.NotNil(t, meta.Permissions)
	assert.Equal(t, manifest.Permissions, *meta.Permissions)
	assert.True(t, meta.HasHostCapability(pluginsdk.HostCapabilityBrokeredNet))
	assert.True(t, meta.SupportsDataPreview)

	// A plugin without a manifest declares nothing, and still says its SDK can use brokered networking.
	echo, err := Build(t, "testdata/echoplugin").Meta(ctx)
	require.NoError(t, err)
	assert.Nil(t, echo.Permissions)
	assert.True(t, echo.HasHostCapability(pluginsdk.HostCapabilityBrokeredNet))
}

func TestServeRefusesAnInterfaceTheManifestDoesNotDeclare(t *testing.T) {
	bin := Build(t, "testdata/netplugin")
	t.Setenv("NETPLUGIN_MANIFEST", "undeclared")

	_, err := bin.Meta(context.Background())
	require.Error(t, err, "the plugin must not start")

	// The reason is on the plugin's standard error, where an author running the binary sees it.
	cmd := exec.Command(bin.Path, pluginsdk.DumpMetadataFlag) //nolint:gosec // G204: a binary this test built
	output, err := cmd.CombinedOutput()
	require.Error(t, err)
	assert.Contains(t, string(output), "DataFetcher")
	assert.Contains(t, string(output), `add "data_preview" to permissions.capabilities`)
}

func TestDiscoverRefusesASectionTheManifestDoesNotDeclare(t *testing.T) {
	ctx := context.Background()
	bin := Build(t, "testdata/netplugin")

	// Documentation is declared and returned by every Discover of this plugin.
	result, err := bin.Discover(ctx, pluginsdk.RawConfig{})
	require.NoError(t, err)
	assert.Len(t, result.Documentation, 1)

	for _, section := range []string{"statistics", "glossary", "zone_bindings", "run_history"} {
		_, err := bin.Discover(ctx, pluginsdk.RawConfig{"extra": section})
		require.Error(t, err, section)
		assert.Equal(t, codes.FailedPrecondition, status.Code(err), section)
		assert.Contains(t, err.Error(), fmt.Sprintf("does not declare the %s capability", section))
	}
}

func TestBrokeredHTTPSGoesThroughTheHost(t *testing.T) {
	ctx := context.Background()
	body := strings.Repeat("orders_daily ", 20_000) // several frames
	serverURL, caPEM := tlsServer(t, body)
	config := pluginsdk.RawConfig{"url": serverURL, "ca_pem": caPEM}

	log := &dialLog{next: loopbackFor(netManifest(t).Permissions, config)}
	bin := Build(t, "testdata/netplugin").With(pluginsdk.OpenOptions{DialHandler: log.handle})

	result, err := bin.Discover(ctx, config)
	require.NoError(t, err)
	require.Len(t, result.Assets, 1)
	metadata := result.Assets[0].Metadata
	assert.Equal(t, true, metadata["brokered"])
	assert.EqualValues(t, http.StatusOK, metadata["status"])
	assert.Equal(t, body, metadata["body"], "the response must arrive whole and in order")

	// The plugin handed over the name as written; only the host turned it into an address. The certificate was checked inside the plugin against that name, so TLS ran end to end.
	u, err := url.Parse(serverURL)
	require.NoError(t, err)
	assert.Equal(t, []string{"example.com:" + u.Port()}, log.seen())
}

func TestWithoutABrokerThePluginDialsItself(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "direct")
	}))
	t.Cleanup(server.Close)

	result, err := Build(t, "testdata/netplugin").Discover(ctx, pluginsdk.RawConfig{"url": server.URL})
	require.NoError(t, err)
	metadata := result.Assets[0].Metadata
	assert.Equal(t, false, metadata["brokered"])
	assert.Equal(t, "direct", metadata["body"])
}

func TestBrokeredDialOutsideThePermissionsIsRefused(t *testing.T) {
	ctx := context.Background()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	accepted := make(chan struct{}, 1)
	go func() {
		if conn, err := listener.Accept(); err == nil {
			accepted <- struct{}{}
			_ = conn.Close()
		}
	}()

	// The address is reachable, but no setting the manifest names holds it.
	config := pluginsdk.RawConfig{"dial": listener.Addr().String()}
	log := &dialLog{next: Allow(netManifest(t).Permissions, config)}
	bin := Build(t, "testdata/netplugin").With(pluginsdk.OpenOptions{DialHandler: log.handle})

	_, err = bin.Discover(ctx, config)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is not allowed by the plugin's permissions", "the host's reason must reach the plugin's error")
	assert.Equal(t, []string{listener.Addr().String()}, log.seen())
	select {
	case <-accepted:
		t.Fatal("the refused connection was opened")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestAllowKeepsAnyPublicHostToPublicAddresses(t *testing.T) {
	ctx := context.Background()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	accepted := make(chan struct{}, 1)
	go func() {
		if conn, err := listener.Accept(); err == nil {
			accepted <- struct{}{}
			_ = conn.Close()
		}
	}()

	// An any_public_host rule on every port covers the listener's port, but never a loopback address.
	permissions := pluginsdk.Permissions{Network: []pluginsdk.NetworkRule{{AnyPublicHost: true}}}
	config := pluginsdk.RawConfig{"dial": listener.Addr().String()}
	log := &dialLog{next: Allow(permissions, config)}
	bin := Build(t, "testdata/netplugin").With(pluginsdk.OpenOptions{DialHandler: log.handle})

	_, err = bin.Discover(ctx, config)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is not allowed by the plugin's permissions")
	assert.Equal(t, []string{listener.Addr().String()}, log.seen())
	select {
	case <-accepted:
		t.Fatal("the refused connection was opened")
	case <-time.After(100 * time.Millisecond):
	}

	_, err = Allow(permissions, nil)(ctx, "localhost", 443)
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "a name that resolves to a loopback address is refused")
}

func TestPublicAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"192.0.2.10":      true,
		"8.8.8.8":         true,
		"2001:4860::8888": true,
		"::ffff:8.8.8.8":  true,
		"10.0.0.1":        false,
		"172.16.0.1":      false,
		"192.168.1.1":     false,
		"100.64.0.1":      false,
		"127.0.0.1":       false,
		"::1":             false,
		"169.254.169.254": false,
		"fe80::1":         false,
		"fd00:ec2::254":   false,
		"0.0.0.0":         false,
		"::":              false,
		"224.0.0.1":       false,
		"255.255.255.255": false,
	} {
		assert.Equal(t, want, publicAddr(netip.MustParseAddr(addr)), addr)
	}
}

func TestBrokeredConnReadsWritesAndDeadlines(t *testing.T) {
	ctx := context.Background()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	closed := make(chan struct{})
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		_, _ = io.Copy(conn, conn)
		_ = conn.Close()
		close(closed)
	}()

	config := pluginsdk.RawConfig{"echo": listener.Addr().String()}
	bin := Build(t, "testdata/netplugin").With(pluginsdk.OpenOptions{DialHandler: Allow(netManifest(t).Permissions, config)})

	result, err := bin.Discover(ctx, config)
	require.NoError(t, err)
	metadata := result.Assets[0].Metadata
	assert.EqualValues(t, 16*(8<<10), metadata["echo_bytes"])
	assert.Equal(t, true, metadata["echo_intact"])
	assert.Equal(t, true, metadata["echo_deadline"], "a read past its deadline must fail with os.ErrDeadlineExceeded")
	assert.Equal(t, "again", metadata["echo_after_deadline"])
	assert.Equal(t, listener.Addr().String(), metadata["echo_remote"])

	// The plugin closing its connection closes the one the host holds for it.
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the host kept the remote connection open after the plugin closed its side")
	}
}

func TestBrokeredGRPCClientLeavesResolutionToTheHost(t *testing.T) {
	ctx := context.Background()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpc.NewServer()
	grpc_health_v1.RegisterHealthServer(server, health.NewServer())
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	_, port, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	// A name that resolves nowhere: the call can only succeed if the plugin leaves it to the host.
	target := "warehouse.invalid:" + port
	config := pluginsdk.RawConfig{"grpc_target": target}
	log := &dialLog{next: loopbackFor(netManifest(t).Permissions, config)}
	bin := Build(t, "testdata/netplugin").With(pluginsdk.OpenOptions{DialHandler: log.handle})

	result, err := bin.Discover(ctx, config)
	require.NoError(t, err)
	assert.Equal(t, "SERVING", result.Assets[0].Metadata["grpc_health"])
	assert.Equal(t, []string{target}, log.seen())
}

func TestOpenOptionsEnvIsTheWholeEnvironment(t *testing.T) {
	ctx := context.Background()
	t.Setenv("AWS_SECRET_ACCESS_KEY", "host-secret")
	t.Setenv("KUBERNETES_SERVICE_HOST", "192.0.2.1")
	bin := Build(t, "testdata/netplugin")

	inherited, err := bin.Discover(ctx, pluginsdk.RawConfig{})
	require.NoError(t, err)
	assert.Contains(t, inherited.Assets[0].Metadata["env"], "AWS_SECRET_ACCESS_KEY", "Open keeps passing the host environment on")

	refuse := func(context.Context, string, int) (net.Conn, error) {
		return nil, status.Error(codes.PermissionDenied, "no connections in this test")
	}
	confined, err := bin.With(pluginsdk.OpenOptions{Env: []string{"TMPDIR=" + t.TempDir()}, DialHandler: refuse}).Discover(ctx, pluginsdk.RawConfig{})
	require.NoError(t, err)
	for _, name := range confined.Assets[0].Metadata["env"].([]any) {
		switch {
		case name == "TMPDIR", name == pluginsdk.BrokeredNetEnv, name == pluginsdk.Handshake.MagicCookieKey, strings.HasPrefix(name.(string), "PLUGIN_"):
		default:
			t.Errorf("the plugin's environment holds %v, which neither Env nor the handshake put there", name)
		}
	}
	assert.Contains(t, confined.Assets[0].Metadata["env"], pluginsdk.BrokeredNetEnv)
}

// A host that starts plugins through its own launcher hands OpenWithOptions the command, and the checksum of path is then not what decides.
func TestOpenOptionsCmdLaunchesThroughALauncher(t *testing.T) {
	launcher, err := exec.LookPath("env")
	if err != nil {
		t.Skip("no env command to stand in for a launcher")
	}
	bin := Build(t, "testdata/echoplugin")

	cmd := exec.Command(launcher, bin.Path) //nolint:gosec // G204: a binary this test built
	cmd.Env = []string{}
	process, err := pluginsdk.OpenWithOptions(bin.Path, nil, nil, pluginsdk.OpenOptions{Cmd: cmd})
	require.NoError(t, err)
	defer process.Kill()

	meta, err := process.Source.GetMeta(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "echo", meta.ID)

	// Without a launcher the checksum stays mandatory.
	_, err = pluginsdk.OpenWithOptions(bin.Path, nil, nil, pluginsdk.OpenOptions{})
	require.Error(t, err)
}

func TestMaxResultBytesCapsAReply(t *testing.T) {
	ctx := context.Background()
	bin := Build(t, "testdata/netplugin").With(pluginsdk.OpenOptions{MaxResultBytes: 64 << 10})

	_, err := bin.Discover(ctx, pluginsdk.RawConfig{"pad_bytes": 16 << 10})
	require.NoError(t, err, "a result under the cap passes")

	_, err = bin.Discover(ctx, pluginsdk.RawConfig{"pad_bytes": 256 << 10})
	require.Error(t, err)
	assert.Equal(t, codes.ResourceExhausted, status.Code(err))

	// Without the option the same result is accepted, as before.
	_, err = Build(t, "testdata/netplugin").Discover(ctx, pluginsdk.RawConfig{"pad_bytes": 256 << 10})
	require.NoError(t, err)
}

func TestCallTimeoutBoundsACall(t *testing.T) {
	ctx := context.Background()
	bin := Build(t, "testdata/netplugin").With(pluginsdk.OpenOptions{CallTimeout: 300 * time.Millisecond})

	_, err := bin.Discover(ctx, pluginsdk.RawConfig{})
	require.NoError(t, err)

	start := time.Now()
	_, err = bin.Discover(ctx, pluginsdk.RawConfig{"sleep_ms": 30_000})
	require.Error(t, err)
	assert.Equal(t, codes.DeadlineExceeded, status.Code(err))
	assert.Less(t, time.Since(start), 10*time.Second)
}

func TestBrokeredPluginIsNotGivenMarmotsIdentity(t *testing.T) {
	ctx := context.Background()
	issuer := NewIssuer(t)
	minted := 0
	mint := issuer.Minter("pipeline:orders")
	ctx = pluginsdk.WithIdentityMinter(ctx, func(ctx context.Context, audience string) (string, error) {
		minted++
		return mint(ctx, audience)
	})
	config := pluginsdk.RawConfig{"audience": "https://warehouse.example.com"}

	refuse := func(context.Context, string, int) (net.Conn, error) {
		return nil, status.Error(codes.PermissionDenied, "no connections in this test")
	}
	_, err := Build(t, "testdata/netplugin").With(pluginsdk.OpenOptions{DialHandler: refuse}).Discover(ctx, config)
	require.ErrorIs(t, err, pluginsdk.ErrAmbientCredentials)
	assert.Zero(t, minted, "no token may be minted for a brokered plugin")

	// The same config on a plugin with its own network access is minted for as before.
	_, err = Build(t, "testdata/netplugin").Discover(ctx, config)
	require.NoError(t, err)
	assert.Positive(t, minted)
}

func TestBrokeredAWSHelperRefusesTheDefaultChain(t *testing.T) {
	ctx := context.Background()
	refuse := func(context.Context, string, int) (net.Conn, error) {
		return nil, status.Error(codes.PermissionDenied, "no connections in this test")
	}
	log := &dialLog{next: refuse}
	bin := Build(t, "testdata/netplugin").With(pluginsdk.OpenOptions{DialHandler: log.handle})

	_, err := bin.Discover(ctx, pluginsdk.RawConfig{"aws_default": true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), pluginsdk.ErrAmbientCredentials.Error())
	assert.Empty(t, log.seen(), "refusing must not reach for the network, such as a metadata service")
}

// fakeDNS answers for one domain, as a host that resolves only the names a plugin may reach would.
type fakeDNS struct {
	domain string
	asked  []string
}

func (f *fakeDNS) refuse(name string) error {
	return status.Errorf(codes.PermissionDenied, "lookups of %s are not allowed by the plugin's permissions", name)
}

func (f *fakeDNS) LookupHost(_ context.Context, name string) ([]string, error) {
	f.asked = append(f.asked, "host "+name)
	switch name {
	case f.domain:
		return []string{"198.51.100.7", "2001:db8::7"}, nil
	case "missing." + f.domain:
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}
	return nil, f.refuse(name)
}

func (f *fakeDNS) LookupSRV(_ context.Context, service, protocol, name string) (string, []*net.SRV, error) {
	f.asked = append(f.asked, "srv "+service+" "+protocol+" "+name)
	if name != f.domain {
		return "", nil, f.refuse(name)
	}
	return "_mongodb._tcp." + name + ".", []*net.SRV{
		{Target: "shard-00." + name + ".", Port: 27017, Priority: 1, Weight: 10},
		{Target: "shard-01." + name + ".", Port: 27018, Priority: 2, Weight: 20},
	}, nil
}

func (f *fakeDNS) LookupTXT(_ context.Context, name string) ([]string, error) {
	f.asked = append(f.asked, "txt "+name)
	if name != f.domain {
		return nil, f.refuse(name)
	}
	return []string{"authSource=admin&replicaSet=orders"}, nil
}

func TestBrokeredLookupsAreAnsweredByTheHost(t *testing.T) {
	ctx := context.Background()
	refuse := func(context.Context, string, int) (net.Conn, error) {
		return nil, status.Error(codes.PermissionDenied, "no connections in this test")
	}
	// A domain under .invalid never resolves, so the answers can only be the host's.
	dns := &fakeDNS{domain: "cluster0.warehouse.invalid"}
	bin := Build(t, "testdata/netplugin").With(pluginsdk.OpenOptions{DialHandler: refuse, Resolver: dns})

	result, err := bin.Discover(ctx, pluginsdk.RawConfig{"lookup": dns.domain})
	require.NoError(t, err)
	metadata := result.Assets[0].Metadata
	assert.Equal(t, "_mongodb._tcp.cluster0.warehouse.invalid.", metadata["srv_cname"])
	assert.Equal(t, []any{"shard-00.cluster0.warehouse.invalid.:27017 p1 w10", "shard-01.cluster0.warehouse.invalid.:27018 p2 w20"}, metadata["srv"])
	assert.Equal(t, []any{"authSource=admin&replicaSet=orders"}, metadata["txt"])
	assert.Equal(t, []any{"198.51.100.7", "2001:db8::7"}, metadata["addresses"])
	assert.Equal(t, true, metadata["missing_not_found"], "a name that does not exist must read as not found in the plugin")
	assert.Equal(t, []string{
		"srv mongodb tcp cluster0.warehouse.invalid",
		"txt cluster0.warehouse.invalid",
		"host missing.cluster0.warehouse.invalid",
		"host cluster0.warehouse.invalid",
	}, dns.asked)

	// A name the host does not answer for fails with the host's reason.
	_, err = bin.Discover(ctx, pluginsdk.RawConfig{"lookup": "other.warehouse.invalid"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "lookups of other.warehouse.invalid are not allowed")

	// A host that set no resolver answers nothing, and the plugin does not fall back to asking a resolver itself.
	_, err = Build(t, "testdata/netplugin").With(pluginsdk.OpenOptions{DialHandler: refuse}).Discover(ctx, pluginsdk.RawConfig{"lookup": "localhost"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not resolve names")

	// A resolver alone is a mistake: lookups are brokered only together with connections.
	sum, err := pluginsdk.HashBinary(bin.Path)
	require.NoError(t, err)
	_, err = pluginsdk.OpenWithOptions(bin.Path, sum, nil, pluginsdk.OpenOptions{Resolver: dns})
	require.Error(t, err)
}

func TestBrokeredUnixSocketGoesThroughTheHost(t *testing.T) {
	ctx := context.Background()
	// A short directory: socket paths are limited to about a hundred bytes.
	dir, err := os.MkdirTemp("", "sock")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := dir + "/db.sock"
	listener, err := net.Listen("unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(conn, conn); _ = conn.Close() }()
		}
	}()

	refuseTCP := func(context.Context, string, int) (net.Conn, error) {
		return nil, status.Error(codes.PermissionDenied, "no TCP connections in this test")
	}
	permissions := netManifest(t).Permissions
	config := pluginsdk.RawConfig{"socket": "unix:" + path}
	var asked []string
	handler := func(ctx context.Context, socket string) (net.Conn, error) {
		asked = append(asked, socket)
		return AllowUnix(permissions, config)(ctx, socket)
	}
	bin := Build(t, "testdata/netplugin")

	result, err := bin.With(pluginsdk.OpenOptions{DialHandler: refuseTCP, UnixDialHandler: handler}).Discover(ctx, config)
	require.NoError(t, err)
	assert.Equal(t, "over a socket", result.Assets[0].Metadata["socket_echo"])
	assert.Equal(t, "unix", result.Assets[0].Metadata["socket_network"])
	assert.Equal(t, []string{path}, asked)

	// The same socket under a setting the manifest does not name as a network target is refused by the handler.
	other := pluginsdk.RawConfig{"socket": "unix:" + path}
	deny := AllowUnix(permissions, pluginsdk.RawConfig{})
	_, err = bin.With(pluginsdk.OpenOptions{DialHandler: refuseTCP, UnixDialHandler: deny}).Discover(ctx, other)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is not allowed by the plugin's permissions")

	// A host that set no handler for sockets opens none.
	_, err = bin.With(pluginsdk.OpenOptions{DialHandler: refuseTCP}).Discover(ctx, config)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not open Unix sockets")

	// With network access of its own the plugin opens the socket itself.
	result, err = bin.Discover(ctx, config)
	require.NoError(t, err)
	assert.Equal(t, "over a socket", result.Assets[0].Metadata["socket_echo"])
}

// identityServer serves over HTTPS and answers with the subject of the bearer token it was sent, verified as a system that trusts the issuer would for its own origin. It returns its URL, written with host, which is example.com or 127.0.0.1, the origin that is its audience and the certificate to trust.
func identityServer(t *testing.T, issuer *Issuer, host string) (string, string, string) {
	t.Helper()
	var audience string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, isBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !isBearer {
			http.Error(w, "no bearer token", http.StatusUnauthorized)
			return
		}
		claims, err := issuer.Verify(token, audience)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		_, _ = fmt.Fprintf(w, "signed in as %v", claims["sub"]) //nolint:gosec // G705: a test server answering a test client in plain text
	}))
	t.Cleanup(server.Close)
	u, err := url.Parse(server.URL)
	require.NoError(t, err)
	audience = "https://" + host + ":" + u.Port()
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	return audience + "/api", audience, string(caPEM)
}

func TestBrokeredPluginSignsInWithTheHostsIdentityToken(t *testing.T) {
	ctx := context.Background()
	manifest := netManifest(t)
	issuer := NewIssuer(t)
	target, audience, caPEM := identityServer(t, issuer, "example.com")
	config := pluginsdk.RawConfig{"identity_url": target, "ca_pem": caPEM, "audience": audience}
	const subject = "pipeline:orders"

	meta, err := Build(t, "testdata/netplugin").Meta(ctx)
	require.NoError(t, err)
	assert.True(t, meta.HasHostCapability(pluginsdk.HostCapabilityIdentity))
	assert.True(t, meta.Permissions.HasCapability(pluginsdk.CapabilityWorkloadIdentity))

	brokered := func(identity pluginsdk.IdentityHandler) Binary {
		return Build(t, "testdata/netplugin").With(pluginsdk.OpenOptions{DialHandler: loopbackFor(manifest.Permissions, config), IdentityHandler: identity})
	}

	t.Run("the token comes from the host and reaches the system it was minted for", func(t *testing.T) {
		// A minter on the context is what an unsandboxed plugin's token comes from; a sandboxed one must never use it.
		minterCtx := pluginsdk.WithIdentityMinter(ctx, func(context.Context, string) (string, error) {
			t.Error("the host minted a token file for a sandboxed plugin")
			return "", nil
		})
		result, err := brokered(issuer.Handler(subject, audience)).Discover(minterCtx, config)
		require.NoError(t, err)
		metadata := result.Assets[0].Metadata
		assert.Equal(t, true, metadata["brokered"])
		assert.EqualValues(t, http.StatusOK, metadata["identity_status"])
		assert.Equal(t, "signed in as "+subject, metadata["identity_body"])
		assert.Equal(t, 1, issuer.Minted())
	})

	t.Run("a host without an identity handler refuses before the plugin runs", func(t *testing.T) {
		_, err := brokered(nil).Discover(ctx, config)
		require.ErrorIs(t, err, pluginsdk.ErrAmbientCredentials)
	})

	t.Run("a plugin that asks for another audience gets no token", func(t *testing.T) {
		minted := issuer.Minted()
		spoofed := pluginsdk.RawConfig{"identity_url": target, "ca_pem": caPEM, "audience": audience, "spoof_audience": "https://other.example.net"}
		_, err := brokered(issuer.Handler(subject, audience)).Discover(ctx, spoofed)
		require.Error(t, err)
		assert.Contains(t, err.Error(), `refused to mint an identity token for "https://other.example.net"`)
		assert.Equal(t, minted, issuer.Minted())
	})

	t.Run("the token is not sent to another server", func(t *testing.T) {
		other, _, otherCA := identityServer(t, issuer, "example.com")
		elsewhere := pluginsdk.RawConfig{"identity_url": other, "ca_pem": otherCA, "audience": audience}
		bin := Build(t, "testdata/netplugin").With(pluginsdk.OpenOptions{DialHandler: loopbackFor(manifest.Permissions, elsewhere), IdentityHandler: issuer.Handler(subject, audience)})
		_, err := bin.Discover(ctx, elsewhere)
		require.Error(t, err)
		assert.Contains(t, err.Error(), pluginsdk.ErrIdentityTargetMismatch.Error())
	})

	t.Run("a plugin whose manifest does not declare it gets no token", func(t *testing.T) {
		minted := issuer.Minted()
		echoConfig := pluginsdk.RawConfig{"name": "orders", "audience": audience}
		bin := Build(t, "testdata/echoplugin").With(pluginsdk.OpenOptions{DialHandler: loopbackFor(pluginsdk.Permissions{}, echoConfig), IdentityHandler: issuer.Handler(subject, audience)})
		_, err := bin.Discover(ctx, echoConfig)
		require.Error(t, err)
		assert.Contains(t, err.Error(), `add "workload_identity" to permissions.capabilities`)
		assert.Equal(t, minted, issuer.Minted())
	})
}

// The same plugin, run with network access of its own, signs in with the token file the host mints, exactly as before the host could answer a sandboxed plugin.
func TestUnbrokeredPluginStillSignsInWithTheHostsTokenFile(t *testing.T) {
	issuer := NewIssuer(t)
	// Without a host to resolve a name, the plugin is pointed at the server's own address, which its certificate also names.
	target, audience, caPEM := identityServer(t, issuer, "127.0.0.1")
	config := pluginsdk.RawConfig{"identity_url": target, "ca_pem": caPEM, "audience": audience}

	bin := Build(t, "testdata/netplugin")
	_, err := bin.Discover(context.Background(), config)
	require.ErrorIs(t, err, pluginsdk.ErrNoIdentityMinter)

	result, err := bin.Discover(pluginsdk.WithIdentityMinter(context.Background(), issuer.Minter("pipeline:orders")), config)
	require.NoError(t, err)
	metadata := result.Assets[0].Metadata
	assert.Equal(t, false, metadata["brokered"])
	assert.EqualValues(t, http.StatusOK, metadata["identity_status"])
	assert.Equal(t, "signed in as pipeline:orders", metadata["identity_body"])
	assert.Equal(t, 1, issuer.Minted())
}
