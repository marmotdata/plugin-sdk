package pluginsdk

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/hashicorp/go-hclog"
	goplugin "github.com/hashicorp/go-plugin"
)

const DumpMetadataFlag = "--dump-metadata"

// ServeConfig holds everything a plugin binary needs to serve itself to
// the Marmot host.
type ServeConfig struct {
	Meta   Meta
	Source Source
	// Manifest is the content of the plugin's marmot-plugin.yaml, embedded in the binary with go:embed. A plugin that sets it declares its permissions: Serve fills Meta from it and refuses to start a Source that does not match the capabilities it declares. Leave it nil for a plugin that declares nothing.
	Manifest []byte
}

// Serve hands the plugin over to go-plugin and blocks until the host shuts the plugin down or dies. When the host dies the context of every call in flight is cancelled, the calls have five seconds to return and Serve then returns so the process can exit; main has two more seconds before the process is ended. Call it from the plugin's main function:
//
//	func main() {
//	    pluginsdk.Serve(&pluginsdk.ServeConfig{
//	        Meta:   meta,
//	        Source: &Source{},
//	    })
//	}
func Serve(config *ServeConfig) {
	if err := prepareServe(config); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	if len(os.Args) > 1 && os.Args[1] == DumpMetadataFlag {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(config.Meta); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	logger := hclog.New(&hclog.LoggerOptions{
		Name:       config.Meta.ID,
		Level:      hclog.Info,
		Output:     os.Stderr,
		JSONFormat: true,
	})

	grpcServer := goplugin.DefaultGRPCServer
	if watch := newHostWatch(); watch != nil {
		grpcServer = watch.newServer
		defer watch.served()
	}

	goplugin.Serve(&goplugin.ServeConfig{
		HandshakeConfig: Handshake,
		Plugins: map[string]goplugin.Plugin{
			PluginSetName: &sourcePlugin{meta: config.Meta, source: config.Source},
		},
		GRPCServer: grpcServer,
		Logger:     logger,
	})
}

// prepareServe fills the parts of Meta that Serve owns and checks everything that must stop a plugin before it serves a single call: a malformed tool or trigger manifest, and a plugin manifest that is invalid or does not match the Source.
func prepareServe(config *ServeConfig) error {
	_, config.Meta.SupportsDataPreview = config.Source.(DataFetcher)
	_, config.Meta.SupportsQuery = config.Source.(Querier)
	config.Meta.SupportsTools, config.Meta.Tools, config.Meta.ToolsDigest = false, nil, ""
	if toolset, ok := config.Source.(Toolset); ok {
		// The manifest is captured once, here, and every request is checked against this copy. A plugin with a malformed one does not start at all, rather than serving tools nobody can bound.
		specs := toolset.Tools()
		if err := ValidateManifest(specs); err != nil {
			return fmt.Errorf("invalid tool manifest: %w", err)
		}
		config.Meta.SupportsTools, config.Meta.Tools, config.Meta.ToolsDigest = true, specs, ManifestDigest(specs)
	}
	config.Meta.SupportsTriggers, config.Meta.Triggers, config.Meta.TriggersDigest = false, nil, ""
	if watcher, ok := config.Source.(Watcher); ok {
		// Captured once like the tool manifest, and every watch and event is checked against this copy.
		specs := watcher.Triggers()
		if err := ValidateTriggers(specs); err != nil {
			return fmt.Errorf("invalid trigger manifest: %w", err)
		}
		config.Meta.SupportsTriggers, config.Meta.Triggers, config.Meta.TriggersDigest = true, specs, TriggersDigest(specs)
	}
	config.Meta.ProtocolVersion = ProtocolVersion
	config.Meta.HostCapabilities = []string{HostCapabilityBrokeredNet, HostCapabilityIdentity}

	config.Meta.Permissions = nil
	if config.Manifest == nil {
		return nil
	}
	manifest, err := ParseManifest(config.Manifest)
	if err != nil {
		return err
	}
	if err := applyManifest(&config.Meta, manifest); err != nil {
		return err
	}
	return checkDeclaredInterfaces(&config.Meta)
}

// applyManifest copies the manifest into meta. The manifest is what a host reads before it runs the binary, so a Meta that says something else about the same plugin is refused; fields the plugin leaves empty in Meta are filled from the manifest.
func applyManifest(meta *Meta, manifest *Manifest) error {
	for _, field := range []struct {
		key        string
		meta       *string
		manifested string
	}{
		{"name", &meta.ID, manifest.Name},
		{"display_name", &meta.Name, manifest.DisplayName},
		{"description", &meta.Description, manifest.Description},
		{"category", &meta.Category, manifest.Category},
		{"icon", &meta.Icon, manifest.Icon},
		{"marmot_version", &meta.MarmotVersion, manifest.MarmotVersion},
	} {
		switch {
		case field.manifested == "":
		case *field.meta == "":
			*field.meta = field.manifested
		case *field.meta != field.manifested:
			return fmt.Errorf("plugin manifest: %s is %q in marmot-plugin.yaml but %q in the Meta passed to Serve; leave it out of Meta or make the two match", field.key, field.manifested, *field.meta)
		}
	}
	permissions := manifest.Permissions
	meta.Permissions = &permissions
	return nil
}

// checkDeclaredInterfaces holds a plugin that declares permissions to them: each optional interface its Source implements must be declared as a capability, and each such capability it declares must be implemented, so what an approver reads is what the plugin can do.
func checkDeclaredInterfaces(meta *Meta) error {
	for _, check := range []struct {
		capability  Capability
		implemented bool
		iface       string
	}{
		{CapabilityDataPreview, meta.SupportsDataPreview, "DataFetcher"},
		{CapabilityQuery, meta.SupportsQuery, "Querier"},
		{CapabilityTools, meta.SupportsTools, "Toolset"},
		{CapabilityTriggers, meta.SupportsTriggers, "Watcher"},
	} {
		declared := meta.Permissions.HasCapability(check.capability)
		switch {
		case check.implemented && !declared:
			return fmt.Errorf("plugin manifest: the Source implements %s but marmot-plugin.yaml does not declare the %s capability; add %q to permissions.capabilities", check.iface, check.capability, check.capability)
		case declared && !check.implemented:
			return fmt.Errorf("plugin manifest: marmot-plugin.yaml declares the %s capability but the Source does not implement %s; implement it or remove %q from permissions.capabilities", check.capability, check.iface, check.capability)
		}
	}
	return nil
}

// checkDeclaredSections refuses a discovery result that carries a section the plugin did not declare. A plugin without declared permissions is not checked.
func checkDeclaredSections(permissions *Permissions, result *DiscoveryResult) error {
	if permissions == nil || result == nil {
		return nil
	}
	for _, section := range []struct {
		capability Capability
		count      int
	}{
		{CapabilityDocumentation, len(result.Documentation)},
		{CapabilityStatistics, len(result.Statistics)},
		{CapabilityRunHistory, len(result.RunHistory)},
		{CapabilityGlossary, len(result.GlossaryTerms)},
		{CapabilityZoneBindings, len(result.ZoneBindings)},
	} {
		if section.count > 0 && !permissions.HasCapability(section.capability) {
			return fmt.Errorf("discovery returned %s but marmot-plugin.yaml does not declare the %s capability; add %q to permissions.capabilities or stop returning it", strings.ReplaceAll(string(section.capability), "_", " "), section.capability, section.capability)
		}
	}
	return nil
}
