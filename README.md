# plugin-sdk

SDK for building external [Marmot](https://github.com/marmotdata/marmot) plugins.

Marmot plugins are standalone binaries that the Marmot host launches on demand via [go-plugin](https://github.com/hashicorp/go-plugin) and talks to over gRPC. This SDK provides everything both sides need: the wire protocol, the plugin-facing types and helpers, and the host-side client.

## Writing a plugin

A plugin implements the `Source` interface and hands it to `Serve` in its main function:

```go
package main

import (
	"context"

	pluginsdk "github.com/marmotdata/plugin-sdk"
)

type Config struct {
	pluginsdk.BaseConfig `json:",inline"`

	ProjectID string `json:"project_id" description:"Project to discover" validate:"required"`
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
	// discover assets, lineage, and documentation here
	return &pluginsdk.DiscoveryResult{}, nil
}

func main() {
	pluginsdk.Serve(&pluginsdk.ServeConfig{
		Meta: pluginsdk.Meta{
			ID:          "example",
			Name:        "Example",
			Description: "Discovers things from Example",
			Icon:        "example",
			Category:    "storage",
			ConfigSpec:  pluginsdk.GenerateConfigSpec(Config{}),
		},
		Source: &Source{},
	})
}
```

Build the binary with a `marmot-plugin-` name prefix and drop it in `~/.marmot/plugins` (or the directory set by `MARMOT_PLUGINS_DIR`). Marmot discovers it at startup, fetches its metadata and registers it; a local binary shadows a downloaded core plugin with the same ID. Plugin processes are short-lived: the host spawns the binary per call and kills it, and the SDK runs `Validate` before `Discover` in each process, so state your `Validate` sets on the `Source` is there when `Discover` runs.

A `Source` can optionally implement `DataFetcher` to power sample-row previews on asset pages; `Serve` detects it automatically. Test your built binary over the real wire protocol with the `plugintest` package.

[Create a community plugin](https://marmotdata.io/docs/next/Develop/create-community-plugin) is a step-by-step guide, and the [plugin SDK reference](https://marmotdata.io/docs/next/Develop/plugin-sdk-reference) covers every interface and helper.

## Config specs

`GenerateConfigSpec` reflects over your config struct's tags to produce the settings form Marmot renders in its UI:

- `json`: field name
- `label`: display label in sentence case, such as `label:"Pull requests"` (defaults to the field name in sentence case, keeping initialisms such as URL and ID)
- `description`: shown as a tooltip beside the field, so keep it to one or two plain sentences and never name config keys in it
- `validate`: `required` marks the field required; `oneof=a b c` renders a dropdown
- `sensitive:"true"`: renders as a password field and masks the value
- `hidden:"true"`: kept in the spec, so Marmot still encrypts and masks it, but not shown in the form
- `file:"true"`: the value is a path the plugin reads on its own machine, such as a token or certificate file; a host that runs plugins for other people refuses paths it has not allowed
- `default`: default value
- `group`: the form section the field belongs to; ungrouped fields come first
- `show_when`: shows the field only while another field meets a condition:

| Tag | Shown while |
|---|---|
| `show_when:"branches:active"` | `branches` equals `active` |
| `show_when:"branches:equals:active"` | the same, spelt out |
| `show_when:"branches:not_equals:all"` | `branches` is anything but `all` |
| `show_when:"connection:set"` | `connection` has a non-empty value |
| `show_when:"connection:unset"` | `connection` is empty or absent |

A second part naming an operator is always the operator, so a field shown when another equals the literal `set` is `show_when:"mode:equals:set"`. A tag that does not parse panics when the spec is generated. The field named is a sibling, or a top-level field when no sibling has that name; call `ValidateConfigSpec(spec)` in a test to check every `show_when` names a field that exists. In the JSON spec, equals is sent without an `operator`, so it reads the same to hosts that predate operators.

Fields without a group are shown first. Other groups follow as expanded sections in the order they first appear, except `Advanced`, which is collapsed at the bottom; put anything rarely needed there. A group whose fields are all booleans renders as a checklist. `DeriveSpec` with `Override(name, Description(...), Group(...))` adjusts a field that comes from an embedded struct, such as `zone`.

The `default` tag pre-fills the UI form; call `ApplyDefaults(config, raw)` in `Validate` so defaults also apply to configs written manually.

`BaseConfig` (embed it inline) adds the standard `tags`, `external_links`, `filter` and `zone` fields every plugin supports. Filtering is applied by the host after discovery; plugins only carry the config.

## Sign-in methods

A plugin lists its ways to sign in in `Meta.SignIn`, so Marmot offers them as a choice and asks only for the chosen one's settings. Each `SignInMethod` names its settings in `Fields` and `Required` by path (`url`, or `credentials.role_arn` for one inside an object), with a `Label` and a one-line `Description` of what the person does.

A method with `Identity: SignInIdentityMarmot` signs in with Marmot's workload identity: a short-lived token Marmot mints for the pipeline on every call, with no secret to store. Embed `Federation` in the config, and declare how the system takes the token in `Federation`:

| Kind | The system | Audience |
|---|---|---|
| `cloud-sts` with `Cloud` `aws`, `gcp` or `azure` | Swaps the token at its token service. Use `AWSIdentitySignIn()`, `GCPIdentitySignIn()` or `AzureIdentitySignIn()` for the SDK's `credentials` object, or their `...At(path)` forms for settings kept elsewhere | The one the cloud expects |
| `bearer` | Takes the token on each request | The origin of the URL in the `AudienceFrom` setting |
| `client-assertion`, `token-exchange` | Swaps it at an OAuth token endpoint | The origin of the URL in the `AudienceFrom` setting |

The host derives the audience with `DeriveAudience` and never mints for the one a config asks for, so a source pointed at another server gets no token yours would accept; call it in `Validate` too and write the result back with `SetAudience`. Read the current token with `IdentityToken(ctx)`, or hand `IdentityTokenFile(ctx)` to a client that re-reads a file. `Trust` lists the steps that make the system trust Marmot, with `{{issuer}}`, `{{issuer_host}}`, `{{jwks_uri}}`, `{{subject}}`, `{{audience}}` and `{{config.<setting>}}` filled in by the host. Call `ValidateSignIn(meta.SignIn, meta.ConfigSpec)` in a test.

`Identity: SignInIdentityKubernetes` is the service account of the cluster the host runs in, which a plugin finds on its own.

A system that takes the token itself gets it through one of these, each sending it only to the origin of the config's audience, so nothing redirected or built from another setting carries it elsewhere:

| Helper | Kind | What it does |
|---|---|---|
| `IdentityBearerTransport(ctx, audience, base)` | `bearer` | An `http.RoundTripper` that adds `Authorization: Bearer <token>`, read afresh per request |
| `IdentityHeaderTransport(ctx, audience, header, prefix, base)` | `bearer` | The same, in a header of the system's own |
| `IdentityClientAssertion(ctx, ClientAssertionConfig)` | `client-assertion` | An `oauth2.TokenSource` using the token as the client assertion (RFC 7523) |
| `IdentityTokenExchange(ctx, TokenExchangeConfig)` | `token-exchange` | An `oauth2.TokenSource` swapping the token for the system's own (RFC 8693) |

A database a cloud manages takes a short-lived password made from the cloud's credentials. Keep `AWSDatabaseIdentity`, `GCPDatabaseIdentity` and `AzureDatabaseIdentity` in `aws`, `gcp` and `azure` settings, declare `AWSDatabaseSignIn()`, `GCPDatabaseSignIn()` and `AzureDatabaseSignIn()` (each takes the engine's own trust steps, such as creating the database user), call `FederateDatabase` in `Validate`, and ask `DatabasePassword` for the password each time a connection opens: an RDS IAM authentication token, a Cloud SQL sign-in token of a service account, or an Entra ID token for `AzureOSSRDBMSScope` or `AzureSQLScope`.

To test a plugin that signs in with Marmot's identity, `plugintest.NewIssuer(t)` starts a fake issuer that publishes a discovery document and key set and mints tokens shaped as Marmot's. `issuer.Context(t, ctx, subject, audience)` gives a call context carrying a token, `issuer.Minter(subject)` is the minter to put on a context for a built binary, `issuer.Handler(subject, audience)` is the `IdentityHandler` for a binary opened in brokered mode, and `issuer.Verify(token, audience)` checks a token as a fake system would.

## Permissions

A plugin can declare what it needs in a `marmot-plugin.yaml` file beside its `main.go`. A host shows the declaration to the person who approves the plugin and holds the plugin to it. Plugins that declare nothing run as before.

```yaml
schema_version: 1
name: warehouse
display_name: Warehouse
description: Catalogs warehouse databases, schemas and tables
category: warehouse
icon: warehouse
marmot_version: ">=0.16.0"
permissions:
  network:
    - host: "*.warehouse.example.com"
      port: 443
    - from_config: host
      port_from_config: port
      default_port: 5432
  files:
    - from_config: path
      access: read_write
  capabilities: [documentation, statistics, query]
```

Embed the file and pass it to `Serve`:

```go
//go:embed marmot-plugin.yaml
var manifest []byte

func main() {
	pluginsdk.Serve(&pluginsdk.ServeConfig{
		Meta:     pluginsdk.Meta{ConfigSpec: pluginsdk.GenerateConfigSpec(Config{})},
		Source:   &Source{},
		Manifest: manifest,
	})
}
```

`Serve` fills `Meta.ID`, `Name`, `Description`, `Category`, `Icon` and `MarmotVersion` from the manifest, so leave them out of `Meta`. A `Meta` value that differs from the manifest stops the plugin with an error.

Each entry under `network` allows TCP connections to one endpoint:

| Rule | Allows |
|---|---|
| `host` with `port` | One DNS name on one port. A leading `*.` label matches every name under it, and never the name itself |
| `from_config` | The hosts held by that config setting: a host name or address, `host:port`, a URL, or several of those as a list or separated by commas. Name a nested setting by its path, such as `connection.host` |

A `from_config` rule takes its port from `port`, then from the setting named by `port_from_config`, then from the port written in the host setting, then from `default_port`. `ParseManifest` is strict. It refuses unknown keys, a bare `*`, a wildcard over a public suffix such as `*.co.uk`, IP addresses, ranges and a `host` rule without a port.

A `from_config` setting can also hold a Unix socket, written as `unix:` and an absolute path, or as the directory the socket is in. The plugin then dials it with `Dialer(ctx)(ctx, "unix", path)`.

Each entry under `files` allows access to the local file or directory held by one config setting, for plugins that open a file such as a DuckDB or SQLite database:

| Key | Meaning |
|---|---|
| `from_config` | The config setting that holds the path |
| `access` | `read`, the default, or `read_write` for an engine that writes beside the file it opens, such as a journal |

The manifest names the setting and never a path: the path is the user's, and the host asks them to confirm it before it grants access.

Assets and lineage need no declaration. Everything else a plugin does is a capability:

| Capability | Declares that |
|---|---|
| `documentation`, `statistics`, `run_history`, `glossary`, `zone_bindings` | `Discover` returns that section of `DiscoveryResult` |
| `data_preview` | the `Source` implements `DataFetcher` |
| `query` | the `Source` implements `Querier` |
| `tools` | the `Source` implements `Toolset` |
| `triggers` | the `Source` implements `Watcher` |
| `workload_identity` | the plugin signs in with Marmot's identity when the host runs it without network access of its own |

Each entry under `sign_in` asks the host to run a sign-in for the plugin, so the plugin holds a short-lived token and never the secret behind it:

| Type | The host |
|---|---|
| `oauth2` | Runs an OAuth authorization code flow with PKCE against `authorize_url` and `token_url`, asking for `scopes`, and writes a fresh access token into the setting named by `token_field` before each call. It keeps the client secret and the refresh token |
| `github` | Writes a short-lived GitHub token for the repositories chosen for the pipeline into the config before each call |
| `aws` | Lets the AWS credential helper reach the Security Token Service, where roles are assumed, without a network rule for each region |
| `gcp` | Lets the Google Cloud credential helper reach Google's token endpoints (`sts.googleapis.com`, `iamcredentials.googleapis.com` and `oauth2.googleapis.com`) without a network rule for each |
| `azure` | Lets the Azure credential helper reach the Microsoft Entra ID sign-in endpoints (`login.microsoftonline.com`, `login.microsoftonline.us` and `login.chinacloudapi.cn`) without a network rule for each |

```yaml
permissions:
  network:
    - host: auth.example.com
      port: 443
  sign_in:
    - type: oauth2
      authorize_url: https://auth.example.com/oauth/authorize
      token_url: https://auth.example.com/oauth/token
      scopes: [catalog.read]
      token_field: access_token
```

Both OAuth URLs must be `https` and at a host a `host` rule under `network` names, so the person approving the plugin sees where the sign-in goes. A `github`, `aws`, `gcp` or `azure` entry takes no other keys. The `aws`, `gcp` and `azure` entries allow connections to their endpoints on port 443 only, and `Permissions.ImpliedNetwork` lists those endpoints so a host can show them to the person approving the plugin.

A plugin that needs more memory or more processes than most can say so under `resources`:

```yaml
permissions:
  resources:
    memory: 4GiB
    processes: 512
```

`memory` is a whole number of `MiB` or `GiB`, from `16MiB` to `1024GiB`, and `processes` counts the processes and threads the plugin runs at once at its peak. Both are optional. A host sizes the plugin's limits from the declaration and shows it to the person approving the plugin. A host that caps plugins lower keeps its own cap, so declare what the plugin needs for a large source and no more.

A plugin with a manifest must declare what it does. `Serve` refuses to start a `Source` that implements an interface the manifest leaves out, or that lacks one the manifest declares, and the error names the line to change. A `Discover` that returns an undeclared section fails the same way.

Hosts compare declarations with `Permissions.Covers`, `Permissions.Diff` and `MetaGrowth`, which report what a new version asks for beyond an approved one: a new host, a wider wildcard, another port, a new file rule, `read` turned into `read_write`, a new capability, a new sign-in or one with other endpoints or another scope, more memory or more processes under `resources`, or a changed tool or trigger manifest. `Permissions.Allows` answers whether a connection is within the rules for a given config. `Permissions.AllowsName` answers the same for a name on any port, for DNS questions. `Permissions.AllowsUnix` answers it for a Unix socket.

## Network access

A host can run a plugin without network access of its own and open each connection for it, after checking the connection against the plugin's permissions. Use the SDK's helpers for every connection, and the same binary works both ways:

| Helper | Use it for |
|---|---|
| `Dialer(ctx)` | A dial function with the signature of `net.Dialer.DialContext`, for drivers that take one, such as `pgx` |
| `HTTPClient(ctx)`, `HTTPTransport(ctx)` | Every HTTP request, and the HTTP client option of the SDKs the plugin uses |
| `GRPCDialOptions(ctx)` | Options to add to `grpc.NewClient` |
| `LookupSRV`, `LookupTXT`, `LookupHost` | DNS questions a driver needs answered before it connects, with the signatures of `net.Resolver` |

```go
pool.ConnConfig.DialFunc = pluginsdk.Dialer(ctx)

client := pluginsdk.HTTPClient(ctx)

conn, err := grpc.NewClient(target, append(pluginsdk.GRPCDialOptions(ctx), grpc.WithTransportCredentials(creds))...)
```

With network access of its own, a plugin gets the standard library's dialer from these helpers. Without it (`Brokered()` reports true), the host receives the host name as the plugin wrote it and resolves it itself. TLS still runs inside the plugin, so the host sees only encrypted bytes. TCP connections and Unix sockets are available, and a refused connection fails with the host's reason as its error. A connection made any other way, such as `http.DefaultClient` or a driver's default dialer, fails in such a plugin.

Such a plugin cannot ask a DNS resolver either. Connecting to a name needs no lookup, because the host resolves the name when it connects. Some drivers look up records themselves, such as the SRV and TXT records behind a `mongodb+srv://` address. Where the driver accepts a resolver or lookup functions, give it `LookupSRV`, `LookupTXT` and `LookupHost`. Where it does not, look the records up in the plugin and hand the driver the result:

```go
_, servers, err := pluginsdk.LookupSRV(ctx, "mongodb", "tcp", "cluster0.example.net")
// build a mongodb:// address from the servers and the options in the TXT record, and set the driver's dialer to pluginsdk.Dialer(ctx)
```

The host answers only for names the plugin's permissions cover, and a lookup it refuses fails with a `*net.DNSError`.

A plugin run this way may see none of the server's files or environment. The SDK therefore builds the time zone database and a set of root certificates into every plugin binary. We recommend building the binary with `CGO_ENABLED=0`, so that it does not depend on the libraries of the machine it runs on.

Such a plugin also gets no credentials from the machine it runs on, and the credential helpers fail with `ErrAmbientCredentials` for those:

| Helper | Accepted | Refused |
|---|---|---|
| `AWSConfig.NewAWSConfig` | `id` and `secret`; `role_arn` with Marmot's identity; a `profile` from the files in `SharedConfigFiles` and `SharedCredentialsFiles`; each with or without `then_assume` | the default chain, `use_default`, a `profile` from the home directory, the instance metadata service |
| `GCPCredentials.TokenSource` | `credentials_json`, or a `credentials_file` in a directory the plugin may read; `workload_identity_provider` with Marmot's identity | Application Default Credentials |
| `AzureCredentials.Credential` | `tenant_id` with `client_id`, with Marmot's identity | `use_default` |
| `IdentityToken` and the `Identity...` helpers | Marmot's identity token | a call whose config does not sign in with it |

The accepted paths send their requests through the host like every other connection.

Signing in with Marmot's identity works the same in such a plugin as outside one, with two conditions. The manifest declares the `workload_identity` capability, and its network rules cover the server the token goes to: the system itself, or the cloud's token service. The host mints the token for the pipeline and only for the audience it derives from the config, so a plugin cannot get a token for another system. A plugin that assumes AWS roles declares the `aws` sign-in, which covers the Security Token Service.

A plugin that offers AWS profiles takes the path of the AWS config or credentials file in a setting of its own, declares that setting under `files`, and copies it into `SharedConfigFiles` or `SharedCredentialsFiles` before it calls `NewAWSConfig`. Outside a sandbox those two fields are ignored.

To test a plugin against its own manifest, open it with a handler that allows only what the manifest declares:

```go
manifest, err := pluginsdk.ParseManifest(manifestYAML)
require.NoError(t, err)
bin := plugintest.Build(t, "..").With(pluginsdk.OpenOptions{
	DialHandler: plugintest.Allow(manifest.Permissions, config),
})
result, err := bin.Discover(ctx, config)
```

`plugintest.AllowUnix` is the same for `UnixDialHandler`. `plugintest.Allow` checks host names and ports against the permissions and refuses the rest with an error that names the connection. It does not confine the process, so a connection made without the helpers still succeeds in such a test.

## Hosting plugins

`Open` launches a plugin binary whose sha256 the host recorded when it first trusted it. `OpenWithOptions` takes the same arguments and an `OpenOptions`:

| Option | Effect |
|---|---|
| `Cmd` | Launches the plugin through the host's own launcher. The host checks the binary itself and hands the launcher what it checked, because nothing is hashed for a custom command |
| `Env` | The whole environment of the process, in place of the host's environment without its `MARMOT_` variables |
| `ExtraFiles` | File descriptors passed to the process |
| `DialHandler` | Runs the plugin in brokered mode: the handler opens every connection the plugin asks for, and the plugin is never sent an identity token file |
| `IdentityHandler` | Answers the plugin's requests for Marmot's identity token; without it a config that signs in with Marmot's identity is refused before the plugin runs |
| `UnixDialHandler` | Opens the Unix sockets the plugin dials; without it those dials are refused |
| `Resolver` | Answers the plugin's `LookupSRV`, `LookupTXT` and `LookupHost` calls; without it they fail in a brokered plugin |
| `MaxResultBytes` | Caps any one message from the plugin; a larger one fails the call with `ResourceExhausted` |
| `CallTimeout` | Bounds every call except `WatchTrigger` |

`DialHandler` receives the host name as the plugin wrote it, so the handler decides which names, ports and resolved addresses are allowed. Setting it confines nothing: keeping the process off the network is the job of the launcher in `Cmd`. Check `Meta.HasHostCapability(HostCapabilityBrokeredNet)` before running a plugin this way, since a plugin built against an older SDK does not use the handler.

`IdentityHandler` receives the audience the plugin asked for, which is not to be trusted. Mint only for the audience `DeriveAudience` gives for the config of the call, only when the plugin's permissions declare `workload_identity` and cover that server, and refuse every other request. `Meta.HasHostCapability(HostCapabilityIdentity)` says whether the plugin's SDK asks at all.

## Protocol

The handshake pins `ProtocolVersion`, which is 1. Bump it on breaking changes to the wire protocol; hosts refuse plugins built against a different version. Adding an RPC is not breaking: old plugins answer it with `Unimplemented`. The `Host` service in the same file runs the other way: the host serves it to a brokered plugin over the go-plugin broker, and a plugin built before it never calls it. Regenerate the gRPC code after editing `proto/plugin.proto`:

```sh
protoc --go_out=. --go_opt=paths=source_relative \
  --go-grpc_out=. --go-grpc_opt=paths=source_relative \
  proto/plugin.proto
```
