package pluginsdk

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// SignInMethod is one way to sign in to the system a plugin reads. A plugin
// that offers more than one lists them in Meta.SignIn, so the host can offer
// them as a choice and ask only for the settings of the one chosen. A setting
// one method lists and the chosen one does not is cleared, so a plugin never
// sees two ways of signing in at once.
type SignInMethod struct {
	// ID names the method, unique within the plugin, such as "token".
	ID string `json:"id"`
	// Label names the method as a choice, such as "Service account token".
	// An identity method is named by the host and needs none, unless the
	// plugin offers it more than once, such as through several clouds.
	Label string `json:"label,omitempty"`
	// Description is one short line under the label that says what the
	// person does to use this method, not how it works, such as "Paste a
	// server URL and a token." Keep it about as long as the other methods'
	// lines. An identity method is described by the host and needs none,
	// unless it has a Label.
	Description string `json:"description,omitempty"`
	// Fields are the settings this method asks for, by path: a top-level
	// setting's name, or names joined with dots for one inside an object,
	// such as "credentials.role_arn".
	Fields []string `json:"fields,omitempty"`
	// Required are those of Fields the method cannot work without.
	Required []string `json:"required,omitempty"`
	// Identity, when set, makes this a sign-in with an identity rather than
	// a secret someone has to create and rotate: SignInIdentityMarmot, which
	// needs Federation, or SignInIdentityKubernetes. The host offers the
	// method only while it can sign in with that identity.
	Identity string `json:"identity,omitempty"`
	// Federation says how the system takes Marmot's identity token. It is
	// set exactly when Identity is SignInIdentityMarmot.
	Federation *FederatedSignIn `json:"federation,omitempty"`
	// Recommended ranks the methods the host may tag as recommended, 1
	// first; zero is never recommended. The host tags exactly one: the
	// offered method with the lowest rank. An identity method is offered only
	// where the host holds that identity, so ranking the cluster's service
	// account 1 and Marmot's identity 2 recommends the first inside a cluster
	// and the second everywhere else. With no ranks, the host recommends the
	// first identity method it offers.
	Recommended int `json:"recommended,omitempty"`
}

// SignInIdentityMarmot is Marmot's own identity: a short-lived token the
// Marmot server's workload identity issuer mints for each call, naming the
// pipeline as its subject, which the plugin reads with IdentityToken. The
// system signed in to trusts Marmot's issuer and the keys it publishes, so
// it works wherever Marmot runs.
const SignInIdentityMarmot = "marmot"

// SignInIdentityKubernetes is the service account of the Kubernetes cluster
// the host runs in, which a plugin finds on its own when its settings name no
// other cluster. The host offers it only while it runs in a cluster.
const SignInIdentityKubernetes = "kubernetes"

// Ways a system takes Marmot's identity token (FederatedSignIn.Kind).
const (
	// FederationCloudSTS exchanges the token at a cloud's security token
	// service for that cloud's own short-lived credentials (Cloud names
	// which). The audience is the one that cloud expects.
	FederationCloudSTS = "cloud-sts"
	// FederationBearer sends the token itself to the system on each request,
	// as Grafana's JWT sign-in or a Kubernetes API server's JWT
	// authenticator take it.
	FederationBearer = "bearer"
	// FederationClientAssertion presents the token as a client assertion
	// (RFC 7523) to the system's OAuth token endpoint.
	FederationClientAssertion = "client-assertion"
	// FederationTokenExchange swaps the token for the system's own session
	// through an OAuth token exchange (RFC 8693).
	FederationTokenExchange = "token-exchange"
)

// Clouds a FederationCloudSTS sign-in exchanges the token with.
const (
	CloudAWS   = "aws"
	CloudGCP   = "gcp"
	CloudAzure = "azure"
)

// FederatedSignIn declares how a system takes Marmot's identity token, so
// the host can derive the token's audience and show the person what to set
// up. The audience is never taken from a config: for a cloud it is the one
// that cloud's token service expects, and for every other kind it is the
// origin of the address the token is sent to, so a source pointed at another
// server never gets a token this one would accept.
type FederatedSignIn struct {
	// Kind is one of the Federation kinds.
	Kind string `json:"kind"`
	// Cloud is CloudAWS, CloudGCP or CloudAzure, for FederationCloudSTS.
	Cloud string `json:"cloud,omitempty"`
	// AudienceFrom names the setting holding the URL the token is sent to,
	// such as "url", for every kind but FederationCloudSTS. The token's
	// audience is that URL's origin.
	AudienceFrom string `json:"audience_from,omitempty"`
	// Trust lists what the person sets up in the system so it trusts
	// Marmot's tokens, in order. The host shows them with its own values
	// filled in; see TrustStep.
	Trust []TrustStep `json:"trust,omitempty"`
}

// TrustStep is one step of setting a system up to trust Marmot's identity,
// such as a block of its configuration file. Title, Text and Code may use
// these placeholders, which the host fills in:
//
//   - {{issuer}}: Marmot's issuer URL, such as https://marmot.example.com
//   - {{issuer_host}}: the issuer without its scheme, as AWS names a provider
//   - {{jwks_uri}}: where the issuer publishes its public keys
//   - {{subject}}: the token's subject, the pipeline
//   - {{audience}}: the token's audience
//   - {{config.<setting>}}: a setting's value by path, such as {{config.url}}
//     or {{config.credentials.role_arn}}
type TrustStep struct {
	// Title says what to do, in the imperative, such as "Turn on JWT
	// sign-in in grafana.ini".
	Title string `json:"title"`
	// Text is at most one short sentence more, when the title is not enough.
	Text string `json:"text,omitempty"`
	// Code is configuration or a command to copy.
	Code string `json:"code,omitempty"`
	// Language names Code's language for highlighting, such as "ini".
	Language string `json:"language,omitempty"`
	// Filename names the file Code goes in, such as "grafana.ini".
	Filename string `json:"filename,omitempty"`
}

var (
	// ErrUnboundAudience is returned for a config that signs in with
	// Marmot's identity but names no URL the token's audience can be bound to.
	ErrUnboundAudience = errors.New("signing in with Marmot's identity needs the address the token is sent to")
	// ErrAudienceNotAllowed is returned for a federated config whose plugin
	// declares no Marmot sign-in method and whose audience is not one a
	// cloud's token service expects, so the host has nothing to derive it
	// from and must not mint for whatever the config says.
	ErrAudienceNotAllowed = errors.New("this audience is not one Marmot mints identity tokens for")
)

// Audiences a cloud's token service expects.
const (
	awsSTSAudience   = "sts.amazonaws.com"
	azureSTSAudience = "api://AzureADTokenExchange"
)

// azureAudiences are the token exchange audiences of Entra ID's clouds:
// global, China and US Government.
var azureAudiences = []string{azureSTSAudience, "api://AzureADTokenExchangeChina", "api://AzureADTokenExchangeUSGov"}

// DeriveAudience returns the audience a federated config is minted for, as
// the plugin's sign-in methods decide it, never as the config's own audience
// says. A host calls it on the config a plugin is about to be called with,
// writes the result back with SetAudience and mints for nothing else. It
// returns false for a config that does not federate.
//
// The method signing in with Marmot's identity whose required settings the
// config has decides, or the first such method when none has them all: a
// cloud's audience for FederationCloudSTS, otherwise the origin of the URL
// its AudienceFrom setting holds. A plugin that declares no such method, as
// every cloud plugin built before sign-in methods existed, keeps its
// audience only when it is one a cloud's token service expects: AWS's,
// Entra ID's, or Google's for the workload identity provider the config
// names.
func DeriveAudience(methods []SignInMethod, config RawConfig) (string, bool, error) {
	if !Federated(config) {
		return "", false, nil
	}
	if m, ok := marmotMethodFor(methods, config); ok {
		f := m.Federation
		if f.Kind == FederationCloudSTS {
			audience, err := cloudAudience(f.Cloud, config, gcpProviderPaths(m))
			return audience, true, err
		}
		raw, _ := SettingAt(config, f.AudienceFrom).(string)
		origin, err := Origin(raw)
		if err != nil {
			return "", true, fmt.Errorf("%w: %s: %v", ErrUnboundAudience, f.AudienceFrom, err)
		}
		return origin, true, nil
	}
	audience := Audience(config)
	for _, cloud := range []string{CloudAWS, CloudGCP, CloudAzure} {
		if want, err := cloudAudience(cloud, config, gcpLegacyProviderPaths); err == nil && want == audience {
			return audience, true, nil
		}
	}
	return "", true, fmt.Errorf("%w: %q", ErrAudienceNotAllowed, audience)
}

// marmotMethodFor picks the method signing in with Marmot's identity that a
// config uses: the first with every required setting set, else the first.
func marmotMethodFor(methods []SignInMethod, config RawConfig) (SignInMethod, bool) {
	var first *SignInMethod
	for i, m := range methods {
		if m.Identity != SignInIdentityMarmot || m.Federation == nil {
			continue
		}
		if first == nil {
			first = &methods[i]
		}
		complete := true
		for _, path := range m.Required {
			if !settingSet(SettingAt(config, path)) {
				complete = false
				break
			}
		}
		if complete {
			return m, true
		}
	}
	if first == nil {
		return SignInMethod{}, false
	}
	return *first, true
}

// gcpLegacyProviderPaths are where a plugin that declares no sign-in method
// keeps its workload identity provider: at the top level, or in the
// credentials object GCPConfig embeds.
var gcpLegacyProviderPaths = []string{gcpProviderSetting, "credentials." + gcpProviderSetting}

const gcpProviderSetting = "workload_identity_provider"

// gcpProviderPaths is where a Google sign-in method keeps its provider.
func gcpProviderPaths(m SignInMethod) []string {
	for _, path := range m.Required {
		if path == gcpProviderSetting || strings.HasSuffix(path, "."+gcpProviderSetting) {
			return []string{path}
		}
	}
	return gcpLegacyProviderPaths
}

// SettingAt returns the value of a setting by path: a top-level name, or
// names joined with dots into nested objects. It returns nil for a path
// that is not there.
func SettingAt(config RawConfig, path string) any {
	var value any = map[string]any(config)
	for _, name := range strings.Split(path, ".") {
		object, ok := value.(map[string]any)
		if !ok {
			if raw, isRaw := value.(RawConfig); isRaw {
				object = raw
			} else {
				return nil
			}
		}
		value = object[name]
	}
	return value
}

func settingSet(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(v) != ""
	case bool:
		return v
	}
	return true
}

// cloudAudience is the audience a cloud's token service expects for config.
// A Google provider is read from the first of providerPaths that holds one.
func cloudAudience(cloud string, config RawConfig, providerPaths []string) (string, error) {
	audience := Audience(config)
	switch cloud {
	case CloudAWS:
		return awsSTSAudience, nil
	case CloudAzure:
		for _, a := range azureAudiences {
			if audience == a {
				return a, nil
			}
		}
		return azureSTSAudience, nil
	case CloudGCP:
		var raw string
		for _, path := range providerPaths {
			if raw, _ = SettingAt(config, path).(string); strings.TrimSpace(raw) != "" {
				break
			}
		}
		provider := bareGCPProvider(strings.TrimSpace(raw))
		if provider == "" {
			return "", fmt.Errorf("%w: workload_identity_provider is empty", ErrUnboundAudience)
		}
		// Google accepts the provider's name with either prefix; keep the
		// one the config chose when it is for this provider.
		if audience == gcpSTSAudiencePrefix+provider {
			return audience, nil
		}
		return gcpTokenAudiencePrefix + provider, nil
	}
	return "", fmt.Errorf("%w: unknown cloud %q", ErrAudienceNotAllowed, cloud)
}

// Origin returns the scheme, host and port of an http or https URL,
// lower-cased and without a default port, which is what a token bound to
// that server names as its audience.
func Origin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("parsing the URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" || u.Host == "" || u.User != nil {
		return "", errors.New("the URL must be http or https with a host and no credentials")
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port == "" || scheme == "https" && port == "443" || scheme == "http" && port == "80" {
		return scheme + "://" + host, nil
	}
	return scheme + "://" + host + ":" + port, nil
}

// trustPlaceholder matches a {{...}} placeholder in a trust step.
var trustPlaceholder = regexp.MustCompile(`\{\{\s*([^}]*?)\s*\}\}`)

// ValidateSignIn checks a plugin's sign-in methods against its config spec:
// unique ids, settings that exist at the paths given, Federation exactly on Marmot's identity,
// a known kind with what that kind needs, and trust steps that use only
// known placeholders. A plugin should call it from a test, since the host
// cannot offer a method it cannot make sense of.
func ValidateSignIn(methods []SignInMethod, spec []ConfigField) error {
	fields := map[string]bool{}
	settingPaths(spec, "", fields)
	ids := map[string]bool{}
	ranks := map[int]string{}
	for _, m := range methods {
		switch {
		case m.ID == "":
			return errors.New("a sign-in method has no id")
		case ids[m.ID]:
			return fmt.Errorf("sign-in method %q is listed twice", m.ID)
		case m.Recommended < 0:
			return fmt.Errorf("sign-in method %q: recommended rank %d is below zero", m.ID, m.Recommended)
		case m.Recommended > 0 && ranks[m.Recommended] != "":
			return fmt.Errorf("sign-in methods %q and %q share recommended rank %d", ranks[m.Recommended], m.ID, m.Recommended)
		}
		ids[m.ID] = true
		if m.Recommended > 0 {
			ranks[m.Recommended] = m.ID
		}
		for _, name := range append(append([]string{}, m.Fields...), m.Required...) {
			if !fields[name] {
				return fmt.Errorf("sign-in method %q names setting %q, which is not in the spec", m.ID, name)
			}
		}
		switch m.Identity {
		case "", SignInIdentityKubernetes:
			if m.Federation != nil {
				return fmt.Errorf("sign-in method %q: only Marmot's identity takes a federation", m.ID)
			}
			continue
		case SignInIdentityMarmot:
		default:
			return fmt.Errorf("sign-in method %q: unknown identity %q", m.ID, m.Identity)
		}
		if err := validateFederation(m.Federation, fields); err != nil {
			return fmt.Errorf("sign-in method %q: %w", m.ID, err)
		}
		if !fields["audience"] {
			return fmt.Errorf("sign-in method %q signs in with Marmot's identity, so the config must embed Federation", m.ID)
		}
	}
	return nil
}

// settingPaths adds the path of every setting in spec, nested ones joined
// with dots under their object's path.
func settingPaths(spec []ConfigField, prefix string, into map[string]bool) {
	for _, f := range spec {
		path := prefix + f.Name
		into[path] = true
		settingPaths(f.Fields, path+".", into)
	}
}

func validateFederation(f *FederatedSignIn, fields map[string]bool) error {
	if f == nil {
		return errors.New("marmot's identity needs a federation saying how the system takes the token")
	}
	switch f.Kind {
	case FederationCloudSTS:
		if f.Cloud != CloudAWS && f.Cloud != CloudGCP && f.Cloud != CloudAzure {
			return fmt.Errorf("cloud %q is not aws, gcp or azure", f.Cloud)
		}
		if f.AudienceFrom != "" {
			return errors.New("a cloud's audience is fixed by the cloud, so it takes no audience_from")
		}
	case FederationBearer, FederationClientAssertion, FederationTokenExchange:
		if f.Cloud != "" {
			return fmt.Errorf("%s takes no cloud", f.Kind)
		}
		if !fields[f.AudienceFrom] {
			return fmt.Errorf("audience_from %q is not a setting in the spec", f.AudienceFrom)
		}
	default:
		return fmt.Errorf("unknown federation kind %q", f.Kind)
	}
	for i, step := range f.Trust {
		if step.Title == "" {
			return fmt.Errorf("trust step %d has no title", i+1)
		}
		for _, text := range []string{step.Title, step.Text, step.Code} {
			for _, match := range trustPlaceholder.FindAllStringSubmatch(text, -1) {
				name := match[1]
				switch {
				case name == "issuer", name == "issuer_host", name == "jwks_uri", name == "subject", name == "audience":
				case strings.HasPrefix(name, "config.") && fields[strings.TrimPrefix(name, "config.")]:
				default:
					return fmt.Errorf("trust step %d uses unknown placeholder {{%s}}", i+1, name)
				}
			}
		}
	}
	return nil
}

// cloudCredentials is where AWSConfig, GCPConfig and AzureConfig keep their
// credentials, and so where the cloud sign-in methods find their settings.
const cloudCredentials = "credentials"

// at joins a setting's name onto the path of the object holding it, ""
// for the top level.
func at(object, name string) string {
	if object == "" {
		return name
	}
	return object + "." + name
}

// AWSIdentitySignIn is the sign-in method of a plugin that embeds
// AWSConfig, or keeps AWSCredentials in a "credentials" setting: Marmot's
// identity exchanged for a role's credentials.
func AWSIdentitySignIn() SignInMethod {
	return AWSIdentitySignInAt(cloudCredentials)
}

// AWSIdentitySignInAt is AWSIdentitySignIn for a plugin that keeps the
// role_arn and region settings in the object at path, "" for the top level.
func AWSIdentitySignInAt(path string) SignInMethod {
	return SignInMethod{
		ID: "marmot", Identity: SignInIdentityMarmot,
		Fields:   []string{at(path, "role_arn"), at(path, "region")},
		Required: []string{at(path, "role_arn"), at(path, "region")},
		Federation: &FederatedSignIn{Kind: FederationCloudSTS, Cloud: CloudAWS, Trust: []TrustStep{
			{
				Title: "Add Marmot as an identity provider in IAM", Language: "sh",
				Code: "aws iam create-open-id-connect-provider \\\n  --url {{issuer}} \\\n  --client-id-list {{audience}}",
			},
			{
				Title: "Let the role trust this pipeline", Filename: "trust-policy.json", Language: "json",
				Code: `{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Principal": {
      "Federated": "arn:aws:iam::<account-id>:oidc-provider/{{issuer_host}}"
    },
    "Action": "sts:AssumeRoleWithWebIdentity",
    "Condition": {
      "StringEquals": {
        "{{issuer_host}}:aud": "{{audience}}",
        "{{issuer_host}}:sub": "{{subject}}"
      }
    }
  }]
}`,
			},
		}},
	}
}

// GCPIdentitySignIn is the sign-in method of a plugin that embeds
// GCPConfig: Marmot's identity exchanged through workload identity
// federation, optionally impersonating a service account.
func GCPIdentitySignIn() SignInMethod {
	return GCPIdentitySignInAt(cloudCredentials)
}

// GCPIdentitySignInAt is GCPIdentitySignIn for a plugin that keeps the
// workload_identity_provider and service_account settings in the object
// at path, "" for the top level.
func GCPIdentitySignInAt(path string) SignInMethod {
	return SignInMethod{
		ID: "marmot", Identity: SignInIdentityMarmot,
		Fields:   []string{at(path, "workload_identity_provider"), at(path, "service_account")},
		Required: []string{at(path, "workload_identity_provider")},
		Federation: &FederatedSignIn{Kind: FederationCloudSTS, Cloud: CloudGCP, Trust: []TrustStep{
			{
				Title: "Add Marmot as a provider in a workload identity pool", Language: "sh",
				Code: "gcloud iam workload-identity-pools providers create-oidc <provider> \\\n" +
					"  --location=global --workload-identity-pool=<pool> \\\n" +
					"  --issuer-uri={{issuer}} \\\n  --attribute-mapping=google.subject=assertion.sub",
			},
			{
				Title: "Grant this pipeline access",
				Text:  "Grant the roles the pipeline needs to this principal.",
				Code:  "principal://iam.googleapis.com/projects/<project-number>/locations/global/workloadIdentityPools/<pool>/subject/{{subject}}",
			},
		}},
	}
}

// AzureIdentitySignIn is the sign-in method of a plugin that embeds
// AzureConfig: Marmot's identity presented to Entra ID as a federated
// credential of an app registration or managed identity.
func AzureIdentitySignIn() SignInMethod {
	return AzureIdentitySignInAt(cloudCredentials)
}

// AzureIdentitySignInAt is AzureIdentitySignIn for a plugin that keeps the
// tenant_id and client_id settings in the object at path, "" for the top
// level.
func AzureIdentitySignInAt(path string) SignInMethod {
	return SignInMethod{
		ID: "marmot", Identity: SignInIdentityMarmot,
		Fields:   []string{at(path, "tenant_id"), at(path, "client_id")},
		Required: []string{at(path, "tenant_id"), at(path, "client_id")},
		Federation: &FederatedSignIn{Kind: FederationCloudSTS, Cloud: CloudAzure, Trust: []TrustStep{
			{
				Title: "Add a federated credential for this pipeline", Filename: "credential.json", Language: "json",
				Text: "Add it to the app registration or managed identity, then grant that identity access.",
				Code: `{
  "name": "marmot",
  "issuer": "{{issuer}}",
  "subject": "{{subject}}",
  "audiences": ["{{audience}}"]
}`,
			},
		}},
	}
}
