package pluginsdk

import (
	"context"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	goplugin "github.com/hashicorp/go-plugin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/stats"

	"github.com/marmotdata/plugin-sdk/proto"
)

const (
	// hostWatchInterval is how often a plugin checks that its host is still there.
	hostWatchInterval = time.Second
	// hostGoneGrace is how long the calls in flight have to return once the host is gone and their contexts are cancelled.
	hostGoneGrace = 5 * time.Second
	// hostGoneExit is how long the plugin's main function then has to return before the process is ended for it.
	hostGoneExit = 2 * time.Second
	// protocolVersionsEnv is set by every go-plugin host and by nobody starting a plugin by hand.
	protocolVersionsEnv = "PLUGIN_PROTOCOL_VERSIONS"
	// shutdownMethod is go-plugin's own call asking a plugin to stop.
	shutdownMethod = "/plugin.GRPCController/Shutdown"
)

// hostWatch ends a plugin whose host died without killing it. A go-plugin host reads the plugin's standard output and standard error through two pipes and holds their read ends until it has reaped the plugin, so the kernel closes both when the host dies, however it dies. The plugin stops once neither pipe has a reader and no gRPC connection is open. A host that is paused, busy or silent keeps all of them open, so time never counts against it, and a connection from another process that attached to the plugin keeps it running.
type hostWatch struct {
	pipes  []*os.File
	server *grpc.Server
	conns  atomic.Int64
	calls  atomic.Int64
	// shutdown is set when the host asks the plugin to stop, which it does by calling it.
	shutdown atomic.Bool

	drainOnce sync.Once
	deadline  time.Time
}

// newHostWatch returns nil when the plugin was not started by a go-plugin host or its output does not go to pipes, because nothing then says whether the host is alive. It must run before go-plugin replaces os.Stdout and os.Stderr.
func newHostWatch() *hostWatch {
	if !canWatchPipes || os.Getenv(protocolVersionsEnv) == "" {
		return nil
	}
	pipes := []*os.File{os.Stdout, os.Stderr}
	for _, f := range pipes {
		if info, err := f.Stat(); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
			return nil
		}
	}
	// Go ends a process that writes to a standard output or error nobody reads, which would cut off a call that logs while it is being cancelled. With the signal caught the write fails instead, and unlike an ignored signal this is not passed on to the plugin's own child processes.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	return &hostWatch{pipes: pipes}
}

// newServer is a goplugin.ServeConfig.GRPCServer that also starts the watch.
func (w *hostWatch) newServer(opts []grpc.ServerOption) *grpc.Server {
	opts = append(opts, grpc.StatsHandler(w), grpc.ChainUnaryInterceptor(w.countUnary), grpc.ChainStreamInterceptor(w.countStream))
	w.server = goplugin.DefaultGRPCServer(opts)
	go w.run()
	return w.server
}

func (w *hostWatch) run() {
	for !w.hostGone() {
		time.Sleep(hostWatchInterval)
	}
	w.drain()
	time.AfterFunc(hostGoneExit, func() { os.Exit(1) })
	// Serve returns once the server stops, as it does when a host shuts the plugin down, so the socket file is removed and main returns.
	w.server.Stop()
}

// drain gives the calls in flight until the grace period ends to return. gRPC cancelled their contexts when the host's connection closed.
func (w *hostWatch) drain() {
	w.drainOnce.Do(func() { w.deadline = time.Now().Add(hostGoneGrace) })
	for w.calls.Load() > 0 && time.Now().Before(w.deadline) {
		time.Sleep(20 * time.Millisecond)
	}
}

// served runs once go-plugin has stopped serving. A brokered plugin's only connection carries everything, so go-plugin stops as soon as the host is gone, with calls still in flight; a host that asked the plugin to stop waits for nothing.
func (w *hostWatch) served() {
	if !w.shutdown.Load() {
		w.drain()
	}
}

func (w *hostWatch) hostGone() bool {
	for _, f := range w.pipes {
		if !pipeHasNoReader(f) {
			return false
		}
	}
	return w.conns.Load() == 0
}

// isSourceCall leaves out go-plugin's own streams, which stay open for as long as the connection does.
func isSourceCall(method string) bool {
	return strings.HasPrefix(method, "/"+proto.Source_ServiceDesc.ServiceName+"/")
}

func (w *hostWatch) countUnary(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	switch {
	case isSourceCall(info.FullMethod):
		w.calls.Add(1)
		defer w.calls.Add(-1)
	case info.FullMethod == shutdownMethod:
		w.shutdown.Store(true)
	}
	return handler(ctx, req)
}

func (w *hostWatch) countStream(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	if isSourceCall(info.FullMethod) {
		w.calls.Add(1)
		defer w.calls.Add(-1)
	}
	return handler(srv, stream)
}

// HandleConn counts the open connections; the other methods only complete stats.Handler.
func (w *hostWatch) HandleConn(_ context.Context, s stats.ConnStats) {
	switch s.(type) {
	case *stats.ConnBegin:
		w.conns.Add(1)
	case *stats.ConnEnd:
		w.conns.Add(-1)
	}
}

func (w *hostWatch) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context { return ctx }
func (w *hostWatch) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context   { return ctx }
func (w *hostWatch) HandleRPC(context.Context, stats.RPCStats)                         {}
