package pluginsdk

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/hashicorp/go-hclog"
	goplugin "github.com/hashicorp/go-plugin"
	"google.golang.org/grpc"
)

// PluginProcess is a handle to a running plugin process, created by the
// Marmot host with Open. Callers must Kill it when done. Discovery hosts
// treat processes as short-lived (open, call, kill) while Marmot keeps
// query-capable processes alive and checks them with Ping.
type PluginProcess struct {
	client   *goplugin.Client
	protocol goplugin.ClientProtocol
	Source   RemoteSource
}

// Open launches the plugin binary at path and connects to it over gRPC. The binary must still hash to sha256sum, which the host records when it first trusts the binary, so a binary swapped on disk afterwards is refused. The connection uses mutual TLS with certificates generated for this process alone, and the plugin inherits the host environment minus MARMOT_ variables, which hold the host's own secrets.
func Open(path string, sha256sum []byte, logger hclog.Logger) (*PluginProcess, error) {
	return OpenWithOptions(path, sha256sum, logger, OpenOptions{})
}

// OpenOptions changes how OpenWithOptions launches and talks to a plugin. The zero value is what Open does.
type OpenOptions struct {
	// Cmd launches the plugin in place of running the binary at path directly, for a host that starts plugins through a launcher of its own, such as one that confines the process before it runs the plugin. The command must end up serving the plugin on its standard output as the binary would. With Cmd set nothing is hashed here, because the path that would be hashed is the launcher's: the host checks the binary itself and hands the launcher exactly what it checked, for example as a file descriptor in ExtraFiles. path then only names the plugin in errors, and sha256sum may be nil.
	Cmd *exec.Cmd
	// Env, when not nil, is the whole environment of the process, in place of the host's environment minus MARMOT_ variables. The handshake variables are added to it.
	Env []string
	// ExtraFiles are passed to the process as file descriptors 3 and up, after any already on Cmd.
	ExtraFiles []*os.File
	// DialHandler, when set, runs the plugin in brokered mode: the process is told through BrokeredNetEnv that it has no network access of its own, and every connection it opens with Dialer, HTTPClient, HTTPTransport or GRPCDialOptions is opened by this handler. Such a plugin is given Marmot's identity only through an IdentityHandler. The plugin must list HostCapabilityBrokeredNet in Meta.HostCapabilities. Setting the handler confines nothing by itself: keeping the process off the network is the launcher's job.
	DialHandler DialHandler
	// UnixDialHandler, when set with DialHandler, opens the Unix sockets a brokered plugin dials. Without it those dials are refused.
	UnixDialHandler UnixDialHandler
	// Resolver, when set with DialHandler, answers the DNS questions a brokered plugin asks with LookupHost, LookupSRV and LookupTXT, for drivers that need more than a connection to a name. Without it those lookups fail in the plugin.
	Resolver Resolver
	// IdentityHandler, when set with DialHandler, answers a brokered plugin's requests for Marmot's identity token, for a config that signs in with it. Without it such a config is refused before the plugin runs.
	IdentityHandler IdentityHandler
	// MaxResultBytes, when positive, caps the size of any one message the plugin sends back, such as a whole discovery result or one chunk of query rows. A larger one fails the call with the gRPC status ResourceExhausted before it is read into memory. Zero leaves it uncapped.
	MaxResultBytes int
	// CallTimeout, when positive, bounds every call to the plugin, from the request to the last byte of its answer, including a streamed query. WatchTrigger is exempt, since a watch runs until the host stops it.
	CallTimeout time.Duration
}

// OpenWithOptions is Open with the launch and limits changed by opts.
func OpenWithOptions(path string, sha256sum []byte, logger hclog.Logger, opts OpenOptions) (*PluginProcess, error) {
	if opts.Cmd == nil && len(sha256sum) != sha256.Size {
		return nil, fmt.Errorf("opening plugin %s: a sha256 checksum is required", path)
	}
	if opts.MaxResultBytes < 0 || opts.CallTimeout < 0 {
		return nil, fmt.Errorf("opening plugin %s: MaxResultBytes and CallTimeout cannot be negative", path)
	}
	if (opts.Resolver != nil || opts.UnixDialHandler != nil || opts.IdentityHandler != nil) && opts.DialHandler == nil {
		return nil, fmt.Errorf("opening plugin %s: a Resolver, UnixDialHandler or IdentityHandler needs a DialHandler", path)
	}
	if logger == nil {
		logger = hclog.NewNullLogger()
	}

	cmd := opts.Cmd
	var secure *goplugin.SecureConfig
	if cmd == nil {
		cmd = exec.Command(path)
		cmd.Env = pluginEnv(os.Environ())
		secure = &goplugin.SecureConfig{Checksum: sha256sum, Hash: sha256.New()}
	}
	if opts.Env != nil {
		cmd.Env = append([]string{}, opts.Env...)
	}
	if opts.DialHandler != nil {
		cmd.Env = append(cmd.Env, BrokeredNetEnv+"="+brokeredNetValue)
	}
	cmd.ExtraFiles = append(cmd.ExtraFiles, opts.ExtraFiles...)

	var dialOptions []grpc.DialOption
	if opts.MaxResultBytes > 0 {
		// go-plugin lifts gRPC's receive limit entirely; options given here are applied after its own, so this one wins.
		dialOptions = append(dialOptions, grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(opts.MaxResultBytes)))
	}

	client := goplugin.NewClient(&goplugin.ClientConfig{
		HandshakeConfig: Handshake,
		Plugins: map[string]goplugin.Plugin{
			PluginSetName: &sourcePlugin{dialHandler: opts.DialHandler, dialUnix: opts.UnixDialHandler, resolver: opts.Resolver, identity: opts.IdentityHandler},
		},
		Cmd:              cmd,
		SkipHostEnv:      true,
		SecureConfig:     secure,
		AutoMTLS:         true,
		AllowedProtocols: []goplugin.Protocol{goplugin.ProtocolGRPC},
		Logger:           logger,
		GRPCDialOptions:  dialOptions,
		// Multiplexing carries the host's network service over the connection the plugin already has, so a confined plugin needs no second socket. It is left off otherwise, which keeps plugins built with an older go-plugin working.
		GRPCBrokerMultiplex: opts.DialHandler != nil,
	})

	rpcClient, err := client.Client()
	if err != nil {
		client.Kill()
		return nil, fmt.Errorf("connecting to plugin %s: %w", path, err)
	}

	raw, err := rpcClient.Dispense(PluginSetName)
	if err != nil {
		client.Kill()
		return nil, fmt.Errorf("dispensing source from plugin %s: %w", path, err)
	}

	source, ok := raw.(RemoteSource)
	if !ok {
		client.Kill()
		return nil, fmt.Errorf("plugin %s does not implement the source protocol", path)
	}
	if opts.CallTimeout > 0 {
		source = &timedSource{RemoteSource: source, timeout: opts.CallTimeout}
	}

	return &PluginProcess{client: client, protocol: rpcClient, Source: source}, nil
}

// timedSource bounds every call but WatchTrigger with a timeout.
type timedSource struct {
	RemoteSource
	timeout time.Duration
}

func (s *timedSource) GetMeta(ctx context.Context) (*Meta, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	return s.RemoteSource.GetMeta(ctx)
}

func (s *timedSource) Validate(ctx context.Context, config RawConfig) (RawConfig, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	return s.RemoteSource.Validate(ctx, config)
}

func (s *timedSource) Discover(ctx context.Context, config RawConfig) (*DiscoveryResult, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	return s.RemoteSource.Discover(ctx, config)
}

func (s *timedSource) FetchSampleData(ctx context.Context, config RawConfig, a *Asset) ([]string, [][]any, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	return s.RemoteSource.FetchSampleData(ctx, config, a)
}

func (s *timedSource) PlanQuery(ctx context.Context, config RawConfig, req QueryRequest) (*QueryPlan, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	return s.RemoteSource.PlanQuery(ctx, config, req)
}

func (s *timedSource) PlanTool(ctx context.Context, config RawConfig, req ToolRequest) (*ToolPlan, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	return s.RemoteSource.PlanTool(ctx, config, req)
}

func (s *timedSource) ExecuteTool(ctx context.Context, config RawConfig, req ToolRequest) (*ToolResult, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	return s.RemoteSource.ExecuteTool(ctx, config, req)
}

// ExecuteQuery keeps the timeout running for as long as the stream is read and releases it when the stream is closed.
func (s *timedSource) ExecuteQuery(ctx context.Context, config RawConfig, req QueryRequest) (QueryStream, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	stream, err := s.RemoteSource.ExecuteQuery(ctx, config, req)
	if err != nil {
		cancel()
		return nil, err
	}
	return &timedQueryStream{QueryStream: stream, cancel: cancel}, nil
}

type timedQueryStream struct {
	QueryStream
	cancel context.CancelFunc
}

func (s *timedQueryStream) Close() error {
	defer s.cancel()
	return s.QueryStream.Close()
}

// Kill terminates the plugin process.
func (p *PluginProcess) Kill() {
	p.client.Kill()
}

// Ping checks that the plugin process is still alive and serving.
func (p *PluginProcess) Ping() error {
	return p.protocol.Ping()
}

// Exited reports whether the plugin process has terminated.
func (p *PluginProcess) Exited() bool {
	return p.client.Exited()
}

// HashBinary returns the sha256 of the plugin binary at path, for passing to Open.
func HashBinary(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("opening plugin binary: %w", err)
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, fmt.Errorf("hashing plugin binary: %w", err)
	}
	return h.Sum(nil), nil
}

// pluginEnv drops MARMOT_ variables from env: they configure the host, such as its encryption key and database, and a plugin has no business reading them.
func pluginEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, "MARMOT_") {
			out = append(out, kv)
		}
	}
	return out
}
