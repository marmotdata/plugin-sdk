// Package plugintest helps plugin modules test their own built binary
// end to end, over the same wire protocol the Marmot host uses. Each
// call spawns the plugin process, performs one gRPC call, and kills the
// process again, exactly the host's short-lived process model, so
// tests catch state that leaks between Validate and Discover.
//
//	func TestDiscover(t *testing.T) {
//	    bin := plugintest.Build(t, "..") // plugin main package
//	    result, err := bin.Discover(context.Background(), pluginsdk.RawConfig{...})
//	    ...
//	}
package plugintest

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/hashicorp/go-hclog"
	pluginsdk "github.com/marmotdata/plugin-sdk"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Binary is a built plugin binary under test.
type Binary struct {
	Path string
	// Options are the host options every call opens the plugin with; the zero value is a plain Open. Set DialHandler, for example with Allow, to run the plugin in brokered mode.
	Options pluginsdk.OpenOptions
}

// With returns the binary with opts as its Options.
func (b Binary) With(opts pluginsdk.OpenOptions) Binary {
	b.Options = opts
	return b
}

// Allow returns a DialHandler that opens the connections permissions allow for a plugin running with config and refuses every other with an error naming the host and port, as a host that holds the plugin to its manifest does. Use it to check that a plugin's marmot-plugin.yaml covers what the plugin connects to:
//
//	manifest, _ := pluginsdk.ParseManifest(manifestYAML)
//	bin := plugintest.Build(t, "..").With(pluginsdk.OpenOptions{DialHandler: plugintest.Allow(manifest.Permissions, config)})
//
// It checks names only, except for a host no rule names that an any_public_host rule lets through: that host is resolved and connected to only when every address it has is public, as a real host does before its owner approves a private address. A real host also decides which addresses a named host may resolve to, and confines the process; this handler does neither, so the plugin under test keeps the network access of the test itself.
func Allow(permissions pluginsdk.Permissions, config pluginsdk.RawConfig) pluginsdk.DialHandler {
	return func(ctx context.Context, host string, port int) (net.Conn, error) {
		var dialer net.Dialer
		if permissions.Allows(config, host, port) {
			return dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		}
		refused := status.Errorf(codes.PermissionDenied, "connection to %s:%d is not allowed by the plugin's permissions; add it to permissions.network in marmot-plugin.yaml", host, port)
		if !permissions.AllowsAnyPublicHost(port) {
			return nil, refused
		}
		addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, status.Errorf(codes.Unavailable, "could not resolve %s: %v", host, err)
		}
		if len(addrs) == 0 || slices.ContainsFunc(addrs, func(addr netip.Addr) bool { return !publicAddr(addr) }) {
			return nil, refused
		}
		return dialer.DialContext(ctx, "tcp", netip.AddrPortFrom(addrs[0].Unmap(), uint16(port)).String()) //nolint:gosec // G115: AllowsAnyPublicHost holds only for ports from 1 to 65535
	}
}

// sharedAddressSpace is the carrier-grade NAT range, which is not reachable from the public internet.
var sharedAddressSpace = netip.MustParsePrefix("100.64.0.0/10")

// publicAddr reports whether an address is on the public internet: global unicast, outside the private, shared and loopback ranges.
func publicAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsGlobalUnicast() && !addr.IsPrivate() && !addr.IsLoopback() && !sharedAddressSpace.Contains(addr)
}

// Build compiles the plugin main package in pkgDir into a temporary
// binary and returns it. The binary is removed when the test finishes.
func Build(t testing.TB, pkgDir string) Binary {
	t.Helper()

	out := filepath.Join(t.TempDir(), "plugin-under-test")
	cmd := exec.Command("go", "build", "-o", out, ".")
	cmd.Dir = pkgDir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building plugin binary in %s: %v\n%s", pkgDir, err, output)
	}

	return Binary{Path: out}
}

// Meta launches the binary and returns its metadata.
func (b Binary) Meta(ctx context.Context) (*pluginsdk.Meta, error) {
	process, err := b.open()
	if err != nil {
		return nil, err
	}
	defer process.Kill()

	return process.Source.GetMeta(ctx)
}

// Validate launches the binary and runs Validate over the wire.
func (b Binary) Validate(ctx context.Context, config pluginsdk.RawConfig) (pluginsdk.RawConfig, error) {
	process, err := b.open()
	if err != nil {
		return nil, err
	}
	defer process.Kill()

	return process.Source.Validate(ctx, config)
}

// Discover launches the binary and runs Discover over the wire.
func (b Binary) Discover(ctx context.Context, config pluginsdk.RawConfig) (*pluginsdk.DiscoveryResult, error) {
	process, err := b.open()
	if err != nil {
		return nil, err
	}
	defer process.Kill()

	return process.Source.Discover(ctx, config)
}

// FetchSampleData launches the binary and runs FetchSampleData over the
// wire. Plugins whose Source does not implement DataFetcher fail with
// an Unimplemented gRPC status.
func (b Binary) FetchSampleData(ctx context.Context, config pluginsdk.RawConfig, a *pluginsdk.Asset) ([]string, [][]interface{}, error) {
	process, err := b.open()
	if err != nil {
		return nil, nil, err
	}
	defer process.Kill()

	return process.Source.FetchSampleData(ctx, config, a)
}

// Query launches the binary, plans the statement and then executes it over
// the wire, collecting every streamed chunk. Plugins whose Source does not
// implement Querier fail with an Unimplemented gRPC status.
func (b Binary) Query(ctx context.Context, config pluginsdk.RawConfig, req pluginsdk.QueryRequest) (*pluginsdk.QueryPlan, []pluginsdk.QueryResultChunk, error) {
	process, err := b.open()
	if err != nil {
		return nil, nil, err
	}
	defer process.Kill()

	plan, err := process.Source.PlanQuery(ctx, config, req)
	if err != nil {
		return nil, nil, err
	}

	stream, err := process.Source.ExecuteQuery(ctx, config, req)
	if err != nil {
		return nil, nil, err
	}
	defer stream.Close()

	var chunks []pluginsdk.QueryResultChunk
	for {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return plan, chunks, nil
		}
		if err != nil {
			return nil, nil, err
		}
		chunks = append(chunks, *chunk)
	}
}

// PlanTool launches the binary and plans a tool over the wire.
// Plugins whose Source does not implement Toolset fail with an
// Unimplemented gRPC status.
func (b Binary) PlanTool(ctx context.Context, config pluginsdk.RawConfig, req pluginsdk.ToolRequest) (*pluginsdk.ToolPlan, error) {
	process, err := b.open()
	if err != nil {
		return nil, err
	}
	defer process.Kill()

	return process.Source.PlanTool(ctx, config, req)
}

// ExecuteTool launches the binary and executes a tool over the wire,
// in a process of its own like every other call, so a plugin cannot carry
// anything from its plan to its execution but the precondition.
func (b Binary) ExecuteTool(ctx context.Context, config pluginsdk.RawConfig, req pluginsdk.ToolRequest) (*pluginsdk.ToolResult, error) {
	process, err := b.open()
	if err != nil {
		return nil, err
	}
	defer process.Kill()

	return process.Source.ExecuteTool(ctx, config, req)
}

func (b Binary) open() (*pluginsdk.PluginProcess, error) {
	sum, err := pluginsdk.HashBinary(b.Path)
	if err != nil {
		return nil, err
	}
	return pluginsdk.OpenWithOptions(b.Path, sum, hclog.NewNullLogger(), b.Options)
}

// AllowUnix is Allow for Unix sockets: it opens the sockets permissions allow for a plugin running with config and refuses every other. Set it as OpenOptions.UnixDialHandler beside Allow.
func AllowUnix(permissions pluginsdk.Permissions, config pluginsdk.RawConfig) pluginsdk.UnixDialHandler {
	return func(ctx context.Context, path string) (net.Conn, error) {
		if !permissions.AllowsUnix(config, path) {
			return nil, status.Errorf(codes.PermissionDenied, "connection to the Unix socket %s is not allowed by the plugin's permissions; name the config setting that holds it under permissions.network in marmot-plugin.yaml", path)
		}
		var dialer net.Dialer
		return dialer.DialContext(ctx, "unix", path)
	}
}
