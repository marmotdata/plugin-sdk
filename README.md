# Marmot plugin SDK

The Go module every [Marmot](https://github.com/marmotdata/marmot) plugin is built on.

A plugin is a standalone binary that Marmot starts on demand and talks to over gRPC. It reads the plugin's metadata, then calls `Validate` and `Discover` to catalog the assets, lineage and documentation of one system. The SDK holds the wire protocol, the types and helpers a plugin uses, and the client Marmot uses to run it.

## Get started

1. Create a repository from the [plugin template](https://github.com/marmotdata/marmot-plugin-template).
2. Put your settings in `Config` and your discovery in `Discover`.
3. Run it in Marmot's sandbox with `marmot plugins dev -c pipeline.yaml --dry-run`.
4. Release it by pushing a version tag, such as `v0.1.0`.

A plugin implements `Source` and hands it to `Serve`:

```go
type Config struct {
	pluginsdk.BaseConfig `json:",inline"`

	Host string `json:"host" description:"The warehouse's host name" validate:"required"`
}

type Source struct{}

func (s *Source) Validate(raw pluginsdk.RawConfig) (pluginsdk.RawConfig, error) {
	config, err := pluginsdk.UnmarshalConfig[Config](raw)
	if err != nil {
		return nil, err
	}
	pluginsdk.ApplyDefaults(config, raw)
	if err := pluginsdk.ValidateStruct(config); err != nil {
		return nil, err
	}
	return raw, nil
}

func (s *Source) Discover(ctx context.Context, raw pluginsdk.RawConfig) (*pluginsdk.DiscoveryResult, error) {
	return &pluginsdk.DiscoveryResult{}, nil
}

func main() {
	pluginsdk.Serve(&pluginsdk.ServeConfig{
		Meta:     pluginsdk.Meta{ConfigSpec: pluginsdk.GenerateConfigSpec(Config{})},
		Source:   &Source{},
		Manifest: manifest, // marmot-plugin.yaml, embedded with go:embed
	})
}
```

## Documentation

- [Create a community plugin](https://marmotdata.io/docs/Develop/create-community-plugin): write, test and release a plugin from the template.
- [Plugin SDK reference](https://marmotdata.io/docs/Develop/plugin-sdk-reference): every interface, struct tag and helper.
- [Plugin manifest reference](https://marmotdata.io/docs/Develop/plugin-manifest-reference): what `marmot-plugin.yaml` declares, and the release checks.
- [Add a sign-in to your plugin](https://marmotdata.io/docs/Develop/add-sign-in): OAuth, GitHub, Marmot's identity and AWS roles.
- [Community plugins](https://marmotdata.io/docs/Plugins/community-plugins): how Marmot installs and sandboxes them.

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) before you open a pull request. It also covers hosting plugins and the wire protocol.

## Licence

The plugin SDK is open source under the [MIT licence](LICENSE).
