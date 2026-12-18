# Plugin SDK rules

Every change follows these. [AGENTS.md](AGENTS.md) is the short guide. Cite rules by id in reviews, commit
bodies, lint configs and test names. Ids are never reused: a retired rule keeps its row with "Retired" in
"Checked by". "Checked by" names the command that fails when the rule is broken; "review" means only a
reviewer catches it. `make verify-rule-ids` checks that every id cited in the repository exists here. Rules in
the Go, Writing, Tests and Agent files sections keep the same id and meaning as in the Marmot repository.

## Go

| ID | Rule | Why | Checked by |
|---|---|---|---|
| R-GO-1 | New and changed Go comments are one long line in British English, with no Oxford comma and no em dash | The codebase reads as one voice, and wrapped comments churn diffs | review |

## SDK

| ID | Rule | Why | Checked by |
|---|---|---|---|
| R-SDK-1 | The exported API only grows: never remove, rename or change the signature or meaning of an exported identifier; add a new one and mark the old one `// Deprecated:` | Plugins pin different commits of this module, and moving a plugin to a newer one must not break its build | review |
| R-SDK-2 | JSON tags on exchanged types are wire format: never rename or retype a field; add a new `omitempty` field instead | The host and plugins are built against different commits and decode each other's JSON | review |
| R-SDK-3 | A breaking change to the wire protocol bumps `ProtocolVersion`; adding an RPC, a message or a field does not | Hosts refuse plugins with another version, so a needless bump strands every plugin | review |
| R-SDK-4 | `proto/*.pb.go` are regenerated with `make proto` in the same commit as the `.proto` change, never edited by hand | Hand edits disappear at the next generation | review |
| R-SDK-5 | A change plugin authors see (a type, helper, struct tag or behaviour) updates the plugin SDK or plugin manifest reference in the Marmot repository's `web/docs` when it lands | Those pages are the SDK's documentation, and the README links to them | review |
| R-SDK-6 | Behaviour that crosses the process boundary is tested through `plugintest` against a built binary, not only in process | In-process tests miss what the wire encoding drops | review |
| R-SDK-7 | A config field that may hold a credential carries `sensitive:"true"`, and SDK helpers never log or return secret values in errors | Sensitive values are stored encrypted and shown masked, and errors reach users | review |

## Writing

Applies to `README.md`, `CONTRIBUTING.md` and agent guidance.

| ID | Rule | Why | Checked by |
|---|---|---|---|
| R-WRITE-1 | A heading is one phrase: no full stop and never two sentences | "Ask once. Get answers." is a slogan, not a heading | `make verify-prose` (Vale `Marmot.R-WRITE-1`, error) |
| R-WRITE-2 | Body text is full sentences, not clipped fragments | Fragments read as marketing and lose meaning | `make verify-prose` (Vale `Marmot.R-WRITE-2`, warning) |
| R-WRITE-3 | No staccato pairs of short sentences ("Two services. Not seven.") | Same | `make verify-prose` (Vale `Marmot.R-WRITE-3`, warning) |
| R-WRITE-4 | No negation lists ("No X, no Y, no Z") | Say what the thing does | `make verify-prose` (Vale `Marmot.R-WRITE-4`, error) |
| R-WRITE-5 | No "X, not Y" or slogan titles; a title names the thing or the task | Readers scan titles to find things | `make verify-prose` (Vale `Marmot.R-WRITE-5`, warning), review |
| R-WRITE-6 | No em dash | House style | `make verify-prose` (Vale `Marmot.R-WRITE-6`, error) |
| R-WRITE-7 | No Oxford comma | House style | `make verify-prose` (Vale `Marmot.R-WRITE-7`, warning) |
| R-WRITE-8 | British English spelling in prose; identifiers stay as the code spells them, in code spans | One voice | `make verify-prose` (Vale `Marmot.R-WRITE-8`, warning) |
| R-WRITE-10 | Docs and READMEs leave out filler and hype words: simply, just, easy, straightforward, obviously, merely, please, powerful, robust, unlock | They add nothing, and they cost trust when the task is not easy for the reader | `make verify-prose` (Vale `Marmot.R-WRITE-10`, error) |
| R-WRITE-12 | Docs refer to things by name or by link, never by position ("see above", "the table below", "the former"); describing a screen layout ("on the left") is fine | People scan, and agents read one section at a time | `make verify-prose` (Vale `Marmot.R-WRITE-12`, error) |
| R-WRITE-13 | Docs describe what the product does today: no "currently", "coming soon" or "will be added" | Such words date the page, and a planned feature reads as a promise | `make verify-prose` (Vale `Marmot.R-WRITE-13`, error) |
| R-WRITE-14 | Headings, titles and sidebar labels are in sentence case | Title Case reads as marketing and is applied inconsistently | `make verify-prose` (Vale `Marmot.R-WRITE-14`, warning), review |
| R-WRITE-15 | No exclamation marks in docs or UI strings | The voice stays calm | `make verify-prose` (Vale `Marmot.R-WRITE-15`, error) |
| R-WRITE-16 | Use the plain, common word: "select" not "click", "manually" not "by hand", "remove" not "get rid of", "you can" not "allows you to" | Plain words read faster for every reader | `make verify-prose` (Vale `Marmot.R-WRITE-16`, error) |
| R-WRITE-18 | Docs sentences stay under about 25 words and paragraphs under about five sentences | Long sentences are skimmed and misread | `make verify-prose` (Vale `Marmot.R-WRITE-18`, warning, over 30 words), review |
| R-WRITE-19 | Examples use realistic names (`warehouse`, `orders_daily`, `marmot.example.com`) and IP addresses from the documentation ranges (192.0.2.0/24, 198.51.100.0/24), never foo, Acme or lorem ipsum | Realistic examples show how the thing is really used | `make verify-prose` (Vale `Marmot.R-WRITE-19`, warning, prose only), review |
| R-WRITE-21 | Docs talk to the reader as "you" and give steps in the imperative; "we" only when the team recommends or admits something, never "I" | One voice across every page | `make verify-prose` (Vale `Marmot.R-WRITE-21`, warning) |
| R-WRITE-22 | No en dash or spaced hyphen used as a dash; a page title's " - Marmot" suffix is a separator | Same as R-WRITE-6 | `make verify-prose` (Vale `Marmot.R-WRITE-22`, warning) |
| R-WRITE-23 | Use the short form of a wordy phrase: "to" not "in order to", "can" not "is able to", "before" not "prior to", "some" not "a number of" | Every extra word is one more the reader skims past | `make verify-prose` (Vale `Marmot.R-WRITE-23`, error) |
| R-WRITE-24 | Docs name people and work plainly, with no project jargon: never pilot, stakeholder, champion, adoption, journey, leverage, empower, buy-in, quick win or best practice | Jargon is longer than the plain words and reads as consultancy | `make verify-prose` (Vale `Marmot.R-WRITE-24`, error) |
| R-WRITE-26 | No hedges, intensifiers or announcing phrases: very, really, actually, basically, essentially, quite, of course, in other words, "note that", "keep in mind that", "it's worth noting that" | They weaken the sentence and add no fact; if something matters, say it | `make verify-prose` (Vale `Marmot.R-WRITE-26`, error) |
| R-WRITE-27 | Say what the product does in the present tense: "Marmot sends", not "Marmot will send" | The product already does it; the future tense reads as a promise | `make verify-prose` (Vale `Marmot.R-WRITE-27`, warning) |

## Tests

| ID | Rule | Why | Checked by |
|---|---|---|---|
| R-TEST-1 | Never delete, skip or weaken an assertion, or change an expected value to match observed output; fix the code or say why the test was wrong | Tests are the only verifier a change has | review |
| R-TEST-2 | `make verify` passes before work is handed back | It is the same gate for every contributor | `make verify` |

## Agent files and process

| ID | Rule | Why | Checked by |
|---|---|---|---|
| R-AGENT-1 | Agent-maintained files (`AGENTS.md`, `CLAUDE.md`, `RULES.md`, `.agents/`) hold only repo-wide, public, non-personal content: no home paths, emails, account names, credentials or internal hosts, no machine, shell or editor setup | The repository is public and serves every contributor | `make verify-agent-files`, review |
| R-AGENT-2 | Personal or machine-specific guidance goes in `CLAUDE.local.md`, `.claude/` (settings, permissions, local links) or user-level memory, never a tracked file | Same | `make verify-agent-files`, review |
| R-AGENT-3 | Skills are `.agents/skills/<name>/SKILL.md` with `name` equal to the directory; `.claude/skills` is never committed; `AGENTS.md` names the skill to read for each task | One copy serves every tool | `make verify-agent-files` |
| R-AGENT-4 | A committed agent definition lists its tools, and a reviewer agent is read-only | Nothing under `.claude/` is committed any more (D-6) | Retired |
| R-AGENT-5 | `AGENTS.md` stays under 100 lines | Agents follow short files better | `make verify-agent-files` |
| R-AGENT-6 | Rule ids are unique and well formed, and every id cited anywhere exists here | A dangling id points nowhere | `make verify-rule-ids` |
| R-PROC-1 | Stage only your own hunks of shared files (`Makefile`, `AGENTS.md`, `RULES.md`); diff before committing | Others may have unfinished edits in the same file | review |
| R-PROC-2 | Commit messages say what changed and why in neutral terms; a security fix never describes how to exploit the old behaviour | History is public as soon as it is pushed | review |
| R-PROC-3 | Never run commands that act on resources you did not create (`git clean`, `git reset --hard`, `pkill -f`, global cache prunes) | They destroy other people's work and caches | review |
| R-PROC-4 | One logical change per commit, each passing `make verify`; commit only when asked | Each commit can be reviewed and reverted on its own | review |

## Decisions

A decision changes only by a reviewed change to this table. D-1 to D-3 mean the same as in the Marmot
repository.

| ID | Decision |
|---|---|
| D-1 | `AGENTS.md` is the one instruction file for every agent tool; `CLAUDE.md` is `@AGENTS.md`; no per-tool rule copies |
| D-2 | Skills live in `.agents/skills`; `.claude/skills` is a local link to it made by `make agent-setup` |
| D-3 | Rules are traced by grepping their id; there are no per-test trace tags and no mutation gate |
| D-4 | Plugins may pin any commit of this module, so every commit on `main` builds, passes `make verify` and keeps R-SDK-1 to R-SDK-3 |
| D-5 | Workload identity tokens go only to the origin of the audience the host derived from the config; the host never mints for an audience a config asks for |
| D-6 | Nothing under `.claude/` is committed: Claude Code settings and permissions are each person's own, instructions come from `AGENTS.md` and skills from `.agents/skills` |
