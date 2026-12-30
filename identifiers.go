package pluginsdk

import (
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/publicsuffix"
)

// IdentifierKind says what an Identifier is, from the closed list below. Marmot drops any other.
type IdentifierKind string

const (
	// IdentifierHost is a name or address on a network, with its port when there is one. HostIdentifier makes one.
	IdentifierHost IdentifierKind = "host"
	// IdentifierRepository is the address of a code repository. RepositoryIdentifier makes one.
	IdentifierRepository IdentifierKind = "repository"
	// IdentifierImage is a container image without its tag or digest. ImageIdentifier makes one.
	IdentifierImage IdentifierKind = "image"
	// IdentifierVolume is a path a server shares. VolumeIdentifier makes one.
	IdentifierVolume IdentifierKind = "volume"
	// IdentifierObject is a thing by the name its own system gives it, such as a Kubernetes namespace. ObjectIdentifier makes one.
	IdentifierObject IdentifierKind = "object"
)

// Identifier is one exact name or address of a thing, written the one way everybody writes it. An asset lists those it is reached or named by in AnswersTo and those of other things in PointsAt, and where exactly one asset answers to what another points at, Marmot links the two. Make one with the functions named after the kinds: they cut credentials, and report false for text that is no identifier.
type Identifier struct {
	Kind  IdentifierKind `json:"kind"`
	Value string         `json:"value"`
	// Scope is the place the value means something in, as "<system>:<its own stable id>", such as "kubernetes:" and the UID of the namespace kube-system. A name inside a cluster, a private address and every object need one to be answered to. Whoever points at one and doesn't know the place leaves it out, and Marmot works out where the source runs. The objects of a community plugin are always in "plugin:" and the ID of the plugin.
	Scope string `json:"scope,omitempty"`
}

// Relation says how an asset relates to what it points at, from the closed list below. Marmot has a sentence for each and drops any other.
type Relation string

const (
	RelationServedBy     Relation = "served_by"
	RelationWatches      Relation = "watches"
	RelationDeployedFrom Relation = "deployed_from"
	RelationRuns         Relation = "runs"
	RelationBuiltFrom    Relation = "built_from"
	RelationReachedAt    Relation = "reached_at"
	RelationSameAs       Relation = "same_as"
	RelationStoredOn     Relation = "stored_on"
	RelationLinksTo      Relation = "links_to"
)

// Evidence says where an asset names what it points at, from the closed list below. Marmot has the words for each and drops any other.
type Evidence string

const (
	// EvidenceAddress is an address the asset is set up to use.
	EvidenceAddress Evidence = "address"
	// EvidenceSetting is any other setting of the asset that names the thing.
	EvidenceSetting Evidence = "setting"
	// EvidenceQuery is a query the asset runs that names the thing.
	EvidenceQuery Evidence = "query"
	// EvidenceInventory is the list a deployer keeps of what it deployed.
	EvidenceInventory Evidence = "inventory"
	// EvidenceRecord is what a registry or another system of record says.
	EvidenceRecord Evidence = "record"
	// EvidenceLabel is a label on the asset, which whoever may edit it can set.
	EvidenceLabel Evidence = "label"
	// EvidenceContents is what was found stored in the asset.
	EvidenceContents Evidence = "contents"
)

// Pointer is something an asset names that another asset may answer to.
type Pointer struct {
	Identifier
	Relation Relation `json:"relation"`
	Evidence Evidence `json:"evidence"`
}

const (
	maxHost       = 253
	maxIdentifier = 512
	maxScope      = 200
	// maxAddress is the longest text that is read as an address at all.
	maxAddress = 4096
)

var (
	relations = []Relation{RelationServedBy, RelationWatches, RelationDeployedFrom, RelationRuns, RelationBuiltFrom, RelationReachedAt, RelationSameAs, RelationStoredOn, RelationLinksTo}
	evidences = []Evidence{EvidenceAddress, EvidenceSetting, EvidenceQuery, EvidenceInventory, EvidenceRecord, EvidenceLabel, EvidenceContents}

	schemePattern   = regexp.MustCompile(`^[a-z][a-z0-9+.-]*$`)
	hostPattern     = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?(\.[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?)*$`)
	numericPattern  = regexp.MustCompile(`^([0-9]+|0x[0-9a-f]*)$`)
	repoPathPattern = regexp.MustCompile(`^[a-z0-9_.~+-]+(/[a-z0-9_.~+-]+)*$`)
	imagePattern    = regexp.MustCompile(`^[a-z0-9_.-]+(/[a-z0-9_.-]+)*$`)
	digestPattern   = regexp.MustCompile(`^[a-z0-9+._-]+:[0-9a-f]+$`)
	placePattern    = regexp.MustCompile(`^[a-z][a-z0-9-]*:[A-Za-z0-9][A-Za-z0-9._/-]*$`)

	// defaultPorts are the ports an address means when it names none.
	defaultPorts = map[string]string{
		"http": "80", "ws": "80", "https": "443", "wss": "443", "ssh": "22", "git": "9418",
		"postgres": "5432", "postgresql": "5432", "mysql": "3306", "mongodb": "27017", "redis": "6379", "rediss": "6379",
	}

	sharedAddresses = netip.MustParsePrefix("100.64.0.0/10")
	// everywhere are names that mean another thing on every machine or in every cluster, so they never identify one.
	everywhere = []string{
		"localhost", "localhost.localdomain", "localhost4", "localhost6", "ip6-localhost", "ip6-loopback", "loopback", "broadcasthost",
		"host.docker.internal", "gateway.docker.internal", "docker.for.mac.localhost", "docker.for.win.localhost", "docker.for.mac.host.internal", "host.containers.internal", "host.lima.internal", "host.minikube.internal",
		"kubernetes", "kubernetes.default", "kubernetes.default.svc", "kubernetes.default.svc.cluster.local",
		"metadata", "metadata.google.internal",
	}
)

// In returns the identifier as one that means something in scope only.
func (i Identifier) In(scope string) Identifier {
	i.Scope = scope
	return i
}

// As returns a pointer at whatever answers to the identifier.
func (i Identifier) As(relation Relation, evidence Evidence) Pointer {
	return Pointer{Identifier: i, Relation: relation, Evidence: evidence}
}

// NeedsScope reports whether the value alone could be another thing in another place: an object, or anything at a private address, inside a cluster or under a name that isn't on the internet.
func (i Identifier) NeedsScope() bool {
	host := i.Value
	switch i.Kind {
	case IdentifierHost:
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
	case IdentifierRepository, IdentifierImage:
		host, _, _ = strings.Cut(host, "/")
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
	case IdentifierVolume:
		host = volumeServer(host)
	default:
		return true
	}
	return isPrivateHost(strings.Trim(host, "[]"))
}

func isPrivateHost(host string) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.IsPrivate() || sharedAddresses.Contains(addr)
	}
	if host == "home.arpa" || strings.HasSuffix(host, ".home.arpa") || !strings.Contains(host, ".") {
		return true
	}
	// A name on the internet ends in a domain that is on the list of those.
	suffix, listed := publicsuffix.PublicSuffix(host)
	return !listed && !strings.Contains(suffix, ".")
}

// HostIdentifier reads a host out of an address: a URL, or a host with a port. Only the host and the port are kept. It reports false for what is no such address and for names that mean another thing everywhere, such as localhost.
func HostIdentifier(address string) (Identifier, bool) {
	scheme, host, port, _, ok := splitAddress(address)
	if !ok {
		return Identifier{}, false
	}
	if port == "" {
		port = defaultPorts[scheme]
	}
	if scheme == "" && port == "" && !strings.Contains(host, ".") && !strings.Contains(host, ":") {
		// One word could be anything.
		return Identifier{}, false
	}
	return Identifier{Kind: IdentifierHost, Value: joinHost(host, port)}, true
}

// RepositoryIdentifier reads the address of a code repository in any form Git takes. The host and the path are kept, in lower case and without ".git".
func RepositoryIdentifier(address string) (Identifier, bool) {
	address = strings.TrimSpace(address)
	if !strings.Contains(address, "://") {
		// git@host:owner/name is the short form of ssh://git@host/owner/name.
		before, after, found := strings.Cut(address, ":")
		first, _, _ := strings.Cut(after, "/")
		if _, err := strconv.Atoi(first); found && err != nil && !strings.Contains(before, "/") {
			address = "ssh://" + before + "/" + strings.TrimPrefix(after, "/")
		}
	}
	scheme, host, port, path, ok := splitAddress(address)
	if !ok {
		return Identifier{}, false
	}
	if port == defaultPorts[scheme] {
		port = ""
	}
	path = strings.TrimSuffix(strings.Trim(strings.ToLower(path), "/"), ".git")
	if !repoPathPattern.MatchString(path) || hasDotLevel(path) {
		return Identifier{}, false
	}
	return bounded(Identifier{Kind: IdentifierRepository, Value: joinHost(host, port) + "/" + path})
}

// ImageIdentifier reads the reference of a container image. The registry and the name are kept, written out for Docker Hub, and the tag and digest are cut.
func ImageIdentifier(reference string) (Identifier, bool) {
	name, digest, pinned := strings.Cut(strings.TrimSpace(reference), "@")
	if pinned && !digestPattern.MatchString(digest) {
		return Identifier{}, false
	}
	if slash := strings.LastIndex(name, "/"); strings.LastIndex(name, ":") > slash {
		name = name[:strings.LastIndex(name, ":")]
	}
	registry, path, found := strings.Cut(name, "/")
	if !found || !strings.ContainsAny(registry, ".:") && registry != "localhost" {
		registry, path = "docker.io", name
	}
	_, host, port, rest, ok := splitAddress(registry)
	if !ok || rest != "" || !imagePattern.MatchString(path) || hasDotLevel(path) {
		return Identifier{}, false
	}
	if host == "index.docker.io" || host == "registry-1.docker.io" {
		host = "docker.io"
	}
	if host == "docker.io" && !strings.Contains(path, "/") {
		path = "library/" + path
	}
	return bounded(Identifier{Kind: IdentifierImage, Value: joinHost(host, port) + "/" + path})
}

// VolumeIdentifier names a path shared by a server, such as an NFS export.
func VolumeIdentifier(server, path string) (Identifier, bool) {
	_, host, port, rest, ok := splitAddress(server)
	path = strings.Trim(path, "/")
	if !ok || port != "" || rest != "" || path == "" || hasDotLevel(path) {
		return Identifier{}, false
	}
	parts, ok := escapeParts(strings.Split(path, "/"))
	if !ok {
		return Identifier{}, false
	}
	return bounded(Identifier{Kind: IdentifierVolume, Value: joinHost(host, "") + ":/" + parts})
}

func volumeServer(value string) string {
	server, _, _ := strings.Cut(value, ":/")
	return server
}

// ObjectIdentifier names a thing the way its own system does, level by level, such as ("namespace", "media"). The levels stay apart whatever they hold. In says which system it is.
func ObjectIdentifier(levels ...string) (Identifier, bool) {
	value, ok := escapeParts(levels)
	if !ok {
		return Identifier{}, false
	}
	return bounded(Identifier{Kind: IdentifierObject, Value: value})
}

// Clean reads the identifier anew and returns it as its own function writes it, or false when it is none. Marmot does the same with every identifier it is sent.
func (i Identifier) Clean() (Identifier, bool) {
	if i.Scope != "" && (len(i.Scope) > maxScope || !placePattern.MatchString(i.Scope)) {
		return Identifier{}, false
	}
	var clean Identifier
	var ok bool
	switch i.Kind {
	case IdentifierHost:
		clean, ok = HostIdentifier(i.Value)
	case IdentifierRepository:
		clean, ok = RepositoryIdentifier(i.Value)
	case IdentifierImage:
		clean, ok = ImageIdentifier(i.Value)
	case IdentifierVolume, IdentifierObject:
		server, rest := "", i.Value
		if i.Kind == IdentifierVolume {
			server = volumeServer(i.Value)
			rest = strings.TrimPrefix(strings.TrimPrefix(rest, server), ":/")
		}
		levels := strings.Split(rest, "/")
		for n, level := range levels {
			plain, err := url.PathUnescape(level)
			if err != nil {
				return Identifier{}, false
			}
			levels[n] = plain
		}
		if i.Kind == IdentifierObject {
			clean, ok = ObjectIdentifier(levels...)
		} else if escaped, fits := escapeParts(levels); fits {
			// A level of a path holds no slash, so one that does was not written by VolumeIdentifier.
			if clean, ok = VolumeIdentifier(server, strings.Join(levels, "/")); ok && !strings.HasSuffix(clean.Value, ":/"+escaped) {
				ok = false
			}
		}
	}
	if !ok {
		return Identifier{}, false
	}
	clean.Scope = i.Scope
	return clean, true
}

// Clean is Identifier.Clean for a pointer, which is also none when its relation or evidence isn't on the list.
func (p Pointer) Clean() (Pointer, bool) {
	clean, ok := p.Identifier.Clean()
	if !ok || !slices.Contains(relations, p.Relation) || !slices.Contains(evidences, p.Evidence) {
		return Pointer{}, false
	}
	return clean.As(p.Relation, p.Evidence), true
}

// CleanIdentifiers returns the identifiers that are some, each once.
func CleanIdentifiers(sent []Identifier) []Identifier {
	return cleanAll(sent, Identifier.Clean)
}

// CleanPointers returns the pointers that are some, each once.
func CleanPointers(sent []Pointer) []Pointer {
	return cleanAll(sent, Pointer.Clean)
}

func cleanAll[T comparable](sent []T, clean func(T) (T, bool)) []T {
	var kept []T
	seen := make(map[T]bool, len(sent))
	for _, s := range sent {
		if c, ok := clean(s); ok && !seen[c] {
			seen[c] = true
			kept = append(kept, c)
		}
	}
	return kept
}

// cleanIdentifiers cleans every identifier of a result before it leaves the plugin, so that no credential in one does. What is no identifier is left out without a word, since its text could be a secret.
func (r *DiscoveryResult) cleanIdentifiers() {
	if r == nil {
		return
	}
	r.ReachedAt = CleanIdentifiers(r.ReachedAt)
	for i := range r.Assets {
		a := &r.Assets[i]
		a.AnswersTo, a.PointsAt = CleanIdentifiers(a.AnswersTo), CleanPointers(a.PointsAt)
	}
}

// splitAddress takes an address apart without ever giving away what it cuts: it returns no error, since one would quote the text.
func splitAddress(address string) (scheme, host, port, path string, ok bool) {
	address = strings.TrimSpace(address)
	if address == "" || len(address) > maxAddress || strings.ContainsFunc(address, func(r rune) bool {
		return r > unicode.MaxASCII || r <= ' ' || r == 0x7f || r == '\\'
	}) {
		return "", "", "", "", false
	}
	rest := address
	if before, after, found := strings.Cut(address, "://"); found {
		scheme, rest = strings.ToLower(before), after
		if !schemePattern.MatchString(scheme) {
			return "", "", "", "", false
		}
	}
	authority := rest
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		authority, path = rest[:end], rest[end:]
		// An @ this late can mean that the password holds a slash, and what was read as the host is part of it.
		if strings.Contains(path, "@") {
			return "", "", "", "", false
		}
		path, _, _ = strings.Cut(path, "?")
		path, _, _ = strings.Cut(path, "#")
	}
	authority = authority[strings.LastIndex(authority, "@")+1:]
	if host, port, ok = splitHost(authority); !ok {
		return "", "", "", "", false
	}
	return scheme, host, port, path, true
}

func splitHost(authority string) (host, port string, ok bool) {
	host = authority
	if addr, err := netip.ParseAddr(authority); err != nil || !addr.Is6() {
		switch {
		case strings.HasPrefix(authority, "["):
			end := strings.Index(authority, "]")
			if end < 0 || authority[end+1:] != "" && authority[end+1] != ':' {
				return "", "", false
			}
			host, port = authority[1:end], strings.TrimPrefix(authority[end+1:], ":")
			if !strings.Contains(host, ":") {
				return "", "", false
			}
		case strings.Contains(authority, ":"):
			host, port, _ = strings.Cut(authority, ":")
			if port == "" {
				return "", "", false
			}
		}
	}
	if port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return "", "", false
		}
		port = strconv.FormatUint(n, 10)
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		if addr.Zone() != "" || !addr.IsGlobalUnicast() {
			return "", "", false
		}
		return addr.String(), port, true
	}
	if len(host) > maxHost || !hostPattern.MatchString(host) || numericPattern.MatchString(host[strings.LastIndex(host, ".")+1:]) ||
		slices.Contains(everywhere, host) || strings.HasSuffix(host, ".localhost") {
		return "", "", false
	}
	return host, port, true
}

func joinHost(host, port string) string {
	if port == "" {
		if strings.Contains(host, ":") {
			return "[" + host + "]"
		}
		return host
	}
	return net.JoinHostPort(host, port)
}

func hasDotLevel(path string) bool {
	return slices.ContainsFunc(strings.Split(path, "/"), func(level string) bool { return level == "." || level == ".." })
}

// escapeParts joins levels with slashes so that they come apart again. A level nobody could read as it is written is none.
func escapeParts(levels []string) (string, bool) {
	if len(levels) == 0 {
		return "", false
	}
	escaped := make([]string, len(levels))
	for i, level := range levels {
		if level == "" || strings.TrimSpace(level) != level || strings.ContainsFunc(level, func(r rune) bool { return r == unicode.ReplacementChar || !unicode.IsPrint(r) }) {
			return "", false
		}
		escaped[i] = url.PathEscape(level)
	}
	return strings.Join(escaped, "/"), true
}

func bounded(i Identifier) (Identifier, bool) {
	if len(i.Value) > maxIdentifier {
		return Identifier{}, false
	}
	return i, true
}
