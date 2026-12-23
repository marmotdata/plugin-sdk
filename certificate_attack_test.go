package pluginsdk

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func clientOf(trust CertificateTrust, edit func(*http.Transport)) *http.Client {
	transport := HTTPTransport(context.Background())
	transport.TLSClientConfig = trust.TLSConfig()
	if edit != nil {
		edit(transport)
	}
	return &http.Client{Transport: transport, Timeout: 10 * time.Second}
}

// Resumption in TLS 1.2 goes another way through crypto/tls than in 1.3.
func TestAttackResumedTLS12(t *testing.T) {
	server, reached := homeServer(t, time.Now().Add(time.Hour))
	cache := tls.NewLRUClientSessionCache(4)
	dial := func(trust CertificateTrust) (bool, error) {
		conf := trust.TLSConfig()
		conf.ServerName, conf.ClientSessionCache, conf.MaxVersion = "pve", cache, tls.VersionTLS12
		conn, err := tls.Dial("tcp", server.Listener.Addr().String(), conf)
		if err != nil {
			return false, err
		}
		defer func() { _ = conn.Close() }()
		_, _ = fmt.Fprint(conn, "GET / HTTP/1.1\r\nHost: pve\r\nConnection: close\r\n\r\n")
		_, _ = io.ReadAll(conn)
		return conn.ConnectionState().DidResume, nil
	}
	right := trusting(fingerprintOf(server.Certificate()))
	_, err := dial(right)
	require.NoError(t, err)
	resumed, err := dial(right)
	require.NoError(t, err)
	require.True(t, resumed)
	for _, print := range []string{strings.Repeat("ab", 32), " ", "yes"} {
		_, err = dial(trusting(print))
		require.Error(t, err, print)
	}
	// Without a fingerprint the usual checks hold on a session someone else opened.
	_, err = dial(trusting(""))
	require.Error(t, err)
	assert.EqualValues(t, 2, reached.Load())
}

func TestAttackHTTP2AndClones(t *testing.T) {
	var reached atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	server.EnableHTTP2 = true
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	resp, err := clientOf(trusting(fingerprintOf(server.Certificate())), nil).Get(server.URL)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, 2, resp.ProtoMajor)

	trust := trusting(strings.Repeat("ab", 32))
	conf := trust.TLSConfig()
	// What is changed after TLSConfig changes nothing.
	trust.Fingerprint = fingerprintOf(server.Certificate())
	for _, c := range []*tls.Config{conf, conf.Clone()} {
		_, err = clientOf(trust, func(tr *http.Transport) { tr.TLSClientConfig = c }).Get(server.URL)
		require.Error(t, err)
	}
	assert.EqualValues(t, 1, reached.Load())
}

// A second server that redirects elsewhere gets nothing, and the one it points at has to be the trusted one too.
func TestAttackRedirectToAnother(t *testing.T) {
	other, reached := homeServer(t, time.Now().Add(time.Hour))
	first := httptest.NewUnstartedServer(http.RedirectHandler(other.URL, http.StatusFound))
	first.Config.ErrorLog = log.New(io.Discard, "", 0)
	first.StartTLS()
	defer first.Close()
	_, err := clientOf(trusting(fingerprintOf(first.Certificate())), nil).Get(first.URL)
	require.Error(t, err)
	assert.Zero(t, reached.Load())
}

// net/http uses the same settings for a proxy that is itself reached over TLS.
func TestAttackProxyOverTLS(t *testing.T) {
	target, reached := homeServer(t, time.Now().Add(time.Hour))
	proxy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up, err := net.Dial("tcp", r.Host) //nolint:gosec // G704: a proxy goes where it is asked to
		if err != nil {
			return
		}
		w.WriteHeader(http.StatusOK)
		down, _, _ := w.(http.Hijacker).Hijack()
		go func() { _, _ = io.Copy(up, down) }()
		_, _ = io.Copy(down, up)
	}))
	proxy.Config.ErrorLog = log.New(io.Discard, "", 0)
	proxy.StartTLS()
	defer proxy.Close()
	at, _ := url.Parse(proxy.URL)
	throughProxy := func(tr *http.Transport) { tr.Proxy = http.ProxyURL(at) }

	_, err := clientOf(trusting(fingerprintOf(proxy.Certificate())), throughProxy).Get(target.URL)
	require.Error(t, err, "the proxy's certificate is no pass for what is behind it")
	assert.Zero(t, reached.Load())

	var refusal *CertificateError
	trust := trusting("")
	_, err = clientOf(trust, throughProxy).Get(target.URL)
	require.ErrorAs(t, trust.Explain(err), &refusal)
	t.Logf("shown fingerprint is the proxy's: %v", refusal.Fingerprint == fingerprintOf(proxy.Certificate()))
}

// The certificate is renewed while a run is on. What was sent before was sent, and no sentence may deny it.
func TestAttackCertificateChangesHalfWay(t *testing.T) {
	first, reached := homeServer(t, time.Now().Add(time.Hour))
	second, _ := homeServer(t, time.Now().Add(time.Hour))
	trust := trusting(fingerprintOf(first.Certificate()))
	client := clientOf(trust, func(tr *http.Transport) {
		tr.DisableKeepAlives = true
		dial := tr.DialContext
		tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			to := first
			if reached.Load() > 0 {
				to = second
			}
			return dial(ctx, network, to.Listener.Addr().String())
		}
	})
	resp, err := client.Post(first.URL+"/shutdown", "text/plain", nil)
	require.NoError(t, err)
	_ = resp.Body.Close()
	_, err = client.Get(first.URL + "/task")
	require.Error(t, err)
	require.EqualValues(t, 1, reached.Load())
	assert.NotContains(t, trust.Explain(err).Error(), "before it sent anything", "one request had been sent")
}

// A trusted certificate stands in the settings, so whatever is not trusted now is a change, whichever check found it.
func TestAttackExplainKnowsThatOneWasTrusted(t *testing.T) {
	server, _ := homeServer(t, time.Now().Add(time.Hour))
	_, err := clientOf(trusting(""), nil).Get(server.URL)
	var refusal *CertificateError
	require.ErrorAs(t, trusting(strings.Repeat("ab", 32)).Explain(fmt.Errorf("opening the socket: %w", err)), &refusal)
	assert.True(t, refusal.Changed)
}

func TestAttackExplainLeavesTheRest(t *testing.T) {
	trust := trusting(strings.Repeat("ab", 32))
	plain := httptest.NewServer(http.NotFoundHandler())
	defer plain.Close()
	_, err := clientOf(trust, nil).Get(strings.Replace(plain.URL, "http:", "https:", 1))
	require.Error(t, err)
	assert.Equal(t, err, trust.Explain(err), "no TLS at all is no certificate that changed")
	for _, err := range []error{context.Canceled, io.EOF, errors.New("x509: certificate signed by unknown authority"), status.Error(codes.Unauthenticated, "bad token")} {
		assert.Equal(t, err, trust.Explain(err))
	}
	_, err = clientOf(trusting("nonsense"), nil).Get(func() string { s, _ := homeServer(t, time.Now().Add(time.Hour)); return s.URL }())
	var refusal *CertificateError
	assert.False(t, errors.As(trusting("nonsense").Explain(err), &refusal))
	assert.ErrorContains(t, err, "64 characters")
}

// What a plugin sends is never better than what it says: a wrong fingerprint, an odd message and joined errors.
func TestAttackHostileWire(t *testing.T) {
	good := strings.Repeat("ab", 32)
	for name, print := range map[string]string{"markup": "<b>AB</b>", "empty": "", "too long": strings.Repeat("ab", 5000), "sha1": strings.Repeat("ab", 20)} {
		err := status.Convert(&CertificateError{Message: "m", Fingerprint: print}).Err()
		assert.Equal(t, err, certificateFromStatus(err), name)
	}
	var got *CertificateError
	require.ErrorAs(t, certificateFromStatus(status.Convert(errors.Join(errors.New("one"), &CertificateError{Fingerprint: good, Changed: true})).Err()), &got)
	assert.True(t, got.Changed)
	assert.Equal(t, codes.Unauthenticated, status.Code(got))
	require.ErrorAs(t, certificateFromStatus(fmt.Errorf("discovering: %w", status.Convert(&CertificateError{Message: "m", Fingerprint: good, Changed: true}).Err())), &got)
	assert.True(t, got.Changed)
}
