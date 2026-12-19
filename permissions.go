package pluginsdk

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/publicsuffix"
	"sigs.k8s.io/yaml"
)

// ManifestSchemaVersion is the schema_version a plugin manifest must carry.
const ManifestSchemaVersion = 1

// Capability names something a plugin does beyond returning assets and lineage. A plugin that declares permissions lists every capability it uses, and Serve refuses to start one whose Source does more or less than it declares.
type Capability string

const (
	// CapabilityDocumentation lets Discover return documentation for the assets it discovers.
	CapabilityDocumentation Capability = "documentation"
	// CapabilityStatistics lets Discover return statistics for the assets it discovers.
	CapabilityStatistics Capability = "statistics"
	// CapabilityRunHistory lets Discover return run history for the assets it discovers.
	CapabilityRunHistory Capability = "run_history"
	// CapabilityGlossary lets Discover return glossary terms.
	CapabilityGlossary Capability = "glossary"
	// CapabilityZoneBindings lets Discover say which zone the hosts it connected to belong to.
	CapabilityZoneBindings Capability = "zone_bindings"
	// CapabilityDataPreview is a Source that implements DataFetcher.
	CapabilityDataPreview Capability = "data_preview"
	// CapabilityQuery is a Source that implements Querier.
	CapabilityQuery Capability = "query"
	// CapabilityTools is a Source that implements Toolset.
	CapabilityTools Capability = "tools"
	// CapabilityTriggers is a Source that implements Watcher.
	CapabilityTriggers Capability = "triggers"
	// CapabilityWorkloadIdentity lets the plugin sign in to the systems its network rules cover with Marmot's identity: a short-lived token the host mints for the pipeline, which the plugin presents or exchanges. See IdentityToken and the federation helpers.
	CapabilityWorkloadIdentity Capability = "workload_identity"
)

// Capabilities lists every capability a manifest may declare, in the order hosts show them.
func Capabilities() []Capability {
	return []Capability{CapabilityDocumentation, CapabilityStatistics, CapabilityRunHistory, CapabilityGlossary, CapabilityZoneBindings, CapabilityDataPreview, CapabilityQuery, CapabilityTools, CapabilityTriggers, CapabilityWorkloadIdentity}
}

// Permissions is what a plugin declares it needs: the network endpoints it connects to, the local files it opens, the capabilities it uses and the sign-ins it asks the host to run for it. A host shows them to the person approving the plugin and holds the plugin to them.
type Permissions struct {
	Network      []NetworkRule `json:"network,omitempty"`
	Files        []FileRule    `json:"files,omitempty"`
	Capabilities []Capability  `json:"capabilities,omitempty"`
	SignIn       []HostSignIn  `json:"sign_in,omitempty"`
	// Resources is what the plugin expects to need at its peak, when its author declares it.
	Resources *Resources `json:"resources,omitempty"`
}

// Resources is what a plugin expects to need at its peak: Memory as a whole number of MiB or GiB, such as "4GiB", and Processes as the most processes and threads it runs at once. A host sizes the limits of the plugin from it and shows it to the person approving the plugin. It asks and never grants: a host that caps plugins lower still holds the plugin to its own cap.
type Resources struct {
	Memory    string `json:"memory,omitempty"`
	Processes int    `json:"processes,omitempty"`
}

// Bounds of a resources declaration.
const (
	minResourceMemoryBytes = 16 << 20
	maxResourceMemoryBytes = 1024 << 30
	maxResourceProcesses   = 65536
)

var resourceMemoryPattern = regexp.MustCompile(`^([1-9][0-9]{0,6})(MiB|GiB)$`)

// MemoryBytes returns the declared memory in bytes, or 0 when none is declared or it is not written as the manifest format demands.
func (r *Resources) MemoryBytes() uint64 {
	if r == nil {
		return 0
	}
	match := resourceMemoryPattern.FindStringSubmatch(r.Memory)
	if match == nil {
		return 0
	}
	n, err := strconv.ParseUint(match[1], 10, 64)
	if err != nil {
		return 0
	}
	if match[2] == "GiB" {
		return n << 30
	}
	return n << 20
}

// String renders the declaration as it is written in a manifest, on one line.
func (r Resources) String() string {
	var parts []string
	if r.Memory != "" {
		parts = append(parts, "memory: "+r.Memory)
	}
	if r.Processes != 0 {
		parts = append(parts, fmt.Sprintf("processes: %d", r.Processes))
	}
	return strings.Join(parts, ", ")
}

func (r *Resources) validate() error {
	if r == nil {
		return nil
	}
	if r.Memory == "" && r.Processes == 0 {
		return errors.New("resources needs memory, processes or both; leave it out when the plugin has nothing to declare")
	}
	if r.Memory != "" {
		bytes := r.MemoryBytes()
		if bytes == 0 {
			return fmt.Errorf("memory %q must be a whole number of MiB or GiB, such as 512MiB or 4GiB", r.Memory)
		}
		if bytes < minResourceMemoryBytes || bytes > maxResourceMemoryBytes {
			return fmt.Errorf("memory %q must be between 16MiB and 1024GiB", r.Memory)
		}
	}
	if r.Processes < 0 || r.Processes > maxResourceProcesses {
		return fmt.Errorf("processes %d must be between 1 and %d", r.Processes, maxResourceProcesses)
	}
	return nil
}

// grownBeyond returns what next asks for above approved, or nil when it asks for no more. Each field of the result is set only where it grew.
func (r *Resources) grownBeyond(next *Resources) *Resources {
	if next == nil {
		return nil
	}
	var grown Resources
	approvedProcesses := 0
	if r != nil {
		approvedProcesses = r.Processes
	}
	if next.MemoryBytes() > r.MemoryBytes() {
		grown.Memory = next.Memory
	}
	if next.Processes > approvedProcesses {
		grown.Processes = next.Processes
	}
	if grown == (Resources{}) {
		return nil
	}
	return &grown
}

// The types of sign-in a manifest may declare.
const (
	// HostSignInOAuth2 is a one-click sign-in the host runs as an OAuth 2 authorization code flow with PKCE. The host keeps the client secret and the refresh token and writes a fresh access token into the setting named by TokenField before each call.
	HostSignInOAuth2 = "oauth2"
	// HostSignInGitHub reuses the host's GitHub connection: the host writes a short-lived token limited to the repositories and permissions chosen for the pipeline into the config before each call.
	HostSignInGitHub = "github"
	// HostSignInAWS signs in to AWS through its Security Token Service, for the AWS credential helper: assuming a role with Marmot's identity or with keys. It allows connections to the STS endpoints without a network rule of their own.
	HostSignInAWS = "aws"
	// HostSignInGoogleCloud signs in to Google Cloud, for the Google Cloud credential helper: exchanging Marmot's identity for an access token, or using a service account key. It allows connections to Google's token endpoints without a network rule of their own.
	HostSignInGoogleCloud = "gcp"
	// HostSignInEntraID signs in to Azure with a Microsoft Entra identity, for the Azure credential helper. It allows connections to the Entra ID sign-in endpoints without a network rule of their own.
	HostSignInEntraID = "azure"
)

// hostSignInTypes lists every type of sign-in, in the order messages name them.
var hostSignInTypes = []string{HostSignInOAuth2, HostSignInGitHub, HostSignInAWS, HostSignInGoogleCloud, HostSignInEntraID}

// signInTypeList writes the types of sign-in as a sentence does, with last before the final one.
func signInTypeList(last string) string {
	n := len(hostSignInTypes)
	return strings.Join(hostSignInTypes[:n-1], ", ") + " " + last + " " + hostSignInTypes[n-1]
}

// HostSignIn is one sign-in a plugin asks the host to run for it, so that the plugin holds only a short-lived token and never the secret behind it. Type is one of the HostSignIn constants; the other fields belong to HostSignInOAuth2.
type HostSignIn struct {
	Type string `json:"type"`
	// AuthorizeURL and TokenURL are the system's OAuth endpoints. Both must be https and at hosts the network rules name, so the person approving the plugin sees where the sign-in goes.
	AuthorizeURL string `json:"authorize_url,omitempty"`
	TokenURL     string `json:"token_url,omitempty"`
	// Scopes are the OAuth scopes asked for.
	Scopes []string `json:"scopes,omitempty"`
	// TokenField is the config setting the host writes the access token into.
	TokenField string `json:"token_field,omitempty"`
}

// maxSignIns caps the sign-ins of one manifest and maxScopes the scopes of one sign-in.
const (
	maxSignIns = 8
	maxScopes  = 32
)

var scopePattern = regexp.MustCompile(`^[\x21\x23-\x5b\x5d-\x7e]{1,128}$`)

// String renders the sign-in as it is written in a manifest, on one line.
func (s HostSignIn) String() string {
	if s.Type != HostSignInOAuth2 {
		return "type: " + s.Type
	}
	parts := []string{"type: " + s.Type, "authorize_url: " + s.AuthorizeURL, "token_url: " + s.TokenURL}
	if len(s.Scopes) > 0 {
		parts = append(parts, "scopes: ["+strings.Join(s.Scopes, ", ")+"]")
	}
	return strings.Join(append(parts, "token_field: "+s.TokenField), ", ")
}

// validate checks one sign-in against the network rules it is declared beside.
func (s HostSignIn) validate(p Permissions) error {
	switch s.Type {
	case HostSignInGitHub, HostSignInAWS, HostSignInGoogleCloud, HostSignInEntraID:
		if s.AuthorizeURL != "" || s.TokenURL != "" || len(s.Scopes) > 0 || s.TokenField != "" {
			return fmt.Errorf("the %s sign-in takes no other settings", s.Type)
		}
		return nil
	case HostSignInOAuth2:
	case "":
		return fmt.Errorf("a sign-in needs a type: %s", signInTypeList("or"))
	default:
		return fmt.Errorf("%q is not a type of sign-in; the types are %s", s.Type, signInTypeList("and"))
	}
	for name, raw := range map[string]string{"authorize_url": s.AuthorizeURL, "token_url": s.TokenURL} {
		if raw == "" {
			return fmt.Errorf("an oauth2 sign-in needs %s", name)
		}
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
			return fmt.Errorf("%s %q must be an https URL without a user name or fragment", name, raw)
		}
		port := 443
		if text := u.Port(); text != "" {
			if port, err = strconv.Atoi(text); err != nil {
				return fmt.Errorf("%s %q has a port that is not a number", name, raw)
			}
		}
		// Only a rule that names the host covers it: what a from_config rule allows is not known until a pipeline is configured.
		if !(Permissions{Network: p.Network}).Allows(nil, u.Hostname(), port) {
			return fmt.Errorf("%s is at %s:%d, which no network rule names; add \"- {host: %s, port: %d}\" to permissions.network", name, strings.ToLower(u.Hostname()), port, strings.ToLower(u.Hostname()), port)
		}
	}
	if !configKeyPattern.MatchString(s.TokenField) {
		return fmt.Errorf("token_field %q must name the config setting the access token is written into, such as access_token", s.TokenField)
	}
	if len(s.Scopes) > maxScopes {
		return fmt.Errorf("%d scopes is above the %d allowed", len(s.Scopes), maxScopes)
	}
	for i, scope := range s.Scopes {
		if !scopePattern.MatchString(scope) {
			return fmt.Errorf("scopes[%d] %q is not an OAuth scope", i, scope)
		}
		if slices.Contains(s.Scopes[:i], scope) {
			return fmt.Errorf("scopes[%d] %q is listed twice", i, scope)
		}
	}
	return nil
}

// covers reports whether an approved sign-in allows everything other does: the same sign-in asking for no scope the approved one lacks.
func (s HostSignIn) covers(other HostSignIn) bool {
	if s.Type != other.Type || s.AuthorizeURL != other.AuthorizeURL || s.TokenURL != other.TokenURL || s.TokenField != other.TokenField {
		return false
	}
	for _, scope := range other.Scopes {
		if !slices.Contains(s.Scopes, scope) {
			return false
		}
	}
	return true
}

// HasSignIn reports whether the permissions declare a sign-in of the given type.
func (p Permissions) HasSignIn(signInType string) bool {
	return slices.ContainsFunc(p.SignIn, func(s HostSignIn) bool { return s.Type == signInType })
}

// awsSTSHostPattern matches the endpoints of the AWS Security Token Service: the global one and the regional ones, in every partition.
var awsSTSHostPattern = regexp.MustCompile(`^sts(-fips)?(\.[a-z0-9-]+)?\.amazonaws\.com(\.cn)?$`)

// googleTokenHosts are the endpoints the Google Cloud credential helper asks for tokens: the Security Token Service that exchanges Marmot's identity, the service that impersonates a service account, and the OAuth endpoint a service account key signs in at.
var googleTokenHosts = []string{"sts.googleapis.com", "iamcredentials.googleapis.com", "oauth2.googleapis.com"}

// entraTokenHosts are the sign-in endpoints of Microsoft Entra ID: the global cloud, the US Government cloud and the cloud operated in China.
var entraTokenHosts = []string{"login.microsoftonline.com", "login.microsoftonline.us", "login.chinacloudapi.cn"}

// awsSTSDisplayHost stands for the STS endpoints in ImpliedNetwork.
const awsSTSDisplayHost = "sts.*.amazonaws.com"

// impliedAllows reports whether a declared sign-in allows a connection no network rule names, always on 443. An aws sign-in allows the STS endpoints, which is where a role is assumed, so the manifest of a plugin for AWS need not list one per region. A gcp sign-in allows Google's token endpoints and an azure sign-in the Entra ID sign-in endpoints.
func (p Permissions) impliedAllows(host string, port int) bool {
	if port != 443 {
		return false
	}
	switch {
	case p.HasSignIn(HostSignInAWS) && awsSTSHostPattern.MatchString(host):
		return true
	case p.HasSignIn(HostSignInGoogleCloud) && slices.Contains(googleTokenHosts, host):
		return true
	case p.HasSignIn(HostSignInEntraID) && slices.Contains(entraTokenHosts, host):
		return true
	}
	return false
}

// ImpliedEndpoint is a connection a declared sign-in allows without a network rule of its own. Host is for showing to a person and is not a rule: for the aws sign-in it is a pattern standing for the global and regional STS endpoints, and for the others it is one exact host. Allows and AllowsName are what decide a connection.
type ImpliedEndpoint struct {
	SignIn string `json:"sign_in"`
	Host   string `json:"host"`
	Port   int    `json:"port"`
}

// ImpliedNetwork lists the connections the declared sign-ins allow beyond the network rules, in the order the sign-ins are declared, so a host can show them to the person approving the plugin.
func (p Permissions) ImpliedNetwork() []ImpliedEndpoint {
	var out []ImpliedEndpoint
	for i, signIn := range p.SignIn {
		if slices.ContainsFunc(p.SignIn[:i], func(earlier HostSignIn) bool { return earlier.Type == signIn.Type }) {
			continue
		}
		var hosts []string
		switch signIn.Type {
		case HostSignInAWS:
			hosts = []string{awsSTSDisplayHost}
		case HostSignInGoogleCloud:
			hosts = googleTokenHosts
		case HostSignInEntraID:
			hosts = entraTokenHosts
		}
		for _, host := range hosts {
			out = append(out, ImpliedEndpoint{SignIn: signIn.Type, Host: host, Port: 443})
		}
	}
	return out
}

// FileAccess is what a plugin may do with a local file or directory.
type FileAccess string

const (
	// FileAccessRead lets the plugin read the path. It is the access of a rule that names none.
	FileAccessRead FileAccess = "read"
	// FileAccessReadWrite also lets the plugin change the path, for engines that write beside the file they open, such as a database's journal.
	FileAccessReadWrite FileAccess = "read_write"
)

// FileRule allows access to the local file or directory that the config setting named by FromConfig holds. The manifest says which setting and how much access; the path itself is the user's, and the host decides whether to grant it.
type FileRule struct {
	FromConfig string     `json:"from_config"`
	Access     FileAccess `json:"access,omitempty"`
}

// Writable reports whether the rule lets the plugin change the path.
func (r FileRule) Writable() bool {
	return r.Access == FileAccessReadWrite
}

// Validate checks one file rule.
func (r FileRule) Validate() error {
	if !configKeyPattern.MatchString(r.FromConfig) {
		return fmt.Errorf("from_config %q must name a config setting, such as path or database.path", r.FromConfig)
	}
	switch r.Access {
	case "", FileAccessRead, FileAccessReadWrite:
		return nil
	}
	return fmt.Errorf("access %q must be %s or %s", r.Access, FileAccessRead, FileAccessReadWrite)
}

// String renders the rule as it is written in a manifest, on one line.
func (r FileRule) String() string {
	return fmt.Sprintf("from_config: %s, access: %s", r.FromConfig, r.normalized().Access)
}

// normalized spells out the default access, so a rule that leaves it out compares equal to one that writes read.
func (r FileRule) normalized() FileRule {
	if r.Access == "" {
		r.Access = FileAccessRead
	}
	return r
}

// covers reports whether r grants at least what other asks for on the same setting.
func (r FileRule) covers(other FileRule) bool {
	return r.FromConfig == other.FromConfig && (r.Writable() || !other.Writable())
}

// NetworkRule allows TCP connections to one endpoint. It names the host either directly in Host, which may start with one "*." wildcard label, or through FromConfig, the config setting that holds it. A FromConfig setting may hold a Unix socket instead, as "unix:" and an absolute path; see AllowsUnix. A Host rule carries a fixed Port. A FromConfig rule takes its port from Port, from the setting named by PortFromConfig, from the port written in the host setting itself, from the well-known port of the setting's URL scheme (80 for http and ws, 443 for https and wss) or, last, from DefaultPort. An AnyPublicHost rule names no host: it allows every host on the public internet, on Port or on any port when Port is 0; see AllowsAnyPublicHost.
type NetworkRule struct {
	Host           string `json:"host,omitempty"`
	Port           int    `json:"port,omitempty"`
	FromConfig     string `json:"from_config,omitempty"`
	PortFromConfig string `json:"port_from_config,omitempty"`
	DefaultPort    int    `json:"default_port,omitempty"`
	// AnyPublicHost allows connections to any public address, for a plugin that reaches hosts its author cannot list. The host decides which addresses are public: it holds a private, local or loopback address to the same approval it asks for any other host's, and never allows a link-local or metadata address.
	AnyPublicHost bool `json:"any_public_host,omitempty"`
}

// Manifest is the parsed form of a plugin's marmot-plugin.yaml. The plugin embeds the file and passes it to Serve in ServeConfig.Manifest.
type Manifest struct {
	SchemaVersion int         `json:"schema_version"`
	Name          string      `json:"name"`
	DisplayName   string      `json:"display_name,omitempty"`
	Description   string      `json:"description,omitempty"`
	Category      string      `json:"category,omitempty"`
	Icon          string      `json:"icon,omitempty"`
	MarmotVersion string      `json:"marmot_version,omitempty"`
	Permissions   Permissions `json:"permissions"`
}

var (
	manifestNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}$`)
	configKeyPattern    = regexp.MustCompile(`^[a-z0-9_]+(\.[a-z0-9_]+)*$`)
	hostLabelPattern    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	allDigitsPattern    = regexp.MustCompile(`^[0-9]+$`)
)

// maxManifestBytes caps a manifest, which travels in an image annotation as well as in the binary.
const maxManifestBytes = 64 << 10

// maxFileRules caps the file rules of one manifest.
const maxFileRules = 16

// maxNetworkRules caps the network rules of one manifest, so the list stays something a person can review.
const maxNetworkRules = 64

// ParseManifest parses and validates a marmot-plugin.yaml. It is strict: an unknown or repeated key, an unknown capability or a network rule that is wider than the format allows is an error, never ignored.
func ParseManifest(data []byte) (*Manifest, error) {
	if len(data) > maxManifestBytes {
		return nil, fmt.Errorf("plugin manifest: %d bytes is above the %d allowed", len(data), maxManifestBytes)
	}
	var m Manifest
	if err := yaml.UnmarshalStrict(data, &m); err != nil {
		return nil, fmt.Errorf("plugin manifest: %w", err)
	}
	if m.SchemaVersion != ManifestSchemaVersion {
		return nil, fmt.Errorf("plugin manifest: schema_version must be %d, got %d", ManifestSchemaVersion, m.SchemaVersion)
	}
	if !manifestNamePattern.MatchString(m.Name) {
		return nil, fmt.Errorf("plugin manifest: name %q must be 2 to 39 lower-case letters, digits or hyphens and start with a letter or digit", m.Name)
	}
	if err := m.Permissions.Validate(); err != nil {
		return nil, fmt.Errorf("plugin manifest: %w", err)
	}
	for i := range m.Permissions.Files {
		m.Permissions.Files[i] = m.Permissions.Files[i].normalized()
	}
	return &m, nil
}

// Validate checks the permissions against the manifest format: every network and file rule is well formed and no wider than allowed, and every capability is known and listed once.
func (p Permissions) Validate() error {
	if len(p.Network) > maxNetworkRules {
		return fmt.Errorf("permissions.network: %d rules is above the %d allowed", len(p.Network), maxNetworkRules)
	}
	for i, rule := range p.Network {
		if err := rule.Validate(); err != nil {
			return fmt.Errorf("permissions.network[%d]: %w", i, err)
		}
		if slices.Contains(p.Network[:i], rule) {
			return fmt.Errorf("permissions.network[%d]: %s is listed twice", i, rule)
		}
	}
	if len(p.Files) > maxFileRules {
		return fmt.Errorf("permissions.files: %d rules is above the %d allowed", len(p.Files), maxFileRules)
	}
	for i, rule := range p.Files {
		if err := rule.Validate(); err != nil {
			return fmt.Errorf("permissions.files[%d]: %w", i, err)
		}
		if slices.ContainsFunc(p.Files[:i], func(earlier FileRule) bool { return earlier.FromConfig == rule.FromConfig }) {
			return fmt.Errorf("permissions.files[%d]: from_config %q is listed twice", i, rule.FromConfig)
		}
	}
	if len(p.SignIn) > maxSignIns {
		return fmt.Errorf("permissions.sign_in: %d sign-ins is above the %d allowed", len(p.SignIn), maxSignIns)
	}
	for i, signIn := range p.SignIn {
		if err := signIn.validate(p); err != nil {
			return fmt.Errorf("permissions.sign_in[%d]: %w", i, err)
		}
		for _, earlier := range p.SignIn[:i] {
			switch {
			case earlier.Type != signIn.Type:
			case signIn.Type != HostSignInOAuth2:
				return fmt.Errorf("permissions.sign_in[%d]: the %s sign-in is listed twice", i, signIn.Type)
			case earlier.TokenField == signIn.TokenField:
				return fmt.Errorf("permissions.sign_in[%d]: token_field %q is written by two sign-ins", i, signIn.TokenField)
			}
		}
	}
	if err := p.Resources.validate(); err != nil {
		return fmt.Errorf("permissions.resources: %w", err)
	}
	known := Capabilities()
	for i, capability := range p.Capabilities {
		if !slices.Contains(known, capability) {
			return fmt.Errorf("permissions.capabilities[%d]: %q is not a capability; the capabilities are %s", i, capability, joinCapabilities(known))
		}
		if slices.Contains(p.Capabilities[:i], capability) {
			return fmt.Errorf("permissions.capabilities[%d]: %q is listed twice", i, capability)
		}
	}
	return nil
}

func joinCapabilities(capabilities []Capability) string {
	names := make([]string, len(capabilities))
	for i, c := range capabilities {
		names[i] = string(c)
	}
	return strings.Join(names, ", ")
}

// Validate checks one network rule.
func (r NetworkRule) Validate() error {
	for name, port := range map[string]int{"port": r.Port, "default_port": r.DefaultPort} {
		if port < 0 || port > 65535 {
			return fmt.Errorf("%s %d is not a TCP port", name, port)
		}
	}
	switch {
	case r.AnyPublicHost:
		if r.Host != "" || r.FromConfig != "" || r.PortFromConfig != "" || r.DefaultPort != 0 {
			return errors.New("an any_public_host rule names no host and takes at most a fixed port; host, from_config, port_from_config and default_port belong to other rules")
		}
		return nil
	case r.Host != "" && r.FromConfig != "":
		return errors.New("set host or from_config, not both")
	case r.Host != "":
		if r.PortFromConfig != "" || r.DefaultPort != 0 {
			return errors.New("a host rule takes a fixed port; port_from_config and default_port belong to a from_config rule")
		}
		if r.Port == 0 {
			return fmt.Errorf("host %q needs a port", r.Host)
		}
		return validateRuleHost(r.Host)
	case r.FromConfig != "":
		if !configKeyPattern.MatchString(r.FromConfig) {
			return fmt.Errorf("from_config %q must name a config setting, such as host or connection.host", r.FromConfig)
		}
		if r.PortFromConfig != "" && !configKeyPattern.MatchString(r.PortFromConfig) {
			return fmt.Errorf("port_from_config %q must name a config setting, such as port", r.PortFromConfig)
		}
		if r.Port != 0 && (r.PortFromConfig != "" || r.DefaultPort != 0) {
			return errors.New("a fixed port excludes port_from_config and default_port")
		}
		if r.Port == 0 && r.PortFromConfig == "" && r.DefaultPort == 0 {
			return fmt.Errorf("from_config %q needs port, port_from_config or default_port", r.FromConfig)
		}
		return nil
	default:
		return errors.New("a network rule needs host, from_config or any_public_host")
	}
}

// validateRuleHost accepts a lower-case DNS name of two or more labels, optionally behind one leading "*." label. Everything that could widen the rule beyond a name is refused: a bare wildcard, a wildcard at or directly under a public suffix such as "*.com" or "*.github.io", an IP address in any spelling, a CIDR range and a port.
func validateRuleHost(host string) error {
	if host == "*" {
		return errors.New(`host "*" would allow every host; name the hosts the plugin connects to`)
	}
	name := host
	wildcard := strings.HasPrefix(host, "*.")
	if wildcard {
		name = host[2:]
	}
	if strings.Contains(name, "*") {
		return fmt.Errorf("host %q may carry one wildcard, as its first label", host)
	}
	if strings.Contains(name, "/") {
		return fmt.Errorf("host %q is a range or a URL; a rule names one DNS name", host)
	}
	if net.ParseIP(strings.Trim(name, "[]")) != nil || strings.Contains(name, ":") {
		return fmt.Errorf("host %q must be a DNS name without a port, not an IP address; a host the user chooses comes through from_config", host)
	}
	if len(name) > 253 || name != strings.ToLower(name) {
		return fmt.Errorf("host %q must be a lower-case DNS name", host)
	}
	labels := strings.Split(name, ".")
	if len(labels) < 2 {
		return fmt.Errorf("host %q must be a full DNS name of two or more labels", host)
	}
	for _, label := range labels {
		if !hostLabelPattern.MatchString(label) {
			return fmt.Errorf("host %q is not a DNS name", host)
		}
	}
	// A numeric last label is how every spelling of an IPv4 address ends, and no top-level domain is numeric.
	if last := labels[len(labels)-1]; allDigitsPattern.MatchString(last) || strings.HasPrefix(last, "0x") {
		return fmt.Errorf("host %q must be a DNS name, not an IP address", host)
	}
	if wildcard {
		if suffix := wildcardSuffix(name); suffix != "" {
			return fmt.Errorf("host %q would allow every name under the public suffix %q, where anyone can register a name", host, suffix)
		}
	}
	return nil
}

// wildcardSuffix returns the public suffix a wildcard over name would reach, or "": name itself when it is a public suffix, or the names directly under it when each of those is one, in the ICANN section of the list or the private section, where hosting services such as herokuapp.com and github.io give every customer a name.
func wildcardSuffix(name string) string {
	if suffix, _ := publicsuffix.PublicSuffix(name); suffix == name {
		return name
	}
	// A label no list names stands for every label: a rule such as "*.compute.amazonaws.com" makes each name directly under name a public suffix.
	probe := "marmot-wildcard-probe." + name
	if suffix, _ := publicsuffix.PublicSuffix(probe); suffix == probe {
		return "*." + name
	}
	return ""
}

// String renders the rule as it is written in a manifest, on one line.
func (r NetworkRule) String() string {
	if r.AnyPublicHost {
		if r.Port != 0 {
			return fmt.Sprintf("any_public_host: true, port: %d", r.Port)
		}
		return "any_public_host: true"
	}
	if r.Host != "" {
		return fmt.Sprintf("host: %s, port: %d", r.Host, r.Port)
	}
	parts := []string{"from_config: " + r.FromConfig}
	if r.Port != 0 {
		parts = append(parts, fmt.Sprintf("port: %d", r.Port))
	}
	if r.PortFromConfig != "" {
		parts = append(parts, "port_from_config: "+r.PortFromConfig)
	}
	if r.DefaultPort != 0 {
		parts = append(parts, fmt.Sprintf("default_port: %d", r.DefaultPort))
	}
	return strings.Join(parts, ", ")
}

// covers reports whether every connection other allows is also allowed by r. A from_config rule is only covered by the same rule, because what it allows depends on a config the comparison does not see. An any_public_host rule covers every host rule and any_public_host rule on its port, or on every port when it fixes none, and is covered by nothing else.
func (r NetworkRule) covers(other NetworkRule) bool {
	if r.AnyPublicHost {
		return other.FromConfig == "" && (r.Port == 0 || r.Port == other.Port)
	}
	if other.AnyPublicHost {
		return false
	}
	if r.FromConfig != "" || other.FromConfig != "" {
		return r == other
	}
	if r.Port != other.Port {
		return false
	}
	if r.Host == other.Host {
		return true
	}
	if !strings.HasPrefix(r.Host, "*.") {
		return false
	}
	// "*.example.com" covers "db.example.com" and the narrower "*.eu.example.com", and never "example.com" itself.
	return strings.HasSuffix(strings.TrimPrefix(other.Host, "*"), r.Host[1:])
}

// HasCapability reports whether the permissions declare capability.
func (p Permissions) HasCapability(capability Capability) bool {
	return slices.Contains(p.Capabilities, capability)
}

// Covers reports whether p allows everything other does: each of other's network and file rules is covered by one of p's, each of its capabilities is declared by p, and it expects to need no more memory or processes than p declares. A host uses it to tell whether a new version of a plugin stays within what was approved.
func (p Permissions) Covers(other Permissions) bool {
	return p.Diff(other).Empty()
}

// Equal reports whether p and other declare the same rules, capabilities, sign-ins and resources, in any order.
func (p Permissions) Equal(other Permissions) bool {
	if len(p.Network) != len(other.Network) || len(p.Files) != len(other.Files) || len(p.Capabilities) != len(other.Capabilities) || len(p.SignIn) != len(other.SignIn) {
		return false
	}
	if p.Resources.MemoryBytes() != other.Resources.MemoryBytes() || p.Resources.grownBeyond(other.Resources) != nil || other.Resources.grownBeyond(p.Resources) != nil {
		return false
	}
	for _, signIn := range other.SignIn {
		if !slices.ContainsFunc(p.SignIn, func(own HostSignIn) bool { return own.covers(signIn) && signIn.covers(own) }) {
			return false
		}
	}
	for _, rule := range other.Files {
		if !slices.ContainsFunc(p.Files, func(own FileRule) bool { return own.normalized() == rule.normalized() }) {
			return false
		}
	}
	for _, rule := range other.Network {
		if !slices.Contains(p.Network, rule) {
			return false
		}
	}
	for _, capability := range other.Capabilities {
		if !slices.Contains(p.Capabilities, capability) {
			return false
		}
	}
	return true
}

// PermissionGrowth is what a new version of a plugin asks for beyond what was approved. Hosts show it to the person approving the update and nothing else, so an update that asks for nothing new needs no second look.
type PermissionGrowth struct {
	// Network holds the new version's rules that no approved rule covers: a new host, a wider wildcard, another port or any public host.
	Network []NetworkRule `json:"network,omitempty"`
	// Files holds the new version's file rules that no approved rule covers: another setting, or write access where only reading was approved.
	Files []FileRule `json:"files,omitempty"`
	// Capabilities holds the capabilities the new version adds.
	Capabilities []Capability `json:"capabilities,omitempty"`
	// SignIn holds the new version's sign-ins that no approved one covers: a new sign-in, other endpoints, another setting or another scope.
	SignIn []HostSignIn `json:"sign_in,omitempty"`
	// Resources holds what the new version expects to need above what the approved one declared: more memory, more processes or both, each set only where it grew.
	Resources *Resources `json:"resources,omitempty"`
	// ToolsChanged is set when the new version has tools and its tool manifest differs from the approved one.
	ToolsChanged bool `json:"tools_changed,omitempty"`
	// TriggersChanged is set when the new version has triggers and its trigger manifest differs from the approved one.
	TriggersChanged bool `json:"triggers_changed,omitempty"`
}

// Empty reports whether nothing grew.
func (g PermissionGrowth) Empty() bool {
	return len(g.Network) == 0 && len(g.Files) == 0 && len(g.Capabilities) == 0 && len(g.SignIn) == 0 && g.Resources == nil && !g.ToolsChanged && !g.TriggersChanged
}

// Diff returns what next allows that p does not. Rules and capabilities that next drops are not growth.
func (p Permissions) Diff(next Permissions) PermissionGrowth {
	var growth PermissionGrowth
	for _, rule := range next.Network {
		if !slices.ContainsFunc(p.Network, func(approved NetworkRule) bool { return approved.covers(rule) }) {
			growth.Network = append(growth.Network, rule)
		}
	}
	for _, rule := range next.Files {
		if !slices.ContainsFunc(p.Files, func(approved FileRule) bool { return approved.covers(rule) }) {
			growth.Files = append(growth.Files, rule.normalized())
		}
	}
	for _, capability := range next.Capabilities {
		if !p.HasCapability(capability) {
			growth.Capabilities = append(growth.Capabilities, capability)
		}
	}
	for _, signIn := range next.SignIn {
		if !slices.ContainsFunc(p.SignIn, func(approved HostSignIn) bool { return approved.covers(signIn) }) {
			growth.SignIn = append(growth.SignIn, signIn)
		}
	}
	growth.Resources = p.Resources.grownBeyond(next.Resources)
	return growth
}

// MetaGrowth returns what the plugin described by next asks for beyond the one described by approved: its permissions, and its tool and trigger manifests by their digests. A plugin that declares no permissions counts as declaring none, so a next that drops its declaration never reads as growth of the network or capabilities it no longer names; hosts that require a declaration check Meta.Permissions for nil themselves.
func MetaGrowth(approved, next *Meta) PermissionGrowth {
	var was, now Permissions
	if approved.Permissions != nil {
		was = *approved.Permissions
	}
	if next.Permissions != nil {
		now = *next.Permissions
	}
	growth := was.Diff(now)
	growth.ToolsChanged = next.ToolsDigest != "" && next.ToolsDigest != approved.ToolsDigest
	growth.TriggersChanged = next.TriggersDigest != "" && next.TriggersDigest != approved.TriggersDigest
	return growth
}

// Allows reports whether the permissions allow a TCP connection to host and port for a plugin running with config, the validated config of the call. Host rules match by name, a "*." rule matching any name under it. A from_config rule matches the hosts its setting holds: a host name or address, "host:port", a URL, several of those separated by commas, or a list of them. An any_public_host rule names no host, so it never counts here; see AllowsAnyPublicHost.
func (p Permissions) Allows(config RawConfig, host string, port int) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" || port < 1 || port > 65535 {
		return false
	}
	for _, rule := range p.Network {
		if rule.allows(config, host, port) {
			return true
		}
	}
	return p.impliedAllows(host, port)
}

// AllowsName reports whether the permissions allow a connection to host on some port for a plugin running with config. A host uses it to decide whether to answer a DNS question about the name; the port is checked when the plugin connects.
func (p Permissions) AllowsName(config RawConfig, host string) bool {
	host = normalizeHost(host)
	if host == "" {
		return false
	}
	for _, rule := range p.Network {
		if rule.Host != "" {
			if rule.allows(config, host, rule.Port) {
				return true
			}
			continue
		}
		for _, endpoint := range configEndpoints(config, rule.FromConfig) {
			if endpoint.host == host {
				return true
			}
		}
	}
	return p.impliedAllows(host, 443)
}

// AllowsAnyPublicHost reports whether an any_public_host rule allows a TCP connection to every public address on port. It holds for public addresses only: a host that relies on it checks every address the name resolves to, refuses a link-local or metadata address and holds a private, local or loopback one to its own approval, as it does for a host a rule names.
func (p Permissions) AllowsAnyPublicHost(port int) bool {
	if port < 1 || port > 65535 {
		return false
	}
	return slices.ContainsFunc(p.Network, func(r NetworkRule) bool { return r.AnyPublicHost && (r.Port == 0 || r.Port == port) })
}

// AnyPublicHost reports whether an any_public_host rule allows connections to public addresses on some port. A host uses it to decide whether to answer a DNS question about a name no other rule covers, leaving out the addresses it would not connect to.
func (p Permissions) AnyPublicHost() bool {
	return slices.ContainsFunc(p.Network, func(r NetworkRule) bool { return r.AnyPublicHost })
}

// unixPrefix marks a config value that names a Unix socket rather than a host.
const unixPrefix = "unix:"

// AllowsUnix reports whether the permissions allow a connection to the Unix socket at path for a plugin running with config: a from_config network rule whose setting holds that socket, or the directory it is in, written as an absolute path with or without a "unix:" prefix. The comparison is of the paths as written; resolving links and deciding whether the socket may be reached at all is the host's part.
func (p Permissions) AllowsUnix(config RawConfig, path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	path = filepath.Clean(path)
	for _, rule := range p.Network {
		if rule.FromConfig == "" {
			continue
		}
		value, _ := configValue(config, rule.FromConfig)
		text, _ := value.(string)
		text = strings.TrimPrefix(strings.TrimSpace(text), unixPrefix)
		// "unix:///run/db.sock" is the same socket as "unix:/run/db.sock".
		if strings.HasPrefix(text, "//") {
			text = text[2:]
		}
		if !filepath.IsAbs(text) {
			continue
		}
		if allowed := filepath.Clean(text); allowed == path || allowed == filepath.Dir(path) {
			return true
		}
	}
	return false
}

func (r NetworkRule) allows(config RawConfig, host string, port int) bool {
	if r.AnyPublicHost {
		return false
	}
	if r.Host != "" {
		if port != r.Port {
			return false
		}
		if strings.HasPrefix(r.Host, "*.") {
			return strings.HasSuffix(host, r.Host[1:]) && len(host) > len(r.Host)-1
		}
		return host == r.Host
	}
	configured, _ := configInt(config, r.PortFromConfig)
	for _, endpoint := range configEndpoints(config, r.FromConfig) {
		if endpoint.host != host {
			continue
		}
		want := r.DefaultPort
		switch {
		case r.Port != 0:
			want = r.Port
		case configured != 0:
			want = configured
		case endpoint.port != 0:
			want = endpoint.port
		}
		if want == port {
			return true
		}
	}
	return false
}

type configEndpoint struct {
	host string
	port int
}

// configValue reads a setting by its dotted path.
func configValue(config RawConfig, key string) (any, bool) {
	if key == "" {
		return nil, false
	}
	var current any = map[string]any(config)
	for _, part := range strings.Split(key, ".") {
		var object map[string]any
		switch typed := current.(type) {
		case map[string]any:
			object = typed
		case RawConfig:
			object = typed
		default:
			return nil, false
		}
		next, ok := object[part]
		if !ok {
			return nil, false
		}
		current = next
	}
	return current, true
}

func configInt(config RawConfig, key string) (int, bool) {
	value, ok := configValue(config, key)
	if !ok {
		return 0, false
	}
	var port int
	switch typed := value.(type) {
	case int:
		port = typed
	case int64:
		port = int(typed)
	case float64:
		if typed != float64(int(typed)) {
			return 0, false
		}
		port = int(typed)
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil {
			return 0, false
		}
		port = parsed
	default:
		return 0, false
	}
	if port < 1 || port > 65535 {
		return 0, false
	}
	return port, true
}

// configEndpoints reads the hosts a setting holds, each with the port written next to it, if any.
func configEndpoints(config RawConfig, key string) []configEndpoint {
	value, ok := configValue(config, key)
	if !ok {
		return nil
	}
	var raw []string
	switch typed := value.(type) {
	case string:
		raw = strings.Split(typed, ",")
	case []string:
		raw = typed
	case []any:
		for _, item := range typed {
			if s, isString := item.(string); isString {
				raw = append(raw, s)
			}
		}
	}
	var endpoints []configEndpoint
	for _, item := range raw {
		if endpoint, ok := parseEndpoint(strings.TrimSpace(item)); ok {
			endpoints = append(endpoints, endpoint)
		}
	}
	return endpoints
}

// defaultSchemePorts are the ports of the URL schemes whose port is commonly left out; a URL with another scheme and no port falls back to the rule's DefaultPort.
var defaultSchemePorts = map[string]int{"https": 443, "http": 80, "wss": 443, "ws": 80}

func parseEndpoint(value string) (configEndpoint, bool) {
	if value == "" {
		return configEndpoint{}, false
	}
	if strings.Contains(value, "://") {
		u, err := url.Parse(value)
		if err != nil || u.Hostname() == "" {
			return configEndpoint{}, false
		}
		endpoint := configEndpoint{host: normalizeHost(u.Hostname()), port: defaultSchemePorts[strings.ToLower(u.Scheme)]}
		if u.Port() != "" {
			port, err := strconv.Atoi(u.Port())
			if err != nil || port < 1 || port > 65535 {
				return configEndpoint{}, false
			}
			endpoint.port = port
		}
		return endpoint, true
	}
	if strings.ContainsAny(value, "/@?# ") {
		return configEndpoint{}, false
	}
	if host, portText, err := net.SplitHostPort(value); err == nil {
		port, err := strconv.Atoi(portText)
		if err != nil || port < 1 || port > 65535 || host == "" {
			return configEndpoint{}, false
		}
		return configEndpoint{host: normalizeHost(host), port: port}, true
	}
	return configEndpoint{host: normalizeHost(strings.Trim(value, "[]"))}, true
}

func normalizeHost(host string) string {
	return strings.ToLower(strings.TrimSuffix(host, "."))
}
