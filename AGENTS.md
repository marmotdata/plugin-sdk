# Guide for coding agents

How to work on the plugin SDK with any coding agent. It covers only what the repository does not make obvious.
The rules, with ids, are in [RULES.md](RULES.md); if the two disagree, RULES.md wins. The documentation for
plugin authors is the plugin SDK and plugin manifest reference in the Marmot docs, linked from the README; hosting
and the protocol are in CONTRIBUTING.md.

## Before handing work back

`make verify` must pass (R-TEST-2). It needs no database or containers; `make dev-deps` installs the pinned
golangci-lint, and the first `make verify-prose` downloads a pinned Vale into `bin/tools`.

## Commands

| Command | What |
|---|---|
| `make verify` | gofmt, `GOWORK=off` build, vet, golangci-lint and tests; agent files; rule ids; prose |
| `make test` / `make lint` | tests or golangci-lint on their own |
| `make proto` | regenerate `proto/*.pb.go` after editing `proto/plugin.proto` |
| `make verify-agent-files` / `make verify-rule-ids` / `make verify-prose` | those checks on their own |
| `make dev-deps` | golangci-lint at the version `make verify` expects |
| `make install-hooks` | opt-in pre-commit hook: gofmt and the agent-file check on staged files |
| `make agent-setup` | Claude Code only: link `.claude/skills` to `.agents/skills` locally (gitignored) |

## Facts that are easy to get wrong

- Plugins pin this module by commit, and several pinned versions are in use at once. A plugin that moves to a
  newer commit must still build, so the exported API only grows (R-SDK-1).
- The host and each plugin may be built against different SDK commits and talk over gRPC. JSON tags on the
  types in this package are wire format, mirroring the host's own types (R-SDK-2).
- `ProtocolVersion` changes only for a breaking wire change; a new RPC is not one, because old plugins answer
  it with `Unimplemented` (R-SDK-3).
- Generated, never edited by hand: `proto/plugin.pb.go` and `proto/plugin_grpc.pb.go` (R-SDK-4).
- The host starts a plugin process per call and kills it; `Validate` runs before `Discover` in each process.
- A `default` struct tag only pre-fills the host's form; `ApplyDefaults` in `Validate` applies it to configs
  written by hand.
- `plugintest` builds the binaries under `plugintest/testdata` and talks to them over the real protocol, so
  its tests take seconds rather than milliseconds.
- To try a change in a plugin before it lands, point that plugin's `go.mod` at your checkout with a `replace`
  directive and build it with `GOWORK=off`; never commit the `replace`.

## Rules broken most often

- R-SDK-1: never remove or change an exported identifier; add a new one beside it.
- R-SDK-2: never rename or retype a JSON field; add a new field instead.
- R-SDK-5: a change plugin authors see updates the plugin SDK or manifest reference in the Marmot docs.
- R-SDK-6: behaviour that crosses the process boundary is tested through `plugintest`.
- R-TEST-1: never weaken a test or copy observed output into an expectation.
- R-PROC-1: stage only your own hunks of shared files.

Before changing `proto/plugin.proto` or `ProtocolVersion`, read `.agents/skills/change-protocol/SKILL.md`.

To review a change, check it against the rules in RULES.md for the areas it touches.

## Where a lesson goes

When you learn something worth keeping, put it in the right place (R-AGENT-1, R-AGENT-2):

| The lesson is | It goes in |
|---|---|
| true for every contributor and every tool | `RULES.md` (a rule with a check), this file (a fact) or the skill it concerns |
| about one person, machine, shell, editor or workflow | that person's `CLAUDE.local.md`, `.claude/settings.local.json` or user memory, never a tracked file |
| about anything outside this repository | nowhere in this repository |

A new rule gets the next free id in its section and a "Checked by" entry; ids are never reused (R-AGENT-6).

## Commits

- Commit only when asked; one logical change per commit, each passing `make verify` (R-PROC-4).
- Before committing a shared file (`Makefile`, `AGENTS.md`, `RULES.md`), diff it and stage only your own hunks
  (R-PROC-1).
- Messages are `area: what changed`, in neutral terms; a security fix never explains how to exploit the old
  behaviour (R-PROC-2).
- Never run commands that act on resources you did not create, such as `git clean` or `pkill -f` (R-PROC-3).
