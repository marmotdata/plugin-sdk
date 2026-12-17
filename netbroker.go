package pluginsdk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	// A plugin the host runs without a filesystem has no time zone database and no system certificate pool, so both travel in the binary. Each is only used when the system has none.
	_ "time/tzdata"

	goplugin "github.com/hashicorp/go-plugin"
	_ "golang.org/x/crypto/x509roots/fallback"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/resolver"
	"google.golang.org/grpc/status"

	"github.com/marmotdata/plugin-sdk/proto"
)

// BrokeredNetEnv is the environment variable a host sets to "brokered" for a plugin process that has no network access of its own. Such a plugin reaches the network only through the host, which checks every connection against the permissions the plugin declared; Dialer, HTTPClient, HTTPTransport and GRPCDialOptions do that for it.
const BrokeredNetEnv = "MARMOT_PLUGIN_NET"

const brokeredNetValue = "brokered"

// hostServiceID is the go-plugin broker id the host serves the Host service on. Nothing else in the protocol uses the broker, so one fixed id is enough.
const hostServiceID uint32 = 1

// netFrameSize is the most payload one frame carries.
const netFrameSize = 32 << 10

// brokeredCloseGrace is how long a closed connection waits for the host to end the stream before it is cut.
const brokeredCloseGrace = 5 * time.Second

// Brokered reports whether this plugin process reaches the network through the host. Plugin code rarely needs it: the helpers in this file choose the right path themselves.
func Brokered() bool {
	return os.Getenv(BrokeredNetEnv) == brokeredNetValue
}

// ErrAmbientCredentials is returned by the credential helpers in a plugin the host runs sandboxed (see Brokered) when the config asks for credentials from the machine the plugin runs on: a default credential chain, an instance metadata service, a profile, or Marmot's own identity.
var ErrAmbientCredentials = errors.New("a plugin that runs sandboxed gets credentials only from its own configuration")

func ambientCredentials(detail string) error {
	return fmt.Errorf("%w: %s", ErrAmbientCredentials, detail)
}

// hostLink is the plugin's connection to the Host service, opened on first use and kept for the life of the process.
var hostLink struct {
	mu     sync.Mutex
	broker *goplugin.GRPCBroker
	client proto.HostClient
}

// setBroker records the go-plugin broker of this plugin process.
func setBroker(broker *goplugin.GRPCBroker) {
	hostLink.mu.Lock()
	defer hostLink.mu.Unlock()
	hostLink.broker, hostLink.client = broker, nil
}

func hostClient() (proto.HostClient, error) {
	hostLink.mu.Lock()
	defer hostLink.mu.Unlock()
	if hostLink.client != nil {
		return hostLink.client, nil
	}
	if hostLink.broker == nil {
		return nil, errors.New("this plugin has no network access of its own and no connection to a host to dial through")
	}
	conn, err := hostLink.broker.Dial(hostServiceID)
	if err != nil {
		return nil, fmt.Errorf("connecting to the host's network service: %w", err)
	}
	hostLink.client = proto.NewHostClient(conn)
	return hostLink.client, nil
}

// DialFunc has the signature of net.Dialer.DialContext, which most clients and drivers accept as their dialer.
type DialFunc func(ctx context.Context, network, address string) (net.Conn, error)

var stdlibDialer = &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}

// Dialer returns the function a plugin opens its TCP and Unix socket connections with. In a plugin that runs with network access of its own it is the standard library's dialer. In a brokered one (see Brokered) each connection is opened by the host, which is given the host name as written and resolves it itself; TLS still runs end to end inside the plugin. Pass the context of the call the connections are for.
//
//	pool.ConnConfig.DialFunc = pluginsdk.Dialer(ctx)
func Dialer(ctx context.Context) DialFunc {
	_ = ctx // reserved, so a host can later tell which call a connection belongs to
	if !Brokered() {
		return stdlibDialer.DialContext
	}
	return brokeredDial
}

// HTTPTransport returns a transport with the standard library's defaults whose connections go through Dialer. A brokered plugin uses no proxy: the host decides the route.
func HTTPTransport(ctx context.Context) *http.Transport {
	transport := &http.Transport{
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
	}
	transport.DialContext = Dialer(ctx)
	if Brokered() {
		transport.Proxy = nil
	} else if transport.Proxy == nil {
		transport.Proxy = http.ProxyFromEnvironment
	}
	return transport
}

// HTTPClient returns an HTTP client on HTTPTransport. Use it, or the transport, for every request a plugin makes, and hand it to the SDKs of the systems the plugin reads.
func HTTPClient(ctx context.Context) *http.Client {
	return &http.Client{Transport: HTTPTransport(ctx)}
}

// GRPCDialOptions returns the options a plugin adds when it opens a gRPC client, so the client connects through Dialer. They are empty in a plugin with network access of its own. In a brokered one they also stop gRPC resolving the target's name itself, since only the host can.
//
//	conn, err := grpc.NewClient(target, append(pluginsdk.GRPCDialOptions(ctx), grpc.WithTransportCredentials(creds))...)
func GRPCDialOptions(ctx context.Context) []grpc.DialOption {
	if !Brokered() {
		return nil
	}
	dial := Dialer(ctx)
	return []grpc.DialOption{
		grpc.WithResolvers(unresolvedBuilder{}),
		grpc.WithContextDialer(func(ctx context.Context, address string) (net.Conn, error) {
			return dial(ctx, "tcp", address)
		}),
	}
}

// unresolvedBuilder stands in for gRPC's DNS resolver on one client and hands the target to the dialer as written.
type unresolvedBuilder struct{}

func (unresolvedBuilder) Scheme() string { return "dns" }

func (unresolvedBuilder) Build(target resolver.Target, cc resolver.ClientConn, _ resolver.BuildOptions) (resolver.Resolver, error) {
	address := target.Endpoint()
	if _, _, err := net.SplitHostPort(address); err != nil {
		address = net.JoinHostPort(address, "443")
	}
	if err := cc.UpdateState(resolver.State{Addresses: []resolver.Address{{Addr: address}}}); err != nil {
		return nil, err
	}
	return unresolved{}, nil
}

type unresolved struct{}

func (unresolved) ResolveNow(resolver.ResolveNowOptions) {}
func (unresolved) Close()                                {}

// brokeredDial opens a TCP connection through the host.
func brokeredDial(ctx context.Context, network, address string) (net.Conn, error) {
	var remote net.Addr = brokeredAddr(address)
	if network == "unix" {
		remote = &net.UnixAddr{Name: address, Net: "unix"}
	}
	fail := func(err error) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Net: network, Addr: remote, Err: err}
	}
	first := &proto.NetFrame{}
	switch network {
	case "tcp", "tcp4", "tcp6":
		host, portText, err := net.SplitHostPort(address)
		if err != nil {
			return fail(err)
		}
		port, err := strconv.ParseUint(portText, 10, 16)
		if err != nil || port == 0 || host == "" {
			return fail(fmt.Errorf("%q is not a host and a numeric port", address))
		}
		first.Host, first.Port = host, uint32(port)
	case "unix":
		if !filepath.IsAbs(address) {
			return fail(fmt.Errorf("%q is not the absolute path of a Unix socket", address))
		}
		first.Unix = address
	default:
		return fail(fmt.Errorf("only TCP and Unix socket connections can be opened through the host, not %q", network))
	}
	client, err := hostClient()
	if err != nil {
		return fail(err)
	}

	// The stream outlives the dial, so it gets a context of its own; the caller's context only bounds the time it takes to connect.
	streamCtx, cancel := context.WithCancel(context.Background())
	stopWatching := context.AfterFunc(ctx, cancel)
	stream, err := client.Dial(streamCtx)
	if err == nil {
		err = stream.Send(first)
	}
	if err == nil {
		// The host's first frame says the connection is open; a refusal ends the stream with a status instead.
		_, err = stream.Recv()
	}
	if !stopWatching() && err == nil {
		err = context.Cause(ctx)
	}
	if err != nil {
		cancel()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fail(ctxErr)
		}
		return fail(streamError(err))
	}

	conn := &brokeredConn{
		stream:    stream,
		cancel:    cancel,
		remote:    remote,
		network:   network,
		in:        make(chan []byte),
		out:       make(chan []byte),
		closed:    make(chan struct{}),
		writeDone: make(chan struct{}),
		readDL:    newConnDeadline(),
		writeDL:   newConnDeadline(),
	}
	go conn.readLoop()
	go conn.writeLoop()
	return conn, nil
}

// streamError turns the status a Dial stream ended with into the plain reason the host gave, which is what a person reading the plugin's error needs.
func streamError(err error) error {
	if errors.Is(err, io.EOF) {
		return io.EOF
	}
	st, ok := status.FromError(err)
	if !ok {
		return err
	}
	if st.Code() == codes.Unimplemented {
		return errors.New("the host does not open connections for this plugin")
	}
	return errors.New(st.Message())
}

type brokeredAddr string

func (brokeredAddr) Network() string  { return "tcp" }
func (a brokeredAddr) String() string { return string(a) }

// connDeadline is a deadline that can be moved while a read or write waits on it.
type connDeadline struct {
	mu      sync.Mutex
	timer   *time.Timer
	expired chan struct{}
}

func newConnDeadline() *connDeadline {
	return &connDeadline{expired: make(chan struct{})}
}

func (d *connDeadline) set(t time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.timer != nil && !d.timer.Stop() {
		// The timer fired and its function closes the channel or already has; wait for it by taking a fresh channel below.
		<-d.expired
	}
	d.timer = nil
	select {
	case <-d.expired:
		d.expired = make(chan struct{})
	default:
	}
	if t.IsZero() {
		return
	}
	expired := d.expired
	if wait := time.Until(t); wait > 0 {
		d.timer = time.AfterFunc(wait, func() { close(expired) })
		return
	}
	close(expired)
}

func (d *connDeadline) wait() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.expired
}

func isDone(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// brokeredConn is a TCP connection the host holds for the plugin, carried over one Dial stream.
type brokeredConn struct {
	stream proto.Host_DialClient
	cancel context.CancelFunc
	remote net.Addr
	// network is the network the caller dialled, for the errors of the connection.
	network string

	readMu sync.Mutex
	buf    []byte
	in     chan []byte

	writeMu   sync.Mutex
	out       chan []byte
	writeDone chan struct{}

	errMu sync.Mutex
	err   error

	closeOnce sync.Once
	closed    chan struct{}

	readDL  *connDeadline
	writeDL *connDeadline
}

func (c *brokeredConn) setErr(err error) {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	if c.err == nil {
		c.err = err
	}
}

func (c *brokeredConn) streamErr() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	if c.err == nil {
		return io.ErrClosedPipe
	}
	return c.err
}

// readLoop moves frames from the host to Read until the stream ends, which is also what releases the stream after Close.
func (c *brokeredConn) readLoop() {
	defer c.cancel()
	defer close(c.in)
	for {
		frame, err := c.stream.Recv()
		if err != nil {
			c.setErr(streamError(err))
			return
		}
		if len(frame.Data) == 0 {
			continue
		}
		select {
		case c.in <- frame.Data:
		case <-c.closed:
		}
	}
}

// writeLoop sends what Write hands it, then tells the host the plugin is done once the connection is closed.
func (c *brokeredConn) writeLoop() {
	defer close(c.writeDone)
	for {
		select {
		case chunk := <-c.out:
			if err := c.stream.Send(&proto.NetFrame{Data: chunk}); err != nil {
				// The reason is on the receiving side of the stream; Send only says that it ended.
				return
			}
		case <-c.closed:
			_ = c.stream.CloseSend()
			return
		}
	}
}

func (c *brokeredConn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	if len(c.buf) == 0 {
		if isDone(c.closed) {
			return 0, c.opError("read", net.ErrClosed)
		}
		if isDone(c.readDL.wait()) {
			return 0, c.opError("read", os.ErrDeadlineExceeded)
		}
		select {
		case data, ok := <-c.in:
			if !ok {
				if err := c.streamErr(); !errors.Is(err, io.EOF) {
					return 0, c.opError("read", err)
				}
				return 0, io.EOF
			}
			c.buf = data
		case <-c.readDL.wait():
			return 0, c.opError("read", os.ErrDeadlineExceeded)
		case <-c.closed:
			return 0, c.opError("read", net.ErrClosed)
		}
	}
	n := copy(p, c.buf)
	c.buf = c.buf[n:]
	return n, nil
}

func (c *brokeredConn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	written := 0
	for len(p) > 0 {
		if isDone(c.closed) {
			return written, c.opError("write", net.ErrClosed)
		}
		if isDone(c.writeDL.wait()) {
			return written, c.opError("write", os.ErrDeadlineExceeded)
		}
		n := min(len(p), netFrameSize)
		// The caller may reuse p as soon as Write returns, and the frame is sent after that.
		chunk := append([]byte(nil), p[:n]...)
		select {
		case c.out <- chunk:
			written += n
			p = p[n:]
		case <-c.writeDone:
			err := c.streamErr()
			if errors.Is(err, io.EOF) {
				err = io.ErrClosedPipe
			}
			return written, c.opError("write", err)
		case <-c.writeDL.wait():
			return written, c.opError("write", os.ErrDeadlineExceeded)
		case <-c.closed:
			return written, c.opError("write", net.ErrClosed)
		}
	}
	return written, nil
}

// Close ends the connection. What was written is still delivered: the host is told the plugin is done and closes the remote end, and only a host that does not answer is cut off.
func (c *brokeredConn) Close() error {
	c.closeOnce.Do(func() {
		close(c.closed)
		time.AfterFunc(brokeredCloseGrace, c.cancel)
	})
	return nil
}

func (c *brokeredConn) opError(op string, err error) error {
	return &net.OpError{Op: op, Net: c.network, Addr: c.remote, Err: err}
}

func (c *brokeredConn) LocalAddr() net.Addr  { return brokeredAddr("plugin") }
func (c *brokeredConn) RemoteAddr() net.Addr { return c.remote }

func (c *brokeredConn) SetDeadline(t time.Time) error {
	c.readDL.set(t)
	c.writeDL.set(t)
	return nil
}

func (c *brokeredConn) SetReadDeadline(t time.Time) error {
	c.readDL.set(t)
	return nil
}

func (c *brokeredConn) SetWriteDeadline(t time.Time) error {
	c.writeDL.set(t)
	return nil
}

// LookupHost returns the addresses of name, as net.Resolver.LookupHost does. In a brokered plugin the host answers, for the names it allows. Most plugins never need it: Dialer takes names, and the host resolves them when it connects.
func LookupHost(ctx context.Context, name string) ([]string, error) {
	if !Brokered() {
		return net.DefaultResolver.LookupHost(ctx, name)
	}
	resp, err := brokeredResolve(ctx, &proto.ResolveRequest{Kind: resolveHost, Name: name})
	if err != nil {
		return nil, err
	}
	return resp.GetAddresses(), nil
}

// LookupSRV returns the SRV records of a service, as net.Resolver.LookupSRV does: the question is _service._proto.name, or name as written when service and proto are both empty. In a brokered plugin the host answers. Use it for drivers that find their servers through SRV records, such as a mongodb+srv address, and connect to the targets with Dialer.
func LookupSRV(ctx context.Context, service, protocol, name string) (string, []*net.SRV, error) {
	if !Brokered() {
		return net.DefaultResolver.LookupSRV(ctx, service, protocol, name)
	}
	resp, err := brokeredResolve(ctx, &proto.ResolveRequest{Kind: resolveSRV, Name: name, Service: service, Protocol: protocol})
	if err != nil {
		return "", nil, err
	}
	records := make([]*net.SRV, 0, len(resp.GetSrv()))
	for _, record := range resp.GetSrv() {
		if record.GetPort() > 65535 || record.GetPriority() > 65535 || record.GetWeight() > 65535 {
			return "", nil, &net.DNSError{Err: "the host returned an SRV record that is out of range", Name: name}
		}
		records = append(records, &net.SRV{Target: record.GetTarget(), Port: uint16(record.GetPort()), Priority: uint16(record.GetPriority()), Weight: uint16(record.GetWeight())}) //nolint:gosec // G115: each value was checked against 65535 on the line above
	}
	return resp.GetCname(), records, nil
}

// LookupTXT returns the TXT records of name, as net.Resolver.LookupTXT does. In a brokered plugin the host answers.
func LookupTXT(ctx context.Context, name string) ([]string, error) {
	if !Brokered() {
		return net.DefaultResolver.LookupTXT(ctx, name)
	}
	resp, err := brokeredResolve(ctx, &proto.ResolveRequest{Kind: resolveTXT, Name: name})
	if err != nil {
		return nil, err
	}
	return resp.GetTxt(), nil
}

const (
	resolveHost = "host"
	resolveSRV  = "srv"
	resolveTXT  = "txt"
)

func brokeredResolve(ctx context.Context, req *proto.ResolveRequest) (*proto.ResolveResponse, error) {
	client, err := hostClient()
	if err == nil {
		var resp *proto.ResolveResponse
		if resp, err = client.Resolve(ctx, req); err == nil {
			return resp, nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		} else if st, ok := status.FromError(err); ok {
			err = errors.New(st.Message())
			if st.Code() == codes.Unimplemented {
				err = errors.New("the host does not resolve names for this plugin")
			}
			return nil, &net.DNSError{Err: err.Error(), Name: req.GetName(), IsNotFound: st.Code() == codes.NotFound}
		}
	}
	return nil, &net.DNSError{Err: err.Error(), Name: req.GetName()}
}

// Resolver answers DNS questions on behalf of a plugin the host runs without network access. Its methods are those of net.Resolver. Like a DialHandler it decides everything: which names it answers for and which addresses it gives out. An answer is not permission to connect, since every connection still goes through the DialHandler. The text of a returned error is sent to the plugin; a *net.DNSError with IsNotFound set reaches the plugin as not found.
type Resolver interface {
	LookupHost(ctx context.Context, name string) ([]string, error)
	LookupSRV(ctx context.Context, service, protocol, name string) (string, []*net.SRV, error)
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

func (h *hostServer) Resolve(ctx context.Context, req *proto.ResolveRequest) (*proto.ResolveResponse, error) {
	if h.resolver == nil {
		return nil, status.Error(codes.Unimplemented, "the host does not resolve names for this plugin")
	}
	if req.GetName() == "" || len(req.GetName()) > 253 {
		return nil, status.Error(codes.InvalidArgument, "a lookup needs a name")
	}
	resp := &proto.ResolveResponse{}
	var err error
	switch req.GetKind() {
	case resolveHost:
		resp.Addresses, err = h.resolver.LookupHost(ctx, req.GetName())
	case resolveTXT:
		resp.Txt, err = h.resolver.LookupTXT(ctx, req.GetName())
	case resolveSRV:
		var records []*net.SRV
		resp.Cname, records, err = h.resolver.LookupSRV(ctx, req.GetService(), req.GetProtocol(), req.GetName())
		for _, record := range records {
			resp.Srv = append(resp.Srv, &proto.SRVRecord{Target: record.Target, Port: uint32(record.Port), Priority: uint32(record.Priority), Weight: uint32(record.Weight)})
		}
	default:
		return nil, status.Errorf(codes.InvalidArgument, "%q is not a kind of lookup", req.GetKind())
	}
	if err != nil {
		if _, isStatus := status.FromError(err); isStatus {
			return nil, err
		}
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return nil, status.Error(codes.NotFound, dnsErr.Err)
		}
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	return resp, nil
}

// DialHandler opens one TCP connection on behalf of a plugin the host runs without network access. host is what the plugin asked for, as it wrote it: usually a DNS name, which the handler resolves and checks itself. Whatever the handler allows is the plugin's whole reach, so it decides everything: which hosts and ports, which addresses a name may resolve to, and how much may flow. The text of a returned error is sent to the plugin; return a gRPC status error to choose its code.
type DialHandler func(ctx context.Context, host string, port int) (net.Conn, error)

// UnixDialHandler opens one connection to a Unix socket on the host's machine on behalf of a plugin the host runs without network access, for systems that listen on one, such as a local PostgreSQL. path is absolute and cleaned, and is otherwise what the plugin asked for: the handler resolves links and decides whether the socket may be reached. Errors reach the plugin as a DialHandler's do.
type UnixDialHandler func(ctx context.Context, path string) (net.Conn, error)

// hostServer runs in the host and serves the Host service to one plugin process.
type hostServer struct {
	proto.UnimplementedHostServer
	dial     DialHandler
	dialUnix UnixDialHandler
	resolver Resolver
	identity IdentityHandler
}

// IdentityHandler mints a Marmot identity token on behalf of a plugin the host runs without network access, which asks for one when the config of a call signs in with Marmot's identity. audience is what the plugin asked for and is not to be trusted: the handler mints only for the audience it derives itself from the config of the call (DeriveAudience) and refuses any other. The text of a returned error is sent to the plugin; return a gRPC status error to choose its code.
type IdentityHandler func(ctx context.Context, audience string) (string, error)

// maxAudienceSize bounds the audience a plugin may ask a token for.
const maxAudienceSize = 2048

func (h *hostServer) IdentityToken(ctx context.Context, req *proto.IdentityTokenRequest) (*proto.IdentityTokenResponse, error) {
	if h.identity == nil {
		return nil, status.Error(codes.Unimplemented, "the host gives this plugin no identity token")
	}
	if req.GetAudience() == "" || len(req.GetAudience()) > maxAudienceSize {
		return nil, status.Error(codes.InvalidArgument, "an identity token needs an audience")
	}
	token, err := h.identity(ctx, req.GetAudience())
	if err != nil {
		if _, isStatus := status.FromError(err); isStatus {
			return nil, err
		}
		return nil, status.Error(codes.PermissionDenied, err.Error())
	}
	return &proto.IdentityTokenResponse{Token: token}, nil
}

// brokeredIdentityToken asks the host for a Marmot identity token for audience. It is the minter of a plugin that runs without network access.
func brokeredIdentityToken(ctx context.Context, audience string) (string, error) {
	client, err := hostClient()
	if err != nil {
		return "", err
	}
	resp, err := client.IdentityToken(ctx, &proto.IdentityTokenRequest{Audience: audience})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		if st, ok := status.FromError(err); ok {
			if st.Code() == codes.Unimplemented {
				return "", ambientCredentials("this Marmot gives sandboxed plugins no identity token, so sign in with credentials from the plugin's own settings")
			}
			return "", errors.New(st.Message())
		}
		return "", err
	}
	if resp.GetToken() == "" {
		return "", errors.New("the host answered with an empty identity token")
	}
	return resp.GetToken(), nil
}

func (h *hostServer) Dial(stream proto.Host_DialServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	var conn net.Conn
	switch {
	case len(first.GetData()) > 0:
		return status.Error(codes.InvalidArgument, "the first frame of a dial carries no data")
	case first.GetUnix() != "":
		// Only a socket file can be asked for: a relative path would depend on the host's working directory, and a name starting with "@" or a zero byte is an abstract socket on Linux.
		if first.GetHost() != "" || first.GetPort() != 0 || !filepath.IsAbs(first.GetUnix()) || strings.ContainsRune(first.GetUnix(), 0) {
			return status.Error(codes.InvalidArgument, "a dial to a Unix socket names its absolute path and nothing else")
		}
		if h.dialUnix == nil {
			return status.Error(codes.PermissionDenied, "the host does not open Unix sockets for this plugin")
		}
		conn, err = h.dialUnix(stream.Context(), filepath.Clean(first.GetUnix()))
	case first.GetHost() == "" || first.GetPort() == 0 || first.GetPort() > 65535:
		return status.Error(codes.InvalidArgument, "the first frame of a dial names a host and a port, or a Unix socket")
	default:
		conn, err = h.dial(stream.Context(), first.GetHost(), int(first.GetPort()))
	}
	if err != nil {
		if _, isStatus := status.FromError(err); isStatus {
			return err
		}
		return status.Error(codes.Unavailable, err.Error())
	}
	defer func() { _ = conn.Close() }()
	if err := stream.Send(&proto.NetFrame{}); err != nil {
		return err
	}

	go func() {
		// The plugin closing its side, or the stream ending for any reason, closes the remote end, which also ends the copy below.
		defer func() { _ = conn.Close() }()
		for {
			frame, err := stream.Recv()
			if err != nil {
				return
			}
			if _, err := conn.Write(frame.GetData()); err != nil {
				return
			}
		}
	}()

	buf := make([]byte, netFrameSize)
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			if sendErr := stream.Send(&proto.NetFrame{Data: append([]byte(nil), buf[:n]...)}); sendErr != nil {
				return sendErr
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			if _, isStatus := status.FromError(err); isStatus {
				return err
			}
			return status.Error(codes.Unavailable, err.Error())
		}
	}
}
