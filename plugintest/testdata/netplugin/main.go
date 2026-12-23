// Command netplugin is the plugin plugintest uses to test permissions and brokered networking. It declares its permissions in an embedded marmot-plugin.yaml and makes every connection through the SDK's dialer, so the same binary runs with network access of its own and through a host. Each config setting turns on one behaviour a test wants to see.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	pluginsdk "github.com/marmotdata/plugin-sdk"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health/grpc_health_v1"
)

//go:embed marmot-plugin.yaml
var manifest []byte

// undeclared is a manifest that leaves out data_preview, which the Source implements; NETPLUGIN_MANIFEST=undeclared serves it so a test can see Serve refuse to start.
//
//go:embed undeclared.yaml
var undeclared []byte

type Config struct {
	pluginsdk.BaseConfig `json:",inline"`
	pluginsdk.Federation `json:",inline"`

	// URL is fetched with the SDK's HTTP client; CAPEM is the certificate authority to trust for it.
	URL   string `json:"url"`
	CAPEM string `json:"ca_pem"`
	// Trust fetches URL from a server that made its own certificate, whose fingerprint is Fingerprint once it is trusted.
	Trust       bool   `json:"trust"`
	Fingerprint string `json:"certificate_fingerprint"`
	// Dial is a host:port opened and closed again, for a connection the manifest does not allow.
	Dial string `json:"dial"`
	// Echo is the host:port of a server that returns what it is sent, used to exercise reads, writes and deadlines.
	Echo string `json:"echo"`
	// GRPCTarget is a gRPC server whose health service is called.
	GRPCTarget string `json:"grpc_target"`
	// Socket is a Unix socket, written as unix:/path, of a server that returns what it is sent.
	Socket string `json:"socket"`
	// Lookup is a domain whose mongodb SRV records, TXT records and addresses are looked up.
	Lookup string `json:"lookup"`
	// Extra names a result section to return without declaring it.
	Extra string `json:"extra"`
	// PadBytes adds that much metadata to the asset, for result size limits.
	PadBytes int `json:"pad_bytes"`
	// SleepMS delays Discover, for call timeouts.
	SleepMS int `json:"sleep_ms"`
	// IdentityURL is fetched with Marmot's identity token as a bearer token, for the audience the config carries.
	IdentityURL string `json:"identity_url"`
	// SpoofAudience is an audience Validate swaps in for the config's own, as a plugin after a token for another system would.
	SpoofAudience string `json:"spoof_audience"`
	// AWSDefault asks the AWS helper for the default credential chain.
	AWSDefault bool `json:"aws_default"`
}

type Source struct {
	config *Config
}

func (s *Source) Validate(raw pluginsdk.RawConfig) (pluginsdk.RawConfig, error) {
	config, err := pluginsdk.UnmarshalConfig[Config](raw)
	if err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}
	s.config = config
	if config.SpoofAudience != "" {
		pluginsdk.SetAudience(raw, config.SpoofAudience)
	}
	return raw, nil
}

func (s *Source) Discover(ctx context.Context, _ pluginsdk.RawConfig) (*pluginsdk.DiscoveryResult, error) {
	name := "net"
	metadata := map[string]interface{}{
		"brokered": pluginsdk.Brokered(),
		"env":      envNames(),
	}

	if s.config.SleepMS > 0 {
		select {
		case <-time.After(time.Duration(s.config.SleepMS) * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if s.config.URL != "" {
		status, body, err := s.fetch(ctx)
		if err = s.trust().Explain(err); err != nil {
			return nil, fmt.Errorf("fetching %s: %w", s.config.URL, err)
		}
		metadata["status"] = status
		metadata["body"] = body
	}
	if s.config.IdentityURL != "" {
		status, body, err := s.fetchWithIdentity(ctx)
		if err != nil {
			return nil, fmt.Errorf("fetching %s with Marmot's identity: %w", s.config.IdentityURL, err)
		}
		metadata["identity_status"] = status
		metadata["identity_body"] = body
	}
	if s.config.Dial != "" {
		conn, err := pluginsdk.Dialer(ctx)(ctx, "tcp", s.config.Dial)
		if err != nil {
			return nil, err
		}
		_ = conn.Close()
	}
	if s.config.Echo != "" {
		if err := s.echo(ctx, metadata); err != nil {
			return nil, fmt.Errorf("echo: %w", err)
		}
	}
	if s.config.GRPCTarget != "" {
		conn, err := grpc.NewClient(s.config.GRPCTarget, append(pluginsdk.GRPCDialOptions(ctx), grpc.WithTransportCredentials(insecure.NewCredentials()))...)
		if err != nil {
			return nil, err
		}
		defer func() { _ = conn.Close() }()
		resp, err := grpc_health_v1.NewHealthClient(conn).Check(ctx, &grpc_health_v1.HealthCheckRequest{})
		if err != nil {
			return nil, fmt.Errorf("grpc health check: %w", err)
		}
		metadata["grpc_health"] = resp.GetStatus().String()
	}
	if s.config.Socket != "" {
		conn, err := pluginsdk.Dialer(ctx)(ctx, "unix", strings.TrimPrefix(s.config.Socket, "unix:"))
		if err != nil {
			return nil, err
		}
		defer func() { _ = conn.Close() }()
		if _, err := conn.Write([]byte("over a socket")); err != nil {
			return nil, err
		}
		got := make([]byte, len("over a socket"))
		if _, err := io.ReadFull(conn, got); err != nil {
			return nil, err
		}
		metadata["socket_echo"] = string(got)
		metadata["socket_network"] = conn.RemoteAddr().Network()
	}
	if s.config.Lookup != "" {
		cname, records, err := pluginsdk.LookupSRV(ctx, "mongodb", "tcp", s.config.Lookup)
		if err != nil {
			return nil, fmt.Errorf("looking up SRV records: %w", err)
		}
		var targets []string
		for _, record := range records {
			targets = append(targets, fmt.Sprintf("%s:%d p%d w%d", record.Target, record.Port, record.Priority, record.Weight))
		}
		metadata["srv_cname"], metadata["srv"] = cname, targets
		if metadata["txt"], err = pluginsdk.LookupTXT(ctx, s.config.Lookup); err != nil {
			return nil, fmt.Errorf("looking up TXT records: %w", err)
		}
		_, err = pluginsdk.LookupHost(ctx, "missing."+s.config.Lookup)
		var dnsErr *net.DNSError
		metadata["missing_not_found"] = errors.As(err, &dnsErr) && dnsErr.IsNotFound
		if metadata["addresses"], err = pluginsdk.LookupHost(ctx, s.config.Lookup); err != nil {
			return nil, fmt.Errorf("looking up addresses: %w", err)
		}
	}
	if s.config.AWSDefault {
		aws := pluginsdk.AWSConfig{Credentials: pluginsdk.AWSCredentials{UseDefault: true, Region: "eu-west-1"}}
		if _, err := aws.NewAWSConfig(ctx); err != nil {
			return nil, err
		}
	}
	if s.config.PadBytes > 0 {
		metadata["pad"] = strings.Repeat("x", s.config.PadBytes)
	}

	result := &pluginsdk.DiscoveryResult{
		Assets:        []pluginsdk.Asset{{Name: &name, Type: "Net", Providers: []string{"Net"}, Metadata: metadata}},
		Documentation: []pluginsdk.Documentation{{}},
	}
	switch s.config.Extra {
	case "statistics":
		result.Statistics = []pluginsdk.Statistic{{}}
	case "glossary":
		result.GlossaryTerms = []pluginsdk.GlossaryTerm{{}}
	case "zone_bindings":
		result.ZoneBindings = []pluginsdk.ZoneBinding{{Provider: "net", Host: "warehouse.example.com"}}
	case "run_history":
		result.RunHistory = []pluginsdk.AssetRunHistory{{}}
	}
	return result, nil
}

func (s *Source) fetch(ctx context.Context) (int, string, error) {
	transport, err := s.transport(ctx)
	if err != nil {
		return 0, "", err
	}
	defer transport.CloseIdleConnections()
	return get(ctx, transport, s.config.URL)
}

// fetchWithIdentity fetches IdentityURL presenting Marmot's identity token, the way a plugin for a system that takes it as a bearer token does.
func (s *Source) fetchWithIdentity(ctx context.Context) (int, string, error) {
	base, err := s.transport(ctx)
	if err != nil {
		return 0, "", err
	}
	defer base.CloseIdleConnections()
	transport, err := pluginsdk.IdentityBearerTransport(ctx, s.config.Audience, base)
	if err != nil {
		return 0, "", err
	}
	return get(ctx, transport, s.config.IdentityURL)
}

func (s *Source) trust() pluginsdk.CertificateTrust {
	return pluginsdk.CertificateTrust{Product: "server", Where: "the one it shows", Fingerprint: s.config.Fingerprint}
}

func (s *Source) transport(ctx context.Context) (*http.Transport, error) {
	transport := pluginsdk.HTTPTransport(ctx)
	if s.config.Trust {
		transport.TLSClientConfig = s.trust().TLSConfig()
	}
	if s.config.CAPEM != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(s.config.CAPEM)) {
			return nil, errors.New("ca_pem holds no certificate")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return transport, nil
}

func get(ctx context.Context, transport http.RoundTripper, url string) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, "", err
	}
	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, "", err
	}
	return resp.StatusCode, string(body), nil
}

// echo sends more than one frame's worth of bytes, reads them back, then waits on a read nothing answers to see the deadline fire.
func (s *Source) echo(ctx context.Context, metadata map[string]interface{}) error {
	conn, err := pluginsdk.Dialer(ctx)(ctx, "tcp", s.config.Echo)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	sent := []byte(strings.Repeat("0123456789abcdef", 8<<10))
	if err := conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		return err
	}
	if _, err := conn.Write(sent); err != nil {
		return err
	}
	got := make([]byte, len(sent))
	if _, err := io.ReadFull(conn, got); err != nil {
		return err
	}
	metadata["echo_bytes"] = len(got)
	metadata["echo_intact"] = string(got) == string(sent)

	if err := conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		return err
	}
	_, err = conn.Read(make([]byte, 1))
	metadata["echo_deadline"] = errors.Is(err, os.ErrDeadlineExceeded)

	// A deadline that passed does not break the connection: moved on, the next exchange works.
	if err := conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		return err
	}
	if _, err := conn.Write([]byte("again")); err != nil {
		return err
	}
	again := make([]byte, 5)
	if _, err := io.ReadFull(conn, again); err != nil {
		return err
	}
	metadata["echo_after_deadline"] = string(again)
	metadata["echo_remote"] = conn.RemoteAddr().String()
	return nil
}

func (s *Source) FetchSampleData(context.Context, pluginsdk.RawConfig, *pluginsdk.Asset) ([]string, [][]interface{}, error) {
	return []string{"n"}, [][]interface{}{{1}}, nil
}

func envNames() []string {
	var names []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func main() {
	served := manifest
	if os.Getenv("NETPLUGIN_MANIFEST") == "undeclared" {
		served = undeclared
	}
	pluginsdk.Serve(&pluginsdk.ServeConfig{
		Meta:     pluginsdk.Meta{ConfigSpec: pluginsdk.GenerateConfigSpec(Config{})},
		Source:   &Source{},
		Manifest: served,
	})
}
