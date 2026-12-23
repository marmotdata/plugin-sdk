package pluginsdk

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// plainSource implements nothing optional.
type plainSource struct{}

func (plainSource) Validate(config RawConfig) (RawConfig, error) { return config, nil }
func (plainSource) Discover(context.Context, RawConfig) (*DiscoveryResult, error) {
	return &DiscoveryResult{}, nil
}

// previewSource also implements DataFetcher.
type previewSource struct{ plainSource }

func (previewSource) FetchSampleData(context.Context, RawConfig, *Asset) ([]string, [][]any, error) {
	return nil, nil, nil
}

// querySource also implements Querier.
type querySource struct{ plainSource }

func (querySource) PlanQuery(context.Context, RawConfig, QueryRequest) (*QueryPlan, error) {
	return nil, nil
}

func (querySource) ExecuteQuery(context.Context, RawConfig, QueryRequest, func(QueryResultChunk) error) error {
	return nil
}

// toolSource also implements Toolset, with an empty manifest.
type toolSource struct{ plainSource }

func (toolSource) Tools() []ToolSpec { return nil }
func (toolSource) PlanTool(context.Context, RawConfig, ToolRequest) (*ToolPlan, error) {
	return nil, nil
}

func (toolSource) ExecuteTool(context.Context, RawConfig, ToolRequest) (*ToolResult, error) {
	return nil, nil
}

// watchSource also implements Watcher, with an empty manifest.
type watchSource struct{ plainSource }

func (watchSource) Triggers() []TriggerSpec { return nil }
func (watchSource) Watch(context.Context, RawConfig, string, map[string]any, func(TriggerEvent) error) error {
	return nil
}

func manifestDeclaring(capabilities string) []byte {
	return []byte("schema_version: 1\nname: orders\ndisplay_name: Orders\npermissions:\n  network:\n    - host: api.example.com\n      port: 443\n  capabilities: [" + capabilities + "]\n")
}

func TestServeWithoutAManifestDeclaresNothing(t *testing.T) {
	config := &ServeConfig{Meta: Meta{ID: "orders", Permissions: &Permissions{Capabilities: []Capability{CapabilityQuery}}}, Source: querySource{}}
	require.NoError(t, prepareServe(config))
	assert.Nil(t, config.Meta.Permissions, "permissions come from the manifest alone, never from the Meta a plugin passes")
	assert.True(t, config.Meta.SupportsQuery)
	assert.Equal(t, []string{HostCapabilityBrokeredNet, HostCapabilityIdentity}, config.Meta.HostCapabilities)
	assert.Equal(t, ProtocolVersion, config.Meta.ProtocolVersion)
}

func TestServeFillsMetaFromTheManifest(t *testing.T) {
	config := &ServeConfig{Source: plainSource{}, Manifest: []byte(validManifestFor("orders", ""))}
	require.NoError(t, prepareServe(config))
	assert.Equal(t, "orders", config.Meta.ID)
	assert.Equal(t, "Orders", config.Meta.Name)
	assert.Equal(t, "Catalogs orders", config.Meta.Description)
	assert.Equal(t, "warehouse", config.Meta.Category)
	assert.Equal(t, "orders", config.Meta.Icon)
	assert.Equal(t, ">=0.16.0", config.Meta.MarmotVersion)
	require.NotNil(t, config.Meta.Permissions)
	assert.Equal(t, []NetworkRule{{Host: "api.example.com", Port: 443}}, config.Meta.Permissions.Network)

	// The same values in Meta are fine.
	config = &ServeConfig{Meta: Meta{ID: "orders", Name: "Orders"}, Source: plainSource{}, Manifest: []byte(validManifestFor("orders", ""))}
	require.NoError(t, prepareServe(config))
}

// brokenGlassSource declares a break-glass tool below the highest risk.
type brokenGlassSource struct{ toolSource }

func (brokenGlassSource) Tools() []ToolSpec {
	spec := scaleSpec()
	spec.Path = PathBreakGlass
	return []ToolSpec{spec}
}

func TestServeRefusesABreakGlassToolBelowTheHighestRisk(t *testing.T) {
	err := prepareServe(&ServeConfig{Source: brokenGlassSource{}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "a break_glass tool must be risk 3")
}

func validManifestFor(name, capabilities string) string {
	return "schema_version: 1\nname: " + name + "\ndisplay_name: Orders\ndescription: Catalogs orders\ncategory: warehouse\nicon: orders\nmarmot_version: \">=0.16.0\"\npermissions:\n  network:\n    - host: api.example.com\n      port: 443\n  capabilities: [" + capabilities + "]\n"
}

func TestServeRefusesAMetaThatContradictsTheManifest(t *testing.T) {
	cases := map[string]Meta{
		"name":           {ID: "invoices"},
		"display_name":   {Name: "Invoices"},
		"description":    {Description: "Something else"},
		"category":       {Category: "storage"},
		"icon":           {Icon: "invoices"},
		"marmot_version": {MarmotVersion: ">=0.1.0"},
	}
	for field, meta := range cases {
		t.Run(field, func(t *testing.T) {
			err := prepareServe(&ServeConfig{Meta: meta, Source: plainSource{}, Manifest: []byte(validManifestFor("orders", ""))})
			require.Error(t, err)
			assert.Contains(t, err.Error(), field+" is")
		})
	}
}

func TestServeRefusesAnInvalidManifest(t *testing.T) {
	err := prepareServe(&ServeConfig{Source: plainSource{}, Manifest: []byte("schema_version: 1\nname: orders\npermissions:\n  network:\n    - host: \"*\"\n      port: 443\n")})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "every host")

	// An empty manifest is not the same as none: a plugin that passes one must pass a valid one.
	require.Error(t, prepareServe(&ServeConfig{Source: plainSource{}, Manifest: []byte{}}))
}

func TestServeHoldsTheSourceToItsDeclaredCapabilities(t *testing.T) {
	cases := []struct {
		name       string
		source     Source
		capability Capability
		iface      string
	}{
		{"data preview", previewSource{}, CapabilityDataPreview, "DataFetcher"},
		{"query", querySource{}, CapabilityQuery, "Querier"},
		{"tools", toolSource{}, CapabilityTools, "Toolset"},
		{"triggers", watchSource{}, CapabilityTriggers, "Watcher"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			declared := &ServeConfig{Source: tc.source, Manifest: manifestDeclaring(string(tc.capability))}
			require.NoError(t, prepareServe(declared))

			err := prepareServe(&ServeConfig{Source: tc.source, Manifest: manifestDeclaring("")})
			require.Error(t, err, "implemented but not declared")
			assert.Contains(t, err.Error(), "implements "+tc.iface)
			assert.Contains(t, err.Error(), `add "`+string(tc.capability)+`"`)

			err = prepareServe(&ServeConfig{Source: plainSource{}, Manifest: manifestDeclaring(string(tc.capability))})
			require.Error(t, err, "declared but not implemented")
			assert.Contains(t, err.Error(), "does not implement "+tc.iface)

			// Without a manifest the same Source starts as it always did.
			require.NoError(t, prepareServe(&ServeConfig{Meta: Meta{ID: "orders"}, Source: tc.source}))
		})
	}
}

func TestDeclaredSections(t *testing.T) {
	full := &DiscoveryResult{
		Assets:        []Asset{{}},
		Lineage:       []LineageEdge{{}},
		Documentation: []Documentation{{}},
		Statistics:    []Statistic{{}},
		RunHistory:    []AssetRunHistory{{}},
		GlossaryTerms: []GlossaryTerm{{}},
		ZoneBindings:  []ZoneBinding{{}},
	}
	require.NoError(t, checkDeclaredSections(nil, full), "a plugin that declares nothing is not checked")

	all := &Permissions{Capabilities: []Capability{CapabilityDocumentation, CapabilityStatistics, CapabilityRunHistory, CapabilityGlossary, CapabilityZoneBindings}}
	require.NoError(t, checkDeclaredSections(all, full))

	// Assets and lineage need no declaration, and neither does a declared section left empty.
	require.NoError(t, checkDeclaredSections(&Permissions{}, &DiscoveryResult{Assets: []Asset{{}}, Lineage: []LineageEdge{{}}}))
	require.NoError(t, checkDeclaredSections(all, &DiscoveryResult{}))
	require.NoError(t, checkDeclaredSections(all, nil))

	for _, missing := range all.Capabilities {
		var declared []Capability
		for _, capability := range all.Capabilities {
			if capability != missing {
				declared = append(declared, capability)
			}
		}
		err := checkDeclaredSections(&Permissions{Capabilities: declared}, full)
		require.Error(t, err, missing)
		assert.Contains(t, err.Error(), "does not declare the "+string(missing)+" capability")
	}
}
