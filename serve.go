package pluginsdk

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/hashicorp/go-hclog"
	goplugin "github.com/hashicorp/go-plugin"
)

const DumpMetadataFlag = "--dump-metadata"

// ServeConfig holds everything a plugin binary needs to serve itself to
// the Marmot host.
type ServeConfig struct {
	Meta   Meta
	Source Source
}

// Serve hands the plugin over to go-plugin and blocks until the host
// disconnects. Call it from the plugin's main function:
//
//	func main() {
//	    pluginsdk.Serve(&pluginsdk.ServeConfig{
//	        Meta:   meta,
//	        Source: &Source{},
//	    })
//	}
func Serve(config *ServeConfig) {
	_, config.Meta.SupportsDataPreview = config.Source.(DataFetcher)
	_, config.Meta.SupportsQuery = config.Source.(Querier)
	config.Meta.SupportsActions, config.Meta.Actions, config.Meta.ActionsDigest = false, nil, ""
	if actor, ok := config.Source.(Actor); ok {
		// The manifest is captured once, here, and every request is
		// checked against this copy. A plugin with a malformed one does
		// not start at all, rather than serving actions nobody can bound.
		specs := actor.Actions()
		if err := ValidateManifest(specs); err != nil {
			fmt.Fprintf(os.Stderr, "invalid action manifest: %v\n", err)
			os.Exit(1)
		}
		config.Meta.SupportsActions, config.Meta.Actions, config.Meta.ActionsDigest = true, specs, ManifestDigest(specs)
	}
	config.Meta.SupportsTriggers, config.Meta.Triggers, config.Meta.TriggersDigest = false, nil, ""
	if watcher, ok := config.Source.(Watcher); ok {
		// Captured once like the action manifest, and every watch and
		// event is checked against this copy.
		specs := watcher.Triggers()
		if err := ValidateTriggers(specs); err != nil {
			fmt.Fprintf(os.Stderr, "invalid trigger manifest: %v\n", err)
			os.Exit(1)
		}
		config.Meta.SupportsTriggers, config.Meta.Triggers, config.Meta.TriggersDigest = true, specs, TriggersDigest(specs)
	}
	config.Meta.ProtocolVersion = ProtocolVersion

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

	goplugin.Serve(&goplugin.ServeConfig{
		HandshakeConfig: Handshake,
		Plugins: map[string]goplugin.Plugin{
			PluginSetName: &sourcePlugin{meta: config.Meta, source: config.Source},
		},
		GRPCServer: goplugin.DefaultGRPCServer,
		Logger:     logger,
	})
}
