package plugintest

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pluginsdk "github.com/marmotdata/plugin-sdk"
)

func TestCertificateErrorReachesTheHost(t *testing.T) {
	ctx := context.Background()
	var reached atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	bin := Build(t, "testdata/netplugin")

	config := pluginsdk.RawConfig{"url": server.URL, "trust": true}
	_, err := bin.Discover(ctx, config)
	var refusal *pluginsdk.CertificateError
	require.ErrorAs(t, err, &refusal)
	assert.False(t, refusal.Changed)
	assert.Zero(t, reached.Load())

	// A host that fills in what it was given is all it takes.
	config[pluginsdk.CertificateFingerprintField] = refusal.Fingerprint
	_, err = bin.Discover(ctx, config)
	require.NoError(t, err)
	assert.EqualValues(t, 1, reached.Load())
}
