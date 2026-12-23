package plugintest

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pluginsdk "github.com/marmotdata/plugin-sdk"
)

// A changed certificate reaches the host as changed, and an unreadable setting as an error that offers nothing.
func TestAttackChangedReachesTheHost(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("a request arrived") }))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	bin := Build(t, "testdata/netplugin")
	discover := func(print string) error {
		_, err := bin.Discover(context.Background(), pluginsdk.RawConfig{"url": server.URL, "trust": true, pluginsdk.CertificateFingerprintField: print})
		return err
	}
	var refusal *pluginsdk.CertificateError
	err := discover(strings.Repeat("ab", 32))
	require.ErrorAs(t, err, &refusal)
	assert.True(t, refusal.Changed)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
	assert.Contains(t, err.Error(), "fetching")

	err = discover("nonsense")
	require.Error(t, err)
	assert.NotErrorAs(t, err, &refusal)
}
