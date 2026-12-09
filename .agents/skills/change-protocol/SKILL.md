---
name: change-protocol
description: Use when adding or changing an RPC, message or field in proto/plugin.proto, adding an optional capability a Source may implement, or considering a ProtocolVersion bump. Covers keeping old plugins and hosts working, regenerating the gRPC code, the server and client sides, plugintest coverage and the README.
---

# Change the plugin protocol

The host and each plugin can be built against different commits of this module, so every change has to work
when only one side has it (R-SDK-1 to R-SDK-3).

## 1. Decide whether it is breaking

| Change | Breaking? |
|---|---|
| A new RPC, message or field | No: old plugins answer a new RPC with `Unimplemented`, and old readers skip unknown fields |
| Renaming or renumbering a field, changing its type, removing an RPC | Yes |
| Changing what an existing RPC means for the same input | Yes |

Find a non-breaking shape first, such as a new RPC or field beside the old one. A breaking change bumps
`ProtocolVersion` in `plugin.go`, and hosts then refuse every plugin built before it, so say why in the commit
body.

## 2. The proto and the generated code

1. Edit `proto/plugin.proto`. Add fields with new numbers; never reuse a removed number, and mark it
   `reserved`.
2. Run `make proto` and commit the regenerated `proto/*.pb.go` with the `.proto` change (R-SDK-4). Never edit
   the generated files.

## 3. Both sides

1. Plugin side (`grpc.go`, `grpcServer`): an optional capability is an interface a `Source` may implement,
   such as `DataFetcher`. Check it with a type assertion and return `status.Error(codes.Unimplemented, ...)`
   when the plugin does not implement it.
2. Host side (`grpc.go`, `grpcClient`, and `host.go`): treat `codes.Unimplemented` from an older plugin as
   "not supported", never as a failure the user sees.
3. Data crosses as JSON inside the messages, so new fields on the Go types follow R-SDK-2: a new `omitempty`
   field, never a renamed one.

## 4. Tests and docs

1. Test the new behaviour through `plugintest` against a built binary (R-SDK-6). If no plugin under
   `plugintest/testdata` implements the capability, add one there.
2. Test the old-plugin path too: a plugin that lacks the capability gets `Unimplemented` and the host copes.
3. Update the README section plugin authors read (R-SDK-5).
4. Run `make verify`.
