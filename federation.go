package pluginsdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// Helpers for a plugin whose system takes Marmot's identity token itself
// rather than through a cloud's token service: as a bearer token on each
// request (FederationBearer), as a client assertion at an OAuth token
// endpoint (FederationClientAssertion), or swapped for the system's own
// token through an OAuth token exchange (FederationTokenExchange).
//
// Each takes the config's audience, which the host derived from the
// address the token is sent to (DeriveAudience), and refuses to send the
// token anywhere else, so a request redirected or built from another
// setting never carries a token to a server it was not minted for.
//
// In a plugin the host runs sandboxed (see Brokered) the helpers work the same when its manifest declares the workload_identity capability: the token comes from the host, which mints it only for the audience it derives from the config, and the requests leave through the host. Without the capability each helper fails with ErrAmbientCredentials.

// ErrIdentityTargetMismatch is returned when a request or a token endpoint
// is not at the origin the identity token's audience names.
var ErrIdentityTargetMismatch = errors.New("marmot's identity token is only sent to the server its audience names")

// IdentityBearerTransport returns a transport that sends the call's Marmot
// identity token as "Authorization: Bearer <token>" on every request to the
// audience's origin, read afresh each time so a long call follows the
// host's refreshes. A request to any other origin fails with
// ErrIdentityTargetMismatch. A nil base uses http.DefaultTransport, or HTTPTransport in a plugin the host runs sandboxed.
func IdentityBearerTransport(ctx context.Context, audience string, base http.RoundTripper) (http.RoundTripper, error) {
	return IdentityHeaderTransport(ctx, audience, "Authorization", "Bearer ", base)
}

// IdentityHeaderTransport is IdentityBearerTransport for a system that
// takes the token in a header of its own, such as Grafana's
// X-JWT-Assertion, with prefix before it ("" for the bare token).
func IdentityHeaderTransport(ctx context.Context, audience, header, prefix string, base http.RoundTripper) (http.RoundTripper, error) {
	path, ok := IdentityTokenFile(ctx)
	if !ok {
		return nil, noIdentityToken()
	}
	origin, err := Origin(audience)
	if err != nil {
		return nil, fmt.Errorf("%w: the audience %q is not a server's address", ErrIdentityTargetMismatch, audience)
	}
	if base == nil {
		base = http.DefaultTransport
		if Brokered() {
			// A sandboxed plugin has no network of its own, so the default is the transport that goes through the host.
			base = HTTPTransport(ctx)
		}
	}
	return &identityTransport{
		token:  func() (string, error) { return IdentityToken(WithIdentityTokenFile(context.Background(), path)) },
		origin: origin, header: header, prefix: prefix, base: base,
	}, nil
}

type identityTransport struct {
	token          func() (string, error)
	origin         string
	header, prefix string
	base           http.RoundTripper
}

func (t *identityTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if got, err := Origin(req.URL.String()); err != nil || got != t.origin {
		closeBody(req)
		return nil, fmt.Errorf("%w: %s is not %s", ErrIdentityTargetMismatch, req.URL.Redacted(), t.origin)
	}
	token, err := t.token()
	if err != nil {
		closeBody(req)
		return nil, err
	}
	// A RoundTripper must not change the request it was given.
	out := req.Clone(req.Context())
	out.Header.Set(t.header, t.prefix+token)
	return t.base.RoundTrip(out)
}

func closeBody(req *http.Request) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
}

// OAuth parameter values for the token endpoint helpers.
const (
	grantClientCredentials = "client_credentials"
	grantTokenExchange     = "urn:ietf:params:oauth:grant-type:token-exchange"        //nolint:gosec // G101: an OAuth URN, not a credential
	assertionTypeJWTBearer = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer" //nolint:gosec // G101: an OAuth URN, not a credential
	// TokenTypeJWT is the subject token type of Marmot's identity token in
	// a token exchange.
	TokenTypeJWT = "urn:ietf:params:oauth:token-type:jwt" //nolint:gosec // G101: an OAuth URN, not a credential
	// TokenTypeAccessToken is the requested token type most systems issue.
	TokenTypeAccessToken = "urn:ietf:params:oauth:token-type:access_token" //nolint:gosec // G101: an OAuth URN, not a credential
)

// ClientAssertionConfig is an OAuth client that authenticates with Marmot's
// identity token as its client assertion (RFC 7523), using the client
// credentials grant.
type ClientAssertionConfig struct {
	// Audience is the config's audience; TokenURL must be at its origin.
	Audience string
	// TokenURL is the system's OAuth token endpoint.
	TokenURL string
	// ClientID names the client, when the system wants one besides the
	// assertion's subject.
	ClientID string
	Scopes   []string
	// Params are any further form parameters the system needs.
	Params url.Values
	// HTTPClient sends the request; nil uses http.DefaultClient.
	HTTPClient *http.Client
}

// IdentityClientAssertion returns a token source for the system's own
// access tokens, each fetched with the current identity token as the
// client assertion and reused until shortly before it expires.
func IdentityClientAssertion(ctx context.Context, c ClientAssertionConfig) (oauth2.TokenSource, error) {
	form := url.Values{"grant_type": {grantClientCredentials}, "client_assertion_type": {assertionTypeJWTBearer}}
	if c.ClientID != "" {
		form.Set("client_id", c.ClientID)
	}
	if len(c.Scopes) > 0 {
		form.Set("scope", strings.Join(c.Scopes, " "))
	}
	return identityTokenSource(ctx, c.Audience, c.TokenURL, c.HTTPClient, form, c.Params, "client_assertion")
}

// TokenExchangeConfig swaps Marmot's identity token for the system's own
// token through an OAuth token exchange (RFC 8693).
type TokenExchangeConfig struct {
	// Audience is the config's audience; TokenURL must be at its origin.
	Audience string
	// TokenURL is the system's OAuth token endpoint.
	TokenURL string
	// ClientID names the client or the identity to act as, when the system
	// wants one, such as a Databricks service principal's application id.
	ClientID string
	Scopes   []string
	// RequestedTokenType is the token type to ask for; empty asks for none.
	RequestedTokenType string
	// Resource and TargetAudience name what the issued token is for, when
	// the system wants them (the resource and audience parameters).
	Resource       string
	TargetAudience string
	// Params are any further form parameters the system needs.
	Params url.Values
	// HTTPClient sends the request; nil uses http.DefaultClient.
	HTTPClient *http.Client
}

// IdentityTokenExchange returns a token source for the system's own access
// tokens, each swapped for the current identity token and reused until
// shortly before it expires.
func IdentityTokenExchange(ctx context.Context, c TokenExchangeConfig) (oauth2.TokenSource, error) {
	form := url.Values{"grant_type": {grantTokenExchange}, "subject_token_type": {TokenTypeJWT}}
	for name, value := range map[string]string{
		"client_id": c.ClientID, "requested_token_type": c.RequestedTokenType,
		"resource": c.Resource, "audience": c.TargetAudience, "scope": strings.Join(c.Scopes, " "),
	} {
		if value != "" {
			form.Set(name, value)
		}
	}
	return identityTokenSource(ctx, c.Audience, c.TokenURL, c.HTTPClient, form, c.Params, "subject_token")
}

// identityTokenSource posts form, with extra and the identity token as
// tokenParam, to tokenURL for each new token.
func identityTokenSource(ctx context.Context, audience, tokenURL string, client *http.Client, form, extra url.Values, tokenParam string) (oauth2.TokenSource, error) {
	path, ok := IdentityTokenFile(ctx)
	if !ok {
		return nil, noIdentityToken()
	}
	want, err := Origin(audience)
	if err != nil {
		return nil, fmt.Errorf("%w: the audience %q is not a server's address", ErrIdentityTargetMismatch, audience)
	}
	if got, err := Origin(tokenURL); err != nil || got != want {
		return nil, fmt.Errorf("%w: the token endpoint %q is not at %s", ErrIdentityTargetMismatch, tokenURL, want)
	}
	for name, values := range extra {
		form[name] = append([]string(nil), values...)
	}
	if client == nil {
		client = http.DefaultClient
		if Brokered() {
			client = HTTPClient(ctx)
		}
	}
	// The token endpoint answers once; a redirect would carry the form,
	// and the identity token in it, to wherever it points.
	noRedirects := *client
	noRedirects.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return oauth2.ReuseTokenSource(nil, &endpointSource{
		ctx: context.WithoutCancel(ctx), path: path, tokenURL: tokenURL, client: &noRedirects, form: form, tokenParam: tokenParam,
	}), nil
}

type endpointSource struct {
	ctx        context.Context
	path       string
	tokenURL   string
	client     *http.Client
	form       url.Values
	tokenParam string
}

// maxTokenResponse caps how much of a token endpoint's answer is read.
const maxTokenResponse = 1 << 20

func (s *endpointSource) Token() (*oauth2.Token, error) {
	subject, err := IdentityToken(WithIdentityTokenFile(s.ctx, s.path))
	if err != nil {
		return nil, err
	}
	form := url.Values{}
	for name, values := range s.form {
		form[name] = values
	}
	form.Set(s.tokenParam, subject)
	req, err := http.NewRequestWithContext(s.ctx, http.MethodPost, s.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("building the token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("requesting a token from %s: %w", s.tokenURL, err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxTokenResponse))
	if err != nil {
		return nil, fmt.Errorf("reading the token response: %w", err)
	}
	var answer struct {
		AccessToken      string      `json:"access_token"`
		TokenType        string      `json:"token_type"`
		ExpiresIn        json.Number `json:"expires_in"`
		Error            string      `json:"error"`
		ErrorDescription string      `json:"error_description"`
	}
	mediaType, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if mediaType == "application/json" || len(body) > 0 && body[0] == '{' {
		_ = json.Unmarshal(body, &answer)
	}
	if res.StatusCode != http.StatusOK || answer.AccessToken == "" {
		reason := answer.Error
		if answer.ErrorDescription != "" {
			reason += ": " + answer.ErrorDescription
		}
		if reason == "" {
			reason = "no access token in the response"
		}
		return nil, fmt.Errorf("the token endpoint %s refused Marmot's identity (%s): %s", s.tokenURL, res.Status, reason)
	}
	// A token exchange may say N_A for a token that is not an OAuth access
	// token; it is still sent as a bearer token.
	tokenType := answer.TokenType
	if strings.EqualFold(tokenType, "N_A") {
		tokenType = "Bearer"
	}
	token := &oauth2.Token{AccessToken: answer.AccessToken, TokenType: tokenType}
	if seconds, err := answer.ExpiresIn.Int64(); err == nil && seconds > 0 {
		token.Expiry = time.Now().Add(time.Duration(seconds) * time.Second)
	}
	return token, nil
}
