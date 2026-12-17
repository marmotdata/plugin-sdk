package pluginsdk

import (
	"context"

	goplugin "github.com/hashicorp/go-plugin"
	"google.golang.org/grpc"

	"github.com/marmotdata/plugin-sdk/proto"
)

// ProtocolVersion is the Marmot plugin protocol version. Bump it on
// breaking changes to the wire protocol; the go-plugin handshake
// rejects plugins built against a different version. A new optional RPC
// is not one: an older plugin answers it with UNIMPLEMENTED and an older
// host never calls it, and the Supports flags in Meta say which is which.
const ProtocolVersion = 1

// PluginSetName is the key under which the source plugin is registered
// in the go-plugin plugin map.
const PluginSetName = "source"

// Handshake is the shared handshake config between the Marmot host and
// its plugins. The magic cookie is not a security measure; it only
// prevents plugin binaries from being executed as normal CLIs by
// mistake.
var Handshake = goplugin.HandshakeConfig{
	ProtocolVersion:  ProtocolVersion,
	MagicCookieKey:   "MARMOT_PLUGIN",
	MagicCookieValue: "8b1c9e2f4a7d4e6b9c3f5a8d2e7b1c4f",
}

// RemoteSource is the host-facing view of a plugin process. It mirrors
// Source but is context-aware and exposes the plugin's metadata.
// FetchSampleData, PlanQuery, ExecuteQuery, PlanTool and ExecuteTool
// fail with an Unimplemented gRPC status when the plugin's Source does not
// implement the matching optional interface; hosts should check
// Meta.SupportsDataPreview, Meta.SupportsQuery and Meta.SupportsTools
// before calling them, and Meta.SupportsTriggers before WatchTrigger. A
// request that fails CheckToolRequest or ValidateTriggerParams in the
// plugin fails with InvalidArgument.
type RemoteSource interface {
	GetMeta(ctx context.Context) (*Meta, error)
	Validate(ctx context.Context, config RawConfig) (RawConfig, error)
	Discover(ctx context.Context, config RawConfig) (*DiscoveryResult, error)
	FetchSampleData(ctx context.Context, config RawConfig, a *Asset) ([]string, [][]any, error)
	PlanQuery(ctx context.Context, config RawConfig, req QueryRequest) (*QueryPlan, error)
	ExecuteQuery(ctx context.Context, config RawConfig, req QueryRequest) (QueryStream, error)
	PlanTool(ctx context.Context, config RawConfig, req ToolRequest) (*ToolPlan, error)
	ExecuteTool(ctx context.Context, config RawConfig, req ToolRequest) (*ToolResult, error)
	WatchTrigger(ctx context.Context, config RawConfig, trigger string, params map[string]any) (TriggerStream, error)
}

// QueryStream delivers ExecuteQuery result chunks to the host. Recv
// returns io.EOF when the query has produced its final chunk.
type QueryStream interface {
	Recv() (*QueryResultChunk, error)
	Close() error
}

// sourcePlugin implements go-plugin's GRPCPlugin for the Source service.
// On the plugin side meta and source are set; on the host side both are
// nil and only GRPCClient is used.
type sourcePlugin struct {
	goplugin.NetRPCUnsupportedPlugin
	meta   Meta
	source Source
	// dialHandler is set on the host side when the plugin runs without network access of its own.
	dialHandler DialHandler
	dialUnix    UnixDialHandler
	resolver    Resolver
	identity    IdentityHandler
}

func (p *sourcePlugin) GRPCServer(broker *goplugin.GRPCBroker, s *grpc.Server) error {
	setBroker(broker)
	setServedPermissions(p.meta.Permissions)
	proto.RegisterSourceServer(s, &grpcServer{meta: p.meta, source: p.source})
	return nil
}

func (p *sourcePlugin) GRPCClient(ctx context.Context, broker *goplugin.GRPCBroker, c *grpc.ClientConn) (any, error) {
	if p.dialHandler != nil {
		go broker.AcceptAndServe(hostServiceID, func(opts []grpc.ServerOption) *grpc.Server {
			server := grpc.NewServer(opts...)
			proto.RegisterHostServer(server, &hostServer{dial: p.dialHandler, dialUnix: p.dialUnix, resolver: p.resolver, identity: p.identity})
			return server
		})
	}
	return &grpcClient{client: proto.NewSourceClient(c), brokered: p.dialHandler != nil, identity: p.identity != nil}, nil
}
