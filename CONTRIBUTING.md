# Contributing to the plugin SDK

Thanks for helping with the SDK: issues and pull requests are welcome on GitHub.

1. Read [AGENTS.md](AGENTS.md) for the commands and the facts that are often got wrong, and
   [RULES.md](RULES.md) for the rules every change follows. Both apply to people as much as to coding agents.
2. Run `make dev-deps` once, then `make verify` before you open a pull request. `make install-hooks` adds an
   optional pre-commit hook.
3. Keep the exported API and the wire format compatible (R-SDK-1 to R-SDK-3), because plugins pin different
   commits of this module.
4. When plugin authors will see the difference, update the
   [plugin SDK reference](https://marmotdata.io/docs/Develop/plugin-sdk-reference) or the
   [plugin manifest reference](https://marmotdata.io/docs/Develop/plugin-manifest-reference) in the Marmot
   repository's `web/docs` (R-SDK-5).
5. Write commit messages as `area: what changed`, one logical change per commit.

## Hosting plugins

This section is for the host side, such as Marmot itself. `Open` launches a plugin binary whose SHA-256 the
host recorded when it first trusted it. `OpenWithOptions` takes the same arguments and an `OpenOptions`:

| Option | Effect |
|---|---|
| `Cmd` | Launches the plugin through the host's own launcher. Nothing is hashed for a custom command, so the host checks the binary itself and hands the launcher what it checked |
| `Env` | The whole environment of the process, in place of the host's environment without its `MARMOT_` variables |
| `ExtraFiles` | File descriptors passed to the process |
| `DialHandler` | Runs the plugin in brokered mode: the handler opens every connection the plugin asks for, and the plugin is never sent an identity token file |
| `IdentityHandler` | Answers the plugin's requests for Marmot's identity token. Without it, a config that signs in with Marmot's identity is refused before the plugin runs |
| `UnixDialHandler` | Opens the Unix sockets the plugin dials. Without it those dials are refused |
| `Resolver` | Answers the plugin's `LookupSRV`, `LookupTXT` and `LookupHost` calls. Without it they fail in a brokered plugin |
| `MaxResultBytes` | Caps any one message from the plugin; a larger one fails the call with `ResourceExhausted` |
| `CallTimeout` | Bounds every call except `WatchTrigger` |

`DialHandler` receives the host name as the plugin wrote it, so the handler decides which names, ports and
resolved addresses are allowed. Setting it confines nothing: keeping the process off the network is the job of
the launcher in `Cmd`. Check `Meta.HasHostCapability(HostCapabilityBrokeredNet)` before running a plugin this
way, because a plugin built against an older SDK doesn't use the handler.

`IdentityHandler` receives the audience the plugin asked for, which the host must not trust. Mint only for the
audience `DeriveAudience` gives for the config of the call, only when the plugin's permissions declare
`workload_identity` and cover that server, and refuse every other request. `Meta.HasHostCapability(HostCapabilityIdentity)`
says whether the plugin's SDK asks at all.

A plugin ends on its own when its host dies, including when the host is killed and can clean nothing up. The host
sends nothing for this. go-plugin gives the plugin two pipes for its standard output and standard error, and the
operating system closes the host's ends of them with the host. The plugin stops once both pipes have no reader and
no gRPC connection is open: calls in flight are cancelled and have five seconds to return. A paused or busy host
keeps its pipes, so its plugins keep running. The check works on Linux, macOS and Windows and has these limits:

- A custom `Cmd` must hand the plugin the standard output and standard error it was started with. A launcher that
  reads them itself and passes the text on keeps the plugin alive for as long as the launcher runs.
- A plugin whose standard output or standard error is a file, a terminal or a socket is never stopped this way.
- A plugin built with an SDK from before this check outlives its host, unless it runs in brokered mode.

A plugin that declares no manifest runs as it did before manifests existed. For one that does, the host holds it
to its `Permissions`:

| Method | Answers |
|---|---|
| `Permissions.Covers`, `Permissions.Diff`, `MetaGrowth` | What a new version asks for beyond an approved one: a new host, a wider wildcard, another port, any public host, a new file rule or `read` turned into `read_write`. It also reports a new capability, a new or changed sign-in, more memory or processes, or a changed tool or trigger manifest |
| `Permissions.Allows` | Whether a connection to a host and port is within the rules for a given config |
| `Permissions.AllowsName` | The same for a name on any port, for DNS questions |
| `Permissions.AllowsUnix` | The same for a Unix socket |
| `Permissions.AllowsAnyPublicHost`, `Permissions.AnyPublicHost` | Whether an `any_public_host` rule lets the plugin reach every public address on a port, or on some port for DNS questions. `Allows` and `AllowsName` never count that rule, so the host must check every address a name resolves to before it relies on it, and hold a private one to its own approval |
| `Permissions.ImpliedNetwork` | The token endpoints the `aws`, `gcp` and `azure` sign-ins allow on port 443 beyond the network rules, to show the person approving the plugin |

The `gcp` sign-in allows `sts.googleapis.com`, `iamcredentials.googleapis.com` and `oauth2.googleapis.com`. The
`azure` sign-in allows `login.microsoftonline.com`, `login.microsoftonline.us` and `login.chinacloudapi.cn`.
Neither takes any other key.

A host that carries tool requests checks each one with `CheckToolRequest` before it plans, stores or forwards
it, which holds every string parameter to the `MaxLength` its manifest declares. That bound is up to
`MaxLongStringParamLength` (64 KiB) for a tool that writes a document, so request, storage and display limits on
the host's side must fit a value that long. The manifest digest covers the bound, so a plugin that raises it is
reviewed again.

What a plugin leaves out of the fields about managed targets is the stricter case, and so is what a plugin built
with an older SDK never sends. A host reads them like this:

| Field | Left out |
|---|---|
| `ToolSpec.Path` | The tool changes its target directly |
| `ToolPlan.Managed` | The plugin did not look. An empty list says that it looked and found no manager |
| `Management.Survives` | The manager reverts the change |
| `ToolPlan.TargetMRN`, `ToolResult.TargetMRN`, `ManagedError.TargetMRN` | The target's asset is unknown, so the host does not say that nothing depends on it |

A plugin refuses a direct change to a managed target with `ManagedError`, which `errors.As` finds in the error
`PlanTool` or `ExecuteTool` returns. Its gRPC code is `FailedPrecondition`. A host that forwards the error over
gRPC forwards the managers with it, unless it rebuilds the error from the code and message.

`Discover` returns a `CertificateError` when the server's certificate is not trusted. A host can show its
fingerprint and store it in the config field `certificate_fingerprint` once the person accepts it. `Product` and
`Where` let it say in its own words what the person vouches for and where to compare. When `Changed` is set, another certificate was trusted before. Something between the host and the server looks the same, so the
host shows a warning and never offers it as the same single step as a first certificate.

## Protocol

The handshake pins `ProtocolVersion`, which is 1, and hosts refuse plugins built against another version. Bump it
only for a breaking change to the wire protocol. Adding an RPC isn't one, because old plugins answer it with
`Unimplemented`. The `Host` service in the same file runs the other way. The host serves it to a brokered plugin
over the go-plugin broker, and a plugin built before it never calls it.

After editing `proto/plugin.proto`, regenerate the gRPC code with `make proto`, which runs `protoc` with the
`protoc-gen-go` and `protoc-gen-go-grpc` plugins. Read `.agents/skills/change-protocol/SKILL.md` first.
