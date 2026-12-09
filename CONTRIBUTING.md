# Contributing to the plugin SDK

Thanks for helping with the SDK: issues and pull requests are welcome on GitHub.

1. Read [AGENTS.md](AGENTS.md) for the commands and the facts that are easy to get wrong, and
   [RULES.md](RULES.md) for the rules every change follows. Both apply to people as much as to coding agents.
2. Run `make dev-deps` once, then `make verify` before you open a pull request. `make install-hooks` adds an
   optional pre-commit hook.
3. Keep the exported API and the wire format compatible (R-SDK-1 to R-SDK-3), because plugins pin different
   commits of this module.
4. Update the README in the same change when plugin authors will see the difference (R-SDK-5).
5. Write commit messages as `area: what changed`, one logical change per commit.
