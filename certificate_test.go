package pluginsdk

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// homeServer serves with a certificate it made itself, followed by the extra ones in the chain it shows, and counts the requests that reach it.
func homeServer(t *testing.T, until time.Time, extra ...[]byte) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "pve"}, DNSNames: []string{"pve.home.example"}, NotBefore: until.Add(-48 * time.Hour), NotAfter: until}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	reached := new(atomic.Int32)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: append([][]byte{der}, extra...), PrivateKey: key}}}
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	return server, reached
}

func trusting(fingerprint string) CertificateTrust {
	return CertificateTrust{Product: "Proxmox", Where: "the one Proxmox shows under System", Fingerprint: fingerprint}
}

func fetch(trust CertificateTrust, url string) error {
	transport := HTTPTransport(context.Background())
	transport.TLSClientConfig = trust.TLSConfig()
	defer transport.CloseIdleConnections()
	resp, err := (&http.Client{Transport: transport}).Get(url)
	if err != nil {
		return trust.Explain(err)
	}
	return resp.Body.Close()
}

func TestCertificateTrust(t *testing.T) {
	for name, until := range map[string]time.Time{"self-made": time.Now().Add(time.Hour), "self-made and expired": time.Now().Add(-time.Hour)} {
		server, reached := homeServer(t, until)

		var refusal *CertificateError
		require.ErrorAs(t, fetch(trusting(""), server.URL), &refusal, name)
		assert.False(t, refusal.Changed)
		assert.Contains(t, refusal.Error(), refusal.Fingerprint)
		assert.Contains(t, refusal.Error(), "that this is your Proxmox")
		assert.Contains(t, refusal.Error(), "compare it with the one Proxmox shows under System")
		assert.Zero(t, reached.Load(), "nothing is sent before the certificate is trusted")

		// What the person is shown is what makes it work, in any of the forms they may paste.
		for _, text := range []string{refusal.Fingerprint, strings.ToLower(strings.ReplaceAll(refusal.Fingerprint, ":", ""))} {
			require.NoError(t, fetch(trusting(text), server.URL), name)
		}
		assert.EqualValues(t, 2, reached.Load())
	}
}

func TestCertificateThatChanged(t *testing.T) {
	trusted, _ := homeServer(t, time.Now().Add(time.Hour))
	// Certificates are public, so another server can show the trusted one behind its own.
	server, reached := homeServer(t, time.Now().Add(time.Hour), trusted.Certificate().Raw)

	var refusal *CertificateError
	require.ErrorAs(t, fetch(trusting(fingerprintOf(trusted.Certificate())), server.URL), &refusal)
	assert.True(t, refusal.Changed)
	assert.Equal(t, fingerprintOf(server.Certificate()), refusal.Fingerprint)
	assert.Equal(t, "Proxmox", refusal.Product)
	assert.Equal(t, "the one Proxmox shows under System", refusal.Where)
	assert.Contains(t, refusal.Error(), "is not the one you trusted")
	assert.Contains(t, refusal.Error(), "something else may be answering in its place")

	// Something that is no fingerprint trusts nothing.
	for _, text := range []string{" ", "yes", strings.Repeat("ab", 20)} {
		require.Error(t, fetch(trusting(text), server.URL), text)
	}
	assert.Zero(t, reached.Load())
}

func TestCertificateTrustOnAResumedConnection(t *testing.T) {
	server, reached := homeServer(t, time.Now().Add(time.Hour))
	cache := tls.NewLRUClientSessionCache(1)
	dial := func(trust CertificateTrust) (bool, error) {
		conf := trust.TLSConfig()
		conf.ServerName, conf.ClientSessionCache = "pve.home.example", cache
		conn, err := tls.Dial("tcp", server.Listener.Addr().String(), conf)
		if err != nil {
			return false, err
		}
		defer func() { _ = conn.Close() }()
		_, err = fmt.Fprint(conn, "GET / HTTP/1.1\r\nHost: pve.home.example\r\nConnection: close\r\n\r\n")
		require.NoError(t, err)
		// The server hands out the session with its answer.
		_, err = io.ReadAll(conn)
		require.NoError(t, err)
		return conn.ConnectionState().DidResume, nil
	}
	right := trusting(fingerprintOf(server.Certificate()))
	_, err := dial(right)
	require.NoError(t, err)
	resumed, err := dial(right)
	require.NoError(t, err)
	require.True(t, resumed, "the test needs a connection that can be resumed")

	_, err = dial(trusting(strings.Repeat("ab", 32)))
	var refusal *CertificateError
	require.ErrorAs(t, err, &refusal)
	assert.EqualValues(t, 2, reached.Load())
}

func TestCertificateTrustLeavesTheUsualChecksOn(t *testing.T) {
	conf := trusting("").TLSConfig()
	assert.False(t, conf.InsecureSkipVerify)
	assert.Nil(t, conf.VerifyConnection)

	refused := errors.New("connection refused")
	assert.Equal(t, refused, trusting("").Explain(refused))
	assert.NoError(t, trusting("").Explain(nil))
}

func TestParseFingerprint(t *testing.T) {
	want := strings.TrimSuffix(strings.Repeat("AB:", 32), ":")
	for _, text := range []string{want, strings.ToLower(want), strings.Repeat("ab", 32), "sha256 Fingerprint=" + want, " " + want + "\n"} {
		got, err := ParseFingerprint(text)
		require.NoError(t, err, text)
		assert.Equal(t, want, got)
	}
	_, err := ParseFingerprint(strings.Repeat("ab", 20))
	require.ErrorContains(t, err, "SHA-1")
	for _, text := range []string{"", "yes", strings.Repeat("ab", 31), strings.Repeat("ab", 33), strings.Repeat("zz", 32)} {
		_, err := ParseFingerprint(text)
		require.ErrorContains(t, err, "64 characters", text)
	}
}

func TestCertificateErrorOnTheWire(t *testing.T) {
	print := strings.TrimSuffix(strings.Repeat("AB:", 32), ":")
	for _, changed := range []bool{false, true} {
		sent := &CertificateError{Message: "not trusted", Fingerprint: print, Changed: changed, Product: "Proxmox", Where: "the one it shows"}
		assert.Equal(t, codes.Unauthenticated, status.Code(sent))
		var got *CertificateError
		require.ErrorAs(t, certificateFromStatus(status.Convert(fmt.Errorf("reading nodes: %w", sent)).Err()), &got)
		assert.Equal(t, &CertificateError{Message: "reading nodes: not trusted", Fingerprint: print, Changed: changed, Product: "Proxmox", Where: "the one it shows"}, got)
	}

	require.NoError(t, certificateFromStatus(nil))
	broken := (&CertificateError{Fingerprint: "yes"}).GRPCStatus().Err()
	foreign, err := status.New(codes.Unauthenticated, "no").WithDetails(&errdetails.ErrorInfo{Reason: certificateReason, Domain: "example.com"})
	require.NoError(t, err)
	for _, err := range []error{errors.New("no"), status.Error(codes.Unauthenticated, "no"), broken, foreign.Err()} {
		assert.Equal(t, err, certificateFromStatus(err))
	}
}
