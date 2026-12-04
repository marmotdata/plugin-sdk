package pluginsdk

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/marmotdata/plugin-sdk/proto"
)

// refuser refuses every config with the error it holds.
type refuser struct{ err error }

func (r refuser) Validate(RawConfig) (RawConfig, error) { return nil, r.err }

func (refuser) Discover(context.Context, RawConfig) (*DiscoveryResult, error) {
	return &DiscoveryResult{}, nil
}

// validateOverWire calls Validate through a real gRPC connection, as the
// host calls a plugin process.
func validateOverWire(t *testing.T, err error) error {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	proto.RegisterSourceServer(server, &grpcServer{source: refuser{err: err}})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	conn, dialErr := grpc.NewClient("passthrough:///plugin",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, dialErr)
	t.Cleanup(func() { _ = conn.Close() })

	_, got := (&grpcClient{client: proto.NewSourceClient(conn)}).Validate(context.Background(), RawConfig{})
	return got
}

// A plugin's field-level refusal reaches the host field by field, so the
// form can highlight the setting.
func TestValidateKeepsFieldErrorsOverTheWire(t *testing.T) {
	err := validateOverWire(t, ValidationErrors{Errors: []ValidationError{
		{Field: "host", Message: "host is required to sign in with Marmot's identity"},
	}})
	var verrs ValidationErrors
	require.ErrorAs(t, err, &verrs)
	assert.Equal(t, []ValidationError{{Field: "host", Message: "host is required to sign in with Marmot's identity"}}, verrs.Errors)
}

// Any other refusal keeps the plugin's words and drops gRPC's wrapper.
func TestValidateDropsTheRPCWrapper(t *testing.T) {
	err := validateOverWire(t, errors.New("token is required when host is set"))
	require.Error(t, err)
	assert.Equal(t, "token is required when host is set", err.Error())
}
