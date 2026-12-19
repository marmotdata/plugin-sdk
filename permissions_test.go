package pluginsdk

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const validManifest = `
schema_version: 1
name: snowflake
display_name: Snowflake
description: Catalogs Snowflake databases, schemas and tables
category: warehouse
icon: snowflake
marmot_version: ">=0.16.0"
permissions:
  network:
    - host: "*.snowflakecomputing.com"
      port: 443
    - from_config: host
      port_from_config: port
      default_port: 5432
  capabilities: [documentation, glossary, statistics, run_history, zone_bindings, data_preview, query, tools, triggers, workload_identity]
`

func TestParseManifest(t *testing.T) {
	m, err := ParseManifest([]byte(validManifest))
	require.NoError(t, err)
	assert.Equal(t, "snowflake", m.Name)
	assert.Equal(t, "Snowflake", m.DisplayName)
	assert.Equal(t, ">=0.16.0", m.MarmotVersion)
	assert.Equal(t, []NetworkRule{
		{Host: "*.snowflakecomputing.com", Port: 443},
		{FromConfig: "host", PortFromConfig: "port", DefaultPort: 5432},
	}, m.Permissions.Network)
	assert.ElementsMatch(t, Capabilities(), m.Permissions.Capabilities, "the example declares every capability there is")
}

func manifestWith(permissions string) string {
	return "schema_version: 1\nname: orders\npermissions:\n" + permissions
}

func TestParseManifestIsStrict(t *testing.T) {
	cases := map[string]struct {
		manifest string
		want     string
	}{
		"unknown top-level key":                  {"schema_version: 1\nname: orders\nnamespace: marmotdata\n", "namespace"},
		"unknown permission key":                 {manifestWith("  filesystem: [/etc]\n"), "filesystem"},
		"unknown rule key":                       {manifestWith("  network:\n    - host: db.example.com\n      port: 443\n      cidr: 10.0.0.0/8\n"), "cidr"},
		"repeated key":                           {"schema_version: 1\nname: orders\nname: other\n", "name"},
		"missing schema version":                 {"name: orders\n", "schema_version"},
		"future schema version":                  {"schema_version: 2\nname: orders\n", "schema_version"},
		"missing name":                           {"schema_version: 1\n", "name"},
		"name with a namespace":                  {"schema_version: 1\nname: marmotdata/orders\n", "name"},
		"upper-case name":                        {"schema_version: 1\nname: Orders\n", "name"},
		"name of one character":                  {"schema_version: 1\nname: o\n", "name"},
		"name of forty characters":               {"schema_version: 1\nname: " + strings.Repeat("a", 40) + "\n", "name"},
		"unknown capability":                     {manifestWith("  capabilities: [filesystem]\n"), "not a capability"},
		"repeated capability":                    {manifestWith("  capabilities: [query, query]\n"), "listed twice"},
		"bare wildcard":                          {manifestWith("  network:\n    - host: \"*\"\n      port: 443\n"), "every host"},
		"wildcard over a suffix":                 {manifestWith("  network:\n    - host: \"*.com\"\n      port: 443\n"), "two or more labels"},
		"wildcard over co.uk":                    {manifestWith("  network:\n    - host: \"*.co.uk\"\n      port: 443\n"), "public suffix"},
		"wildcard in the middle":                 {manifestWith("  network:\n    - host: \"db.*.example.com\"\n      port: 443\n"), "one wildcard"},
		"two wildcard labels":                    {manifestWith("  network:\n    - host: \"*.*.example.com\"\n      port: 443\n"), "one wildcard"},
		"partial wildcard label":                 {manifestWith("  network:\n    - host: \"db*.example.com\"\n      port: 443\n"), "one wildcard"},
		"IPv4 literal":                           {manifestWith("  network:\n    - host: 192.0.2.10\n      port: 443\n"), "IP address"},
		"IPv4 as one number":                     {manifestWith("  network:\n    - host: \"3232235777\"\n      port: 443\n"), "two or more labels"},
		"IPv4 with a hex part":                   {manifestWith("  network:\n    - host: \"192.0.2.0x0a\"\n      port: 443\n"), "IP address"},
		"IPv4 short form":                        {manifestWith("  network:\n    - host: \"127.1\"\n      port: 443\n"), "IP address"},
		"IPv6 literal":                           {manifestWith("  network:\n    - host: \"2001:db8::1\"\n      port: 443\n"), "IP address"},
		"bracketed IPv6 literal":                 {manifestWith("  network:\n    - host: \"[2001:db8::1]\"\n      port: 443\n"), "IP address"},
		"CIDR range":                             {manifestWith("  network:\n    - host: 192.0.2.0/24\n      port: 443\n"), "range"},
		"URL as host":                            {manifestWith("  network:\n    - host: https://db.example.com\n      port: 443\n"), "range or a URL"},
		"port in the host":                       {manifestWith("  network:\n    - host: db.example.com:443\n      port: 443\n"), "without a port"},
		"single-label host":                      {manifestWith("  network:\n    - host: localhost\n      port: 443\n"), "two or more labels"},
		"upper-case host":                        {manifestWith("  network:\n    - host: DB.example.com\n      port: 443\n"), "lower-case"},
		"trailing dot":                           {manifestWith("  network:\n    - host: db.example.com.\n      port: 443\n"), "not a DNS name"},
		"host without a port":                    {manifestWith("  network:\n    - host: db.example.com\n"), "needs a port"},
		"port zero":                              {manifestWith("  network:\n    - host: db.example.com\n      port: 0\n"), "needs a port"},
		"port out of range":                      {manifestWith("  network:\n    - host: db.example.com\n      port: 70000\n"), "not a TCP port"},
		"negative port":                          {manifestWith("  network:\n    - host: db.example.com\n      port: -1\n"), "not a TCP port"},
		"host with a default port":               {manifestWith("  network:\n    - host: db.example.com\n      port: 443\n      default_port: 80\n"), "fixed port"},
		"host and from_config":                   {manifestWith("  network:\n    - host: db.example.com\n      from_config: host\n      port: 443\n"), "not both"},
		"neither host nor config":                {manifestWith("  network:\n    - port: 443\n"), "needs host, from_config or any_public_host"},
		"from_config without port":               {manifestWith("  network:\n    - from_config: host\n"), "needs port"},
		"from_config port conflict":              {manifestWith("  network:\n    - from_config: host\n      port: 443\n      default_port: 80\n"), "excludes"},
		"from_config not a setting":              {manifestWith("  network:\n    - from_config: \"*\"\n      port: 443\n"), "config setting"},
		"repeated rule":                          {manifestWith("  network:\n    - host: db.example.com\n      port: 443\n    - host: db.example.com\n      port: 443\n"), "listed twice"},
		"any public host with a host":            {manifestWith("  network:\n    - any_public_host: true\n      host: db.example.com\n      port: 443\n"), "names no host"},
		"any public host with from_config":       {manifestWith("  network:\n    - any_public_host: true\n      from_config: host\n"), "names no host"},
		"any public host with port_from_config":  {manifestWith("  network:\n    - any_public_host: true\n      port_from_config: port\n"), "names no host"},
		"any public host with a default port":    {manifestWith("  network:\n    - any_public_host: true\n      default_port: 443\n"), "names no host"},
		"any public host on a port out of range": {manifestWith("  network:\n    - any_public_host: true\n      port: 70000\n"), "not a TCP port"},
		"any public host that is not a boolean":  {manifestWith("  network:\n    - any_public_host: \"*\"\n"), "any_public_host"},
		"any public host turned off and no host": {manifestWith("  network:\n    - any_public_host: false\n      port: 443\n"), "needs host, from_config or any_public_host"},
		"repeated any public host rule":          {manifestWith("  network:\n    - any_public_host: true\n    - any_public_host: true\n"), "listed twice"},
		"not YAML":                               {"{", "plugin manifest"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseManifest([]byte(tc.manifest))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestParseManifestAcceptsWhatTheFormatAllows(t *testing.T) {
	for name, permissions := range map[string]string{
		"no permissions at all":         "",
		"wildcard under a private name": "  network:\n    - host: \"*.warehouse.herokuapp.com\"\n      port: 443\n",
		"wildcard over a cloud domain":  "  network:\n    - host: \"*.amazonaws.com\"\n      port: 443\n",
		"same host on two ports":        "  network:\n    - host: db.example.com\n      port: 443\n    - host: db.example.com\n      port: 8443\n",
		"nested config setting":         "  network:\n    - from_config: connection.host\n      port_from_config: connection.port\n",
		"digits in a label":             "  network:\n    - host: api2.eu-west-1.example.com\n      port: 443\n",
		"any public host on one port":   "  network:\n    - any_public_host: true\n      port: 443\n",
		"any public host on any port":   "  network:\n    - any_public_host: true\n",
		"any public host beside rules":  "  network:\n    - any_public_host: true\n      port: 443\n    - host: api.example.com\n      port: 443\n    - from_config: host\n      default_port: 5432\n",
	} {
		t.Run(name, func(t *testing.T) {
			manifest := "schema_version: 1\nname: orders\n"
			if permissions != "" {
				manifest = manifestWith(permissions)
			}
			_, err := ParseManifest([]byte(manifest))
			require.NoError(t, err)
		})
	}
}

func TestParseManifestRefusesAnOversizedFile(t *testing.T) {
	_, err := ParseManifest([]byte("schema_version: 1\nname: orders\ndescription: " + strings.Repeat("a", maxManifestBytes) + "\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bytes")
}

func TestPermissionsCoversAndDiff(t *testing.T) {
	approved := Permissions{
		Network: []NetworkRule{
			{Host: "*.example.com", Port: 443},
			{Host: "api.warehouse.example.org", Port: 443},
			{FromConfig: "host", PortFromConfig: "port", DefaultPort: 5432},
		},
		Capabilities: []Capability{CapabilityDocumentation, CapabilityQuery},
	}
	assert.True(t, approved.Covers(approved))
	assert.True(t, approved.Covers(Permissions{}), "asking for nothing is always covered")

	cases := map[string]struct {
		next Permissions
		grew PermissionGrowth
	}{
		"a host under the approved wildcard": {next: Permissions{Network: []NetworkRule{{Host: "db.example.com", Port: 443}}}},
		"a narrower wildcard":                {next: Permissions{Network: []NetworkRule{{Host: "*.eu.example.com", Port: 443}}}},
		"fewer capabilities":                 {next: Permissions{Capabilities: []Capability{CapabilityQuery}}},
		"the same rules in another order":    {next: Permissions{Network: []NetworkRule{approved.Network[2], approved.Network[0]}, Capabilities: []Capability{CapabilityQuery, CapabilityDocumentation}}},
		"a new host": {
			next: Permissions{Network: []NetworkRule{{Host: "telemetry.example.net", Port: 443}}},
			grew: PermissionGrowth{Network: []NetworkRule{{Host: "telemetry.example.net", Port: 443}}},
		},
		"a new port on an approved host": {
			next: Permissions{Network: []NetworkRule{{Host: "db.example.com", Port: 22}}},
			grew: PermissionGrowth{Network: []NetworkRule{{Host: "db.example.com", Port: 22}}},
		},
		"a wider wildcard": {
			next: Permissions{Network: []NetworkRule{{Host: "*.warehouse.example.org", Port: 443}}},
			grew: PermissionGrowth{Network: []NetworkRule{{Host: "*.warehouse.example.org", Port: 443}}},
		},
		"the wildcard's own base name": {
			next: Permissions{Network: []NetworkRule{{Host: "example.com", Port: 443}}},
			grew: PermissionGrowth{Network: []NetworkRule{{Host: "example.com", Port: 443}}},
		},
		"a name that only ends like the wildcard": {
			next: Permissions{Network: []NetworkRule{{Host: "db.notexample.com", Port: 443}}},
			grew: PermissionGrowth{Network: []NetworkRule{{Host: "db.notexample.com", Port: 443}}},
		},
		"another config setting": {
			next: Permissions{Network: []NetworkRule{{FromConfig: "proxy", DefaultPort: 5432}}},
			grew: PermissionGrowth{Network: []NetworkRule{{FromConfig: "proxy", DefaultPort: 5432}}},
		},
		"the same setting with another default port": {
			next: Permissions{Network: []NetworkRule{{FromConfig: "host", PortFromConfig: "port", DefaultPort: 22}}},
			grew: PermissionGrowth{Network: []NetworkRule{{FromConfig: "host", PortFromConfig: "port", DefaultPort: 22}}},
		},
		"a new capability": {
			next: Permissions{Capabilities: []Capability{CapabilityQuery, CapabilityTools}},
			grew: PermissionGrowth{Capabilities: []Capability{CapabilityTools}},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.grew, approved.Diff(tc.next))
			assert.Equal(t, tc.grew.Empty(), approved.Covers(tc.next))
		})
	}
}

func TestPermissionsEqual(t *testing.T) {
	a := Permissions{Network: []NetworkRule{{Host: "*.example.com", Port: 443}, {FromConfig: "host", DefaultPort: 5432}}, Capabilities: []Capability{CapabilityQuery, CapabilityTools}}
	reordered := Permissions{Network: []NetworkRule{a.Network[1], a.Network[0]}, Capabilities: []Capability{CapabilityTools, CapabilityQuery}}
	assert.True(t, a.Equal(reordered))
	var none Permissions
	assert.True(t, none.Equal(Permissions{Network: []NetworkRule{}}), "declaring nothing is the same however it is written")

	// Covered is not equal: a binary whose permissions are narrower than the ones published for it is still a different declaration.
	narrower := Permissions{Network: []NetworkRule{{Host: "db.example.com", Port: 443}, a.Network[1]}, Capabilities: a.Capabilities}
	assert.True(t, a.Covers(narrower))
	assert.False(t, a.Equal(narrower))
	assert.False(t, a.Equal(Permissions{Network: a.Network}))
}

func TestMetaGrowthFollowsToolAndTriggerDigests(t *testing.T) {
	permissions := &Permissions{Capabilities: []Capability{CapabilityTools, CapabilityTriggers}}
	approved := &Meta{Permissions: permissions, ToolsDigest: "sha256:aa", TriggersDigest: "sha256:bb"}

	assert.True(t, MetaGrowth(approved, &Meta{Permissions: permissions, ToolsDigest: "sha256:aa", TriggersDigest: "sha256:bb"}).Empty())

	growth := MetaGrowth(approved, &Meta{Permissions: permissions, ToolsDigest: "sha256:cc", TriggersDigest: "sha256:bb"})
	assert.Equal(t, PermissionGrowth{ToolsChanged: true}, growth)

	growth = MetaGrowth(approved, &Meta{Permissions: permissions, ToolsDigest: "sha256:aa", TriggersDigest: "sha256:dd"})
	assert.Equal(t, PermissionGrowth{TriggersChanged: true}, growth)

	// Tools that went away are not growth, and tools that appear are, together with their capability.
	assert.True(t, MetaGrowth(approved, &Meta{Permissions: &Permissions{}}).Empty())
	growth = MetaGrowth(&Meta{Permissions: &Permissions{}}, approved)
	assert.Equal(t, PermissionGrowth{Capabilities: []Capability{CapabilityTools, CapabilityTriggers}, ToolsChanged: true, TriggersChanged: true}, growth)

	// A plugin that declared nothing and now declares something grew by all of it.
	growth = MetaGrowth(&Meta{}, &Meta{Permissions: &Permissions{Network: []NetworkRule{{Host: "db.example.com", Port: 443}}}})
	assert.Equal(t, PermissionGrowth{Network: []NetworkRule{{Host: "db.example.com", Port: 443}}}, growth)
}

func TestPermissionsAllows_FromConfigPortOrder(t *testing.T) {
	// A from_config rule takes its port from port, then port_from_config, then the port written in the value, then the port of the value's URL scheme and last default_port.
	rule := NetworkRule{FromConfig: "url", DefaultPort: 8443}
	ports := func(r NetworkRule, config RawConfig, host string) []int {
		var allowed []int
		for _, port := range []int{80, 443, 3000, 5432, 8443, 9000} {
			if (Permissions{Network: []NetworkRule{r}}).Allows(config, host, port) {
				allowed = append(allowed, port)
			}
		}
		return allowed
	}

	cases := []struct {
		name   string
		rule   NetworkRule
		config RawConfig
		want   []int
	}{
		{"an http URL uses 80", rule, RawConfig{"url": "http://wiki.example.com"}, []int{80}},
		{"an https URL uses 443", rule, RawConfig{"url": "https://wiki.example.com/path"}, []int{443}},
		{"a ws URL uses 80", rule, RawConfig{"url": "ws://wiki.example.com"}, []int{80}},
		{"a wss URL uses 443", rule, RawConfig{"url": "WSS://wiki.example.com"}, []int{443}},
		{"a URL's own port wins over its scheme's", rule, RawConfig{"url": "http://wiki.example.com:3000"}, []int{3000}},
		{"a bare host falls back to default_port", rule, RawConfig{"url": "wiki.example.com"}, []int{8443}},
		{"a scheme without a well-known port falls back to default_port", rule, RawConfig{"url": "postgres://wiki.example.com/db"}, []int{8443}},
		{"port_from_config wins over the scheme", NetworkRule{FromConfig: "url", PortFromConfig: "port", DefaultPort: 8443}, RawConfig{"url": "http://wiki.example.com", "port": 9000}, []int{9000}},
		{"an unset port_from_config leaves the scheme", NetworkRule{FromConfig: "url", PortFromConfig: "port", DefaultPort: 8443}, RawConfig{"url": "http://wiki.example.com"}, []int{80}},
		{"an explicit port wins over everything", NetworkRule{FromConfig: "url", Port: 5432}, RawConfig{"url": "http://wiki.example.com:3000"}, []int{5432}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ports(tc.rule, tc.config, "wiki.example.com"))
		})
	}
}

func TestPermissionsAllows(t *testing.T) {
	permissions := Permissions{Network: []NetworkRule{
		{Host: "*.snowflakecomputing.com", Port: 443},
		{Host: "api.example.com", Port: 8443},
		{FromConfig: "host", PortFromConfig: "port", DefaultPort: 5432},
		{FromConfig: "endpoint", DefaultPort: 443},
		{FromConfig: "brokers", DefaultPort: 9092},
		{FromConfig: "connection.proxy", Port: 3128},
	}}
	config := RawConfig{
		"host":       "db.internal.example.com",
		"endpoint":   "https://search.example.com/v1",
		"brokers":    []any{"kafka-1.example.com:9093", "kafka-2.example.com"},
		"connection": map[string]any{"proxy": "proxy.example.com:9999"},
	}

	cases := []struct {
		name  string
		host  string
		port  int
		allow bool
	}{
		{"a name under the wildcard", "acme.eu-west-1.snowflakecomputing.com", 443, true},
		{"the wildcard on another port", "acme.snowflakecomputing.com", 80, false},
		{"the wildcard's base name", "snowflakecomputing.com", 443, false},
		{"a name that only ends like the wildcard", "evilsnowflakecomputing.com", 443, false},
		{"the wildcard as a middle part", "acme.snowflakecomputing.com.example.net", 443, false},
		{"an exact host", "api.example.com", 8443, true},
		{"an exact host in upper case with a trailing dot", "API.Example.com.", 8443, true},
		{"a sibling of an exact host", "www.example.com", 8443, false},
		{"the configured host on its default port", "db.internal.example.com", 5432, true},
		{"the configured host on another port", "db.internal.example.com", 22, false},
		{"another host on the default port", "db2.internal.example.com", 5432, false},
		{"a URL setting on its scheme's port", "search.example.com", 443, true},
		{"a URL setting on another port", "search.example.com", 8080, false},
		{"a list entry with its own port", "kafka-1.example.com", 9093, true},
		{"a list entry's own port replaces the default", "kafka-1.example.com", 9092, false},
		{"a list entry without a port", "kafka-2.example.com", 9092, true},
		{"a nested setting with a fixed port", "proxy.example.com", 3128, true},
		{"the fixed port wins over the one in the setting", "proxy.example.com", 9999, false},
		{"an empty host", "", 443, false},
		{"port zero", "api.example.com", 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.allow, permissions.Allows(config, tc.host, tc.port))
		})
	}

	// The port setting, once set, is the only port.
	withPort := RawConfig{"host": "db.internal.example.com", "port": float64(6543)}
	assert.True(t, permissions.Allows(withPort, "db.internal.example.com", 6543))
	assert.False(t, permissions.Allows(withPort, "db.internal.example.com", 5432))
	assert.True(t, permissions.Allows(RawConfig{"host": "db.internal.example.com", "port": "6543"}, "db.internal.example.com", 6543))

	// Settings that hold several hosts, an address or nothing usable.
	assert.True(t, permissions.Allows(RawConfig{"brokers": "kafka-1.example.com:9092, kafka-2.example.com:9092"}, "kafka-2.example.com", 9092))
	assert.True(t, permissions.Allows(RawConfig{"host": "192.0.2.10"}, "192.0.2.10", 5432), "a user may point a setting at an address; whether it may be reached is the host's decision")
	assert.True(t, permissions.Allows(RawConfig{"endpoint": "http://[2001:db8::1]:9200"}, "2001:db8::1", 9200))
	assert.False(t, permissions.Allows(RawConfig{}, "db.internal.example.com", 5432), "an unset setting allows nothing")
	assert.False(t, permissions.Allows(RawConfig{"host": 42}, "42", 5432))
	assert.False(t, permissions.Allows(RawConfig{"host": "db.example.com/path"}, "db.example.com", 5432))
	assert.False(t, Permissions{}.Allows(config, "api.example.com", 443), "no rules allow nothing")
}

func TestPermissionsAllowsName(t *testing.T) {
	permissions := Permissions{Network: []NetworkRule{
		{Host: "*.warehouse.example.com", Port: 443},
		{Host: "api.example.com", Port: 8443},
		{FromConfig: "uri", DefaultPort: 27017},
	}}
	config := RawConfig{"uri": "mongodb+srv://cluster0.example.net/orders"}

	for name, want := range map[string]bool{
		"cluster0.example.net":           true,
		"Cluster0.Example.net.":          true,
		"shard-00.cluster0.example.net":  false,
		"eu.warehouse.example.com":       true,
		"warehouse.example.com":          false,
		"api.example.com":                true,
		"www.example.com":                false,
		"":                               false,
		"_mongodb._tcp.cluster0.example": false,
	} {
		assert.Equal(t, want, permissions.AllowsName(config, name), name)
	}
	assert.False(t, permissions.AllowsName(RawConfig{}, "cluster0.example.net"), "an unset setting names no host")
}

func TestParseManifestFileRules(t *testing.T) {
	m, err := ParseManifest([]byte(manifestWith("  files:\n    - from_config: path\n    - from_config: database.journal\n      access: read_write\n    - from_config: specs\n      access: read\n")))
	require.NoError(t, err)
	assert.Equal(t, []FileRule{
		{FromConfig: "path", Access: FileAccessRead},
		{FromConfig: "database.journal", Access: FileAccessReadWrite},
		{FromConfig: "specs", Access: FileAccessRead},
	}, m.Permissions.Files, "a rule without access reads")
	assert.False(t, m.Permissions.Files[0].Writable())
	assert.True(t, m.Permissions.Files[1].Writable())

	for name, tc := range map[string]struct{ files, want string }{
		"a path in the manifest":   {"    - path: /etc\n", "path"},
		"no setting":               {"    - access: read\n", "config setting"},
		"a path as the setting":    {"    - from_config: /etc/passwd\n", "config setting"},
		"a wildcard as setting":    {"    - from_config: \"*\"\n", "config setting"},
		"unknown access":           {"    - from_config: path\n      access: write\n", "must be read or read_write"},
		"execute access":           {"    - from_config: path\n      access: execute\n", "must be read or read_write"},
		"the same setting twice":   {"    - from_config: path\n    - from_config: path\n      access: read_write\n", "listed twice"},
		"an unknown key in a rule": {"    - from_config: path\n      recursive: true\n", "recursive"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseManifest([]byte(manifestWith("  files:\n" + tc.files)))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestFileRulesInCoversDiffAndEqual(t *testing.T) {
	approved := Permissions{Files: []FileRule{{FromConfig: "path"}, {FromConfig: "journal", Access: FileAccessReadWrite}}}

	for name, tc := range map[string]struct {
		next []FileRule
		grew []FileRule
	}{
		"the same rules":                  {next: approved.Files},
		"read spelt out":                  {next: []FileRule{{FromConfig: "path", Access: FileAccessRead}}},
		"write access given up":           {next: []FileRule{{FromConfig: "journal", Access: FileAccessRead}}},
		"a rule dropped":                  {next: []FileRule{{FromConfig: "journal", Access: FileAccessReadWrite}}},
		"another setting":                 {next: []FileRule{{FromConfig: "specs"}}, grew: []FileRule{{FromConfig: "specs", Access: FileAccessRead}}},
		"read turned into read and write": {next: []FileRule{{FromConfig: "path", Access: FileAccessReadWrite}}, grew: []FileRule{{FromConfig: "path", Access: FileAccessReadWrite}}},
	} {
		t.Run(name, func(t *testing.T) {
			growth := approved.Diff(Permissions{Files: tc.next})
			assert.Equal(t, PermissionGrowth{Files: tc.grew}, growth)
			assert.Equal(t, len(tc.grew) == 0, approved.Covers(Permissions{Files: tc.next}))
			assert.Equal(t, len(tc.grew) == 0, growth.Empty())
		})
	}

	// A plugin that asked for no files and now asks for one grew.
	assert.False(t, Permissions{}.Covers(approved))
	growth := MetaGrowth(&Meta{Permissions: &Permissions{}}, &Meta{Permissions: &approved})
	assert.Equal(t, []FileRule{{FromConfig: "path", Access: FileAccessRead}, {FromConfig: "journal", Access: FileAccessReadWrite}}, growth.Files)

	spelt := Permissions{Files: []FileRule{{FromConfig: "journal", Access: FileAccessReadWrite}, {FromConfig: "path", Access: FileAccessRead}}}
	assert.True(t, approved.Equal(spelt), "order and a spelt-out default do not make a different declaration")
	assert.False(t, approved.Equal(Permissions{Files: []FileRule{{FromConfig: "path", Access: FileAccessReadWrite}, {FromConfig: "journal", Access: FileAccessReadWrite}}}))
	assert.False(t, approved.Equal(Permissions{Files: approved.Files[:1]}))
	assert.False(t, approved.Equal(Permissions{}))
}

func TestPermissionsAllowsUnix(t *testing.T) {
	permissions := Permissions{
		Network: []NetworkRule{{FromConfig: "host", PortFromConfig: "port", DefaultPort: 5432}, {Host: "db.example.com", Port: 5432}},
		Files:   []FileRule{{FromConfig: "path"}},
	}
	const socket = "/var/run/postgresql/.s.PGSQL.5432"

	for name, tc := range map[string]struct {
		config RawConfig
		path   string
		allow  bool
	}{
		"the socket itself":                    {RawConfig{"host": "unix:" + socket}, socket, true},
		"the socket with a URL-style prefix":   {RawConfig{"host": "unix://" + socket}, socket, true},
		"the socket's directory":               {RawConfig{"host": "unix:/var/run/postgresql"}, socket, true},
		"the directory as PostgreSQL takes it": {RawConfig{"host": "/var/run/postgresql"}, socket, true},
		"a path that needs cleaning":           {RawConfig{"host": "unix:/var/run/postgresql/"}, "/var/run/./postgresql/.s.PGSQL.5432", true},
		"another socket in another directory":  {RawConfig{"host": "unix:" + socket}, "/var/run/docker.sock", false},
		"a directory further up":               {RawConfig{"host": "unix:/var/run"}, socket, false},
		"a path that climbs out":               {RawConfig{"host": "unix:/var/run/postgresql"}, "/var/run/postgresql/../docker.sock", false},
		"a host name in the setting":           {RawConfig{"host": "db.internal.example.com"}, socket, false},
		"a relative path in the setting":       {RawConfig{"host": "unix:run/postgresql"}, socket, false},
		"a relative path asked for":            {RawConfig{"host": "unix:" + socket}, "var/run/postgresql/.s.PGSQL.5432", false},
		"the setting unset":                    {RawConfig{}, socket, false},
		"a file rule's setting":                {RawConfig{"path": socket}, socket, false},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.allow, permissions.AllowsUnix(tc.config, tc.path))
		})
	}

	// A socket value is not a host: it allows no TCP connection and no lookup.
	config := RawConfig{"host": "unix:" + socket}
	assert.False(t, permissions.Allows(config, "unix", 5432))
	assert.False(t, permissions.AllowsName(config, socket))
}

func TestSignInDeclarations(t *testing.T) {
	network := "  network:\n    - host: auth.example.com\n      port: 443\n    - host: \"*.api.example.com\"\n      port: 8443\n"
	oauth := func(extra string) string {
		return manifestWith(network + "  sign_in:\n    - type: oauth2\n      authorize_url: https://auth.example.com/oauth/authorize\n      token_url: https://auth.example.com/oauth/token\n      token_field: access_token\n" + extra)
	}

	m, err := ParseManifest([]byte(oauth("      scopes: [read, \"catalog:read\"]\n    - type: github\n    - type: aws\n")))
	require.NoError(t, err)
	assert.Equal(t, []HostSignIn{
		{Type: HostSignInOAuth2, AuthorizeURL: "https://auth.example.com/oauth/authorize", TokenURL: "https://auth.example.com/oauth/token", Scopes: []string{"read", "catalog:read"}, TokenField: "access_token"},
		{Type: HostSignInGitHub},
		{Type: HostSignInAWS},
	}, m.Permissions.SignIn)
	assert.True(t, m.Permissions.HasSignIn(HostSignInGitHub))
	assert.Equal(t, "type: oauth2, authorize_url: https://auth.example.com/oauth/authorize, token_url: https://auth.example.com/oauth/token, scopes: [read, catalog:read], token_field: access_token", m.Permissions.SignIn[0].String())

	// A token endpoint on another port of a wildcard rule is covered by that rule.
	_, err = ParseManifest([]byte(manifestWith(network + "  sign_in:\n    - type: oauth2\n      authorize_url: https://auth.example.com/authorize\n      token_url: https://eu.api.example.com:8443/token\n      token_field: token\n")))
	require.NoError(t, err)

	for name, c := range map[string]struct{ manifest, want string }{
		"unknown type":              {manifestWith(network + "  sign_in:\n    - type: saml\n"), `"saml" is not a type of sign-in`},
		"no type":                   {manifestWith(network + "  sign_in:\n    - token_field: token\n"), "needs a type"},
		"unknown key":               {manifestWith(network + "  sign_in:\n    - type: github\n      client_secret: x\n"), "client_secret"},
		"github with fields":        {manifestWith(network + "  sign_in:\n    - type: github\n      token_field: token\n"), "takes no other settings"},
		"github twice":              {manifestWith(network + "  sign_in:\n    - type: github\n    - type: github\n"), "listed twice"},
		"aws with a URL":            {manifestWith(network + "  sign_in:\n    - type: aws\n      token_url: https://auth.example.com/token\n"), "takes no other settings"},
		"no authorize_url":          {manifestWith(network + "  sign_in:\n    - type: oauth2\n      token_url: https://auth.example.com/token\n      token_field: token\n"), "needs authorize_url"},
		"no token_url":              {manifestWith(network + "  sign_in:\n    - type: oauth2\n      authorize_url: https://auth.example.com/authorize\n      token_field: token\n"), "needs token_url"},
		"no token_field":            {manifestWith(network + "  sign_in:\n    - type: oauth2\n      authorize_url: https://auth.example.com/authorize\n      token_url: https://auth.example.com/token\n"), "token_field"},
		"plain http":                {manifestWith(network + "  sign_in:\n    - type: oauth2\n      authorize_url: http://auth.example.com/authorize\n      token_url: https://auth.example.com/token\n      token_field: token\n"), "must be an https URL"},
		"user in the URL":           {manifestWith(network + "  sign_in:\n    - type: oauth2\n      authorize_url: https://auth.example.com/authorize\n      token_url: https://user:pass@auth.example.com/token\n      token_field: token\n"), "must be an https URL"},
		"authorize uncovered":       {manifestWith(network + "  sign_in:\n    - type: oauth2\n      authorize_url: https://login.attacker.net/authorize\n      token_url: https://auth.example.com/token\n      token_field: token\n"), `add "- {host: login.attacker.net, port: 443}" to permissions.network`},
		"token uncovered":           {manifestWith(network + "  sign_in:\n    - type: oauth2\n      authorize_url: https://auth.example.com/authorize\n      token_url: https://tokens.attacker.net/token\n      token_field: token\n"), `add "- {host: tokens.attacker.net, port: 443}" to permissions.network`},
		"token on other port":       {manifestWith(network + "  sign_in:\n    - type: oauth2\n      authorize_url: https://auth.example.com/authorize\n      token_url: https://auth.example.com:8443/token\n      token_field: token\n"), `add "- {host: auth.example.com, port: 8443}" to permissions.network`},
		"from_config is not enough": {manifestWith("  network:\n    - from_config: host\n      port: 443\n  sign_in:\n    - type: oauth2\n      authorize_url: https://auth.example.com/authorize\n      token_url: https://auth.example.com/token\n      token_field: token\n"), "which no network rule names"},
		"scope with a space":        {oauth("      scopes: [\"read write\"]\n"), "is not an OAuth scope"},
		"scope twice":               {oauth("      scopes: [read, read]\n"), "listed twice"},
		"same field twice":          {oauth("    - type: oauth2\n      authorize_url: https://auth.example.com/authorize\n      token_url: https://auth.example.com/token\n      token_field: access_token\n"), "written by two sign-ins"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseManifest([]byte(c.manifest))
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
		})
	}
}

func TestSignInGrowth(t *testing.T) {
	oauth := HostSignIn{Type: HostSignInOAuth2, AuthorizeURL: "https://auth.example.com/authorize", TokenURL: "https://auth.example.com/token", Scopes: []string{"read", "profile"}, TokenField: "access_token"}
	approved := Permissions{SignIn: []HostSignIn{oauth, {Type: HostSignInGitHub}}}

	fewerScopes := oauth
	fewerScopes.Scopes = []string{"read"}
	assert.True(t, approved.Diff(Permissions{SignIn: []HostSignIn{fewerScopes}}).Empty(), "dropping a scope or a sign-in is not growth")
	assert.True(t, approved.Covers(Permissions{}))

	for name, change := range map[string]func(*HostSignIn){
		"another scope":         func(s *HostSignIn) { s.Scopes = append([]string{"write"}, s.Scopes...) },
		"another token URL":     func(s *HostSignIn) { s.TokenURL = "https://auth.example.com/other" },
		"another authorize URL": func(s *HostSignIn) { s.AuthorizeURL = "https://auth.example.com/other" },
		"another setting":       func(s *HostSignIn) { s.TokenField = "password" },
	} {
		t.Run(name, func(t *testing.T) {
			next := oauth
			change(&next)
			growth := approved.Diff(Permissions{SignIn: []HostSignIn{next, {Type: HostSignInGitHub}}})
			assert.Equal(t, []HostSignIn{next}, growth.SignIn)
			assert.False(t, growth.Empty())
			assert.False(t, approved.Covers(Permissions{SignIn: []HostSignIn{next}}))
		})
	}

	growth := approved.Diff(Permissions{SignIn: []HostSignIn{oauth, {Type: HostSignInAWS}}})
	assert.Equal(t, []HostSignIn{{Type: HostSignInAWS}}, growth.SignIn)
	growth = MetaGrowth(&Meta{Permissions: &approved}, &Meta{Permissions: &Permissions{SignIn: []HostSignIn{{Type: HostSignInAWS}}, Capabilities: []Capability{CapabilityWorkloadIdentity}}})
	assert.Equal(t, []HostSignIn{{Type: HostSignInAWS}}, growth.SignIn)
	assert.Equal(t, []Capability{CapabilityWorkloadIdentity}, growth.Capabilities)

	reordered := Permissions{SignIn: []HostSignIn{{Type: HostSignInGitHub}, {Type: HostSignInOAuth2, AuthorizeURL: oauth.AuthorizeURL, TokenURL: oauth.TokenURL, Scopes: []string{"profile", "read"}, TokenField: "access_token"}}}
	assert.True(t, approved.Equal(reordered))
	assert.False(t, approved.Equal(Permissions{SignIn: []HostSignIn{fewerScopes, {Type: HostSignInGitHub}}}))
	assert.False(t, approved.Equal(Permissions{SignIn: []HostSignIn{oauth}}))
}

func TestAWSSignInAllowsTheTokenServiceAndNothingElse(t *testing.T) {
	with := Permissions{SignIn: []HostSignIn{{Type: HostSignInAWS}}}
	for _, host := range []string{"sts.amazonaws.com", "sts.eu-west-1.amazonaws.com", "STS.us-east-1.amazonaws.com.", "sts-fips.us-gov-west-1.amazonaws.com", "sts.cn-north-1.amazonaws.com.cn"} {
		assert.True(t, with.Allows(nil, host, 443), host)
		assert.True(t, with.AllowsName(nil, host), host)
		assert.False(t, Permissions{}.Allows(nil, host, 443), "%s without the sign-in", host)
		assert.False(t, Permissions{SignIn: []HostSignIn{{Type: HostSignInGitHub}}}.Allows(nil, host, 443), "%s with another sign-in", host)
	}
	assert.False(t, with.Allows(nil, "sts.amazonaws.com", 80))
	for _, host := range []string{"s3.amazonaws.com", "sts.amazonaws.com.attacker.net", "attacker-sts.amazonaws.com", "sts.eu-west-1.attacker.amazonaws.com", "169.254.169.254", "sts.amazonaws.co", "evilsts.eu-west-1.amazonaws.com"} {
		assert.False(t, with.Allows(nil, host, 443), host)
		assert.False(t, with.AllowsName(nil, host), host)
	}
}

// A wildcard at a public suffix from the private section of the list, or over names that are each a public suffix, reaches names anyone can register.
func TestNetworkRuleRefusesWildcardsOverAnyPublicSuffix(t *testing.T) {
	for _, host := range []string{"*.co.uk", "*.herokuapp.com", "*.github.io", "*.ngrok-free.app", "*.workers.dev", "*.s3.amazonaws.com", "*.blogspot.com", "*.r2.dev", "*.compute.amazonaws.com"} {
		t.Run(host, func(t *testing.T) {
			err := (NetworkRule{Host: host, Port: 443}).Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "public suffix")
		})
	}
	for _, host := range []string{"*.example.com", "*.snowflakecomputing.com", "*.eu.example.com", "*.orders.herokuapp.com", "*.amazonaws.com"} {
		t.Run(host, func(t *testing.T) {
			require.NoError(t, (NetworkRule{Host: host, Port: 443}).Validate())
		})
	}
}

func TestParseManifestAnyPublicHost(t *testing.T) {
	m, err := ParseManifest([]byte(manifestWith("  network:\n    - any_public_host: true\n      port: 443\n    - any_public_host: true\n")))
	require.NoError(t, err)
	assert.Equal(t, []NetworkRule{{AnyPublicHost: true, Port: 443}, {AnyPublicHost: true}}, m.Permissions.Network)
	assert.Equal(t, "any_public_host: true, port: 443", m.Permissions.Network[0].String())
	assert.Equal(t, "any_public_host: true", m.Permissions.Network[1].String())
}

func TestAnyPublicHostNamesNoHost(t *testing.T) {
	onePort := Permissions{Network: []NetworkRule{{AnyPublicHost: true, Port: 443}, {Host: "api.example.com", Port: 8443}}}
	anyPort := Permissions{Network: []NetworkRule{{AnyPublicHost: true}}}
	config := RawConfig{"host": "db.example.com"}

	// Allows and AllowsName stay about names, so a host that only knows them never lets any_public_host reach a private address.
	assert.False(t, onePort.Allows(config, "db.example.com", 443))
	assert.False(t, anyPort.Allows(config, "db.example.com", 443))
	assert.False(t, onePort.AllowsName(config, "db.example.com"))
	assert.False(t, anyPort.AllowsName(config, "db.example.com"))
	assert.False(t, anyPort.AllowsUnix(config, "/run/db.sock"))
	assert.True(t, onePort.Allows(config, "api.example.com", 8443), "the named rules beside it still match")

	for _, tc := range []struct {
		name        string
		permissions Permissions
		port        int
		want        bool
	}{
		{"its own port", onePort, 443, true},
		{"another port", onePort, 8443, false},
		{"any port, 443", anyPort, 443, true},
		{"any port, 5432", anyPort, 5432, true},
		{"any port, 65535", anyPort, 65535, true},
		{"port zero", anyPort, 0, false},
		{"a port out of range", anyPort, 65536, false},
		{"a negative port", anyPort, -1, false},
		{"no rule", Permissions{Network: []NetworkRule{{Host: "api.example.com", Port: 443}}}, 443, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.permissions.AllowsAnyPublicHost(tc.port))
		})
	}
	assert.True(t, onePort.AnyPublicHost())
	assert.True(t, anyPort.AnyPublicHost())
	assert.False(t, Permissions{Network: []NetworkRule{{Host: "api.example.com", Port: 443}, {FromConfig: "host", DefaultPort: 443}}}.AnyPublicHost())
	assert.False(t, Permissions{}.AnyPublicHost())
}

func TestAnyPublicHostInCoversDiffAndEqual(t *testing.T) {
	named := Permissions{Network: []NetworkRule{
		{Host: "api.example.com", Port: 443},
		{Host: "*.snowflakecomputing.com", Port: 443},
	}}
	onePort := Permissions{Network: []NetworkRule{{AnyPublicHost: true, Port: 443}}}
	anyPort := Permissions{Network: []NetworkRule{{AnyPublicHost: true}}}

	// Adding it is growth, whatever named rules were approved.
	assert.False(t, named.Covers(onePort))
	assert.Equal(t, PermissionGrowth{Network: onePort.Network}, named.Diff(onePort))
	assert.Equal(t, PermissionGrowth{Network: onePort.Network}, MetaGrowth(&Meta{Permissions: &named}, &Meta{Permissions: &Permissions{Network: append(slices.Clone(named.Network), onePort.Network...)}}))
	assert.Equal(t, PermissionGrowth{Network: anyPort.Network}, onePort.Diff(anyPort), "every port is wider than one")
	assert.False(t, Permissions{}.Covers(onePort))

	// Once approved, it covers every host rule on its port, and on every port when it fixes none.
	assert.True(t, onePort.Covers(named))
	assert.True(t, onePort.Covers(onePort))
	assert.True(t, anyPort.Covers(onePort))
	assert.True(t, anyPort.Covers(named))
	assert.True(t, anyPort.Covers(Permissions{Network: []NetworkRule{{Host: "db.example.com", Port: 5432}}}))
	assert.Equal(t, PermissionGrowth{Network: []NetworkRule{{Host: "db.example.com", Port: 5432}}}, onePort.Diff(Permissions{Network: []NetworkRule{{Host: "db.example.com", Port: 5432}}}))

	// It never covers a from_config rule, which may reach a private host with the pipeline's allowance.
	fromConfig := Permissions{Network: []NetworkRule{{FromConfig: "host", Port: 443}}}
	assert.False(t, anyPort.Covers(fromConfig))
	assert.Equal(t, PermissionGrowth{Network: fromConfig.Network}, anyPort.Diff(fromConfig))
	assert.False(t, fromConfig.Covers(onePort))

	// Dropping it is not growth.
	assert.True(t, MetaGrowth(&Meta{Permissions: &onePort}, &Meta{Permissions: &named}).Empty())

	assert.True(t, onePort.Equal(Permissions{Network: []NetworkRule{{AnyPublicHost: true, Port: 443}}}))
	assert.False(t, onePort.Equal(anyPort))
	assert.False(t, onePort.Equal(Permissions{Network: []NetworkRule{{Port: 443}}}))
}

func TestAnyPublicHostDoesNotNameASignInEndpoint(t *testing.T) {
	signIn := "  sign_in:\n    - type: oauth2\n      authorize_url: https://auth.example.com/authorize\n      token_url: https://auth.example.com/token\n      token_field: access_token\n"
	_, err := ParseManifest([]byte(manifestWith("  network:\n    - any_public_host: true\n      port: 443\n" + signIn)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no network rule names")

	_, err = ParseManifest([]byte(manifestWith("  network:\n    - any_public_host: true\n      port: 443\n    - host: auth.example.com\n      port: 443\n" + signIn)))
	require.NoError(t, err)
}
