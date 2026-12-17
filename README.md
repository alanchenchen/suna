<div align="center">

<img src="docs/assets/icon.png" width="96" alt="Suna icon">

# Suna

**A local-first, general-purpose AI agent.**

[![Download](https://img.shields.io/badge/download-latest-7c6bb8?style=for-the-badge)](https://github.com/alanchenchen/suna/releases)
[![Documentation](https://img.shields.io/badge/docs-index-7c6bb8?style=for-the-badge)](docs/README.md)
[![CI](https://img.shields.io/github/actions/workflow/status/alanchenchen/suna/ci.yml?style=for-the-badge&label=CI)](https://github.com/alanchenchen/suna/actions/workflows/ci.yml)

[![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Linux%20%7C%20Windows-6c6779)](#install)
[![Go](https://img.shields.io/badge/go-1.26.2-00ADD8?logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/badge/license-MIT-6c6779)](LICENSE)
[![Clients](https://img.shields.io/badge/clients-TUI%20%7C%20desktop-6c6779)](#suna-app)

**English** · [简体中文](README.zh-CN.md)

</div>

---

Suna runs the Agent, tools, and session management on your machine. Connect OpenAI, Anthropic, or OpenAI-compatible model services, and let the main Agent delegate focused tasks to different models with explicit context and tool access.

Talk to it through the built-in terminal UI, or through [Suna App](https://github.com/alanchenchen/suna-app), the official desktop client for the same Runtime. Both read the same `~/.suna`, so a session started in one appears in the other.

Local-first means the Runtime and persistent state live on your machine; model requests still send context to your configured model service. Suna is available under the [MIT License](LICENSE), including for commercial use.

## Why Suna

### Choose models and divide the work

Each session keeps its selected model. The main Agent can choose another configured model for a subtask: one for exploration, another for implementation, another for an independent review. `strengths` describes suitable work; `subtask_for` controls which session models can see a model as a subtask candidate.

This is task-level delegation, not an opaque router that silently changes the model behind your conversation.

### Make each delegation explicit

Every `spawn` call specifies a model, a self-contained task, and a tool allowlist. Pass only the context and images the worker needs, grant selected tools, or grant no tools for analysis-only work. Subtasks do not inherit the main conversation history or user memory.

Results return to the main Agent with status and side-effect disclosure. A read-only worker can inspect files while a no-tool worker evaluates a proposal; the main Agent combines their findings and decides what to do next.

This isolation covers model context and tool authorization, not separate filesystem sandboxes. See [Subtasks](docs/subtask.md) for the execution boundaries.

### Keep long tasks moving

Suna prepares summaries in the background, condensing older tool output before summarizing earlier conversations. This preserves your original discussion and recent working details, reducing avoidable rereading as context grows. See [Memory and background compaction](docs/memory.md).

### Inspect tool activity and review decisions

The TUI shows tool calls, results, subtask activity, and Guard decisions. Guard combines hard checks, read-only analysis, and configurable modes; in `smart` mode, non-read-only `exec` calls are reviewed by an LLM. Skills make workflows reusable, and MCP connects external tools.

Guard is application-level protection, not an OS sandbox, and MCP servers currently bypass it. See [Safety boundary](#safety-boundary) before enabling external tools.

## Install

Download the build for your platform from [Releases](https://github.com/alanchenchen/suna/releases), unpack it, and put `suna` (or `suna.exe` on Windows) on your `PATH`:

| Platform | Asset |
|---|---|
| macOS Apple Silicon | `suna-darwin-arm64.zip` |
| macOS Intel | `suna-darwin-amd64.zip` |
| Linux x86_64 | `suna-linux-amd64.tar.gz` |
| Linux arm64 | `suna-linux-arm64.tar.gz` |
| Windows x86_64 | `suna-windows-amd64.zip` |
| Windows arm64 | `suna-windows-arm64.zip` |

Then run:

```bash
suna
```

If you have Go 1.26.2 or newer, you can install from source instead:

```bash
go install github.com/alanchenchen/suna@latest
suna
```

Make sure your Go bin directory is on `PATH`:

```bash
export PATH="$(go env GOPATH)/bin:$PATH"
```

**Do not use `go run .` to launch Suna.** The daemon/TUI process manager depends on a stable executable path.

## Configure a model

1. Start `suna` and open Config / Setup if no model is configured.
2. Add a model connection and choose its protocol:
   - **OpenAI**: OpenAI Responses API.
   - **Anthropic**: Anthropic Messages API.
   - **OpenAI Compatible**: OpenAI Chat Completions compatible services.
3. Fill in the model name, endpoint, API key, `context_window`, and `max_output_tokens` using the service's actual limits.
4. Set the default model for new conversations, then start a conversation.

Use `/config` for settings and `/model` to change only the current conversation's model. Changing the default model does not change existing sessions. See [Configuration](docs/configuration.md) for `strengths`, `subtask_for`, `temperature`, and reasoning settings.

Themes can be changed from Config → General → Theme. The built-in `default` theme adapts to your terminal background; custom themes are read from `~/.suna/themes/*.toml`. See [Themes](docs/themes.md).

## Suna App

[Suna App](https://github.com/alanchenchen/suna-app) is the official desktop client: a native window on macOS and Windows instead of a terminal. It contains no Runtime and no second Agent implementation; it starts or connects to the same daemon the TUI uses, over the public TCP protocol.

App and Runtime releases are independent. Compatibility depends on the protocol capabilities the Runtime reports at handshake, not matching version numbers, so do not assume every TUI feature is already available in the App.

## Using the TUI

| Key | Action |
|---|---|
| `Enter` | Send / confirm |
| `Shift+Enter`, `Ctrl+J` | Newline |
| `Esc` | Cancel run, go back, or close overlay |
| `↑` / `↓` | Recall previous / next input when the composer is empty |
| `Ctrl+T` | Expand or collapse the tool block in view |
| `Ctrl+R` | Toggle reasoning detail |
| `PgUp` / `PgDn` | Scroll; manual scrolling pauses follow |
| `Home` | View the start of the current long response when the composer is empty |
| `End` | Return to latest content and resume follow |
| `Ctrl+V` | Paste text; attach a clipboard image if no terminal text is provided |
| `Ctrl+C` | Quit |

Drag to select text, then press `y` to copy.

Common slash commands:

| Command | Action |
|---|---|
| `/new` | Replace the current idle exclusive session with a new one |
| `/sessions` | Join active sessions elsewhere or remove idle ones |
| `/model` | Open the model picker for the current conversation |
| `/model <ref>` | Switch the current model, e.g. `/model openai/gpt-4o-mini` |
| `/compact` | Manually compact current context |
| `/memory` | View user profile memory |
| `/mcp` | Open the MCP panel |
| `/skills` | Open the Skill panel |
| `/attachments` | Manage saved attachments |
| `/config` | Open configuration |
| `/help` | Open help |

Unknown `/text` input is sent as a normal message.

## Try these tasks

Suna is useful for local documents, code, research, diagnostics, APIs, and automation—not only repository edits.

**Get an independent second opinion**

```text
I need to decide between two options. Ask a subtask for an independent second opinion without using tools, then give me your recommendation. Pass it only the options and evaluation criteria.
```

Look for a `spawn` call with an empty tool allowlist. The worker receives only explicitly supplied context.

**Explore files, then review the findings**

```text
Help me understand this folder. Delegate exploration to a model suited to research, granting only listdir, readfile, and search. Summarize the findings, then ask another available model to review the summary without tools.
```

Configure multiple models to try cross-model delegation. The main Agent chooses from the candidates available to it and integrates the results.

**Make a change with confirmation**

For tool-level confirmation of non-read-only operations, select Guard's `ask` mode in `/config` and check that no matching allowed rule bypasses confirmation. The default `smart` mode does not ask before ordinary file writes.

```text
Clean up this note and save a clearer version. Explain the planned changes first, and wait for my confirmation before writing.
```

The prompt asks the Agent to discuss the change; `ask` mode separately enforces confirmation at tool execution.

## Tools and extensions

| Tool | Purpose |
|---|---|
| `readfile`, `listdir`, `search` | Read and explore local files by line range, path, structure, or content |
| `read_image` | Load an image from a local path, URL, or historical attachment reference |
| `writefile`, `editfile` | Write files or atomically apply exact replacements to one file |
| `filesystem` | Stat, create, move, copy, or remove filesystem paths |
| `exec` | Run commands; explicitly start, inspect, or stop managed background jobs |
| `http` | Send HTTP requests and inspect responses |
| `askuser`, `spawn` | Ask you a question, or delegate a bounded task to another model |

[Skills](docs/configuration.md) add reusable instructions and workflows; global Skill import uses static checks, optional LLM review, and user confirmation before enabling. [MCP configuration](docs/configuration.md) connects tools from trusted stdio servers.

## Safety boundary

For calls subject to Guard, hard checks precede allowed rules and mode policy. Matching allowed rules can approve calls before the mode-specific decision. Otherwise:

| Mode | Behavior |
|---|---|
| `smart` | Default. Read-only calls pass; non-read-only `exec` calls get LLM review; other writes pass |
| `ask` | Read-only calls pass; non-read-only calls require confirmation |
| `auto` | Allow calls except hard-blocked ones |
| `readonly` | Allow only statically classified read-only calls |

Workspace is an optional application-level path boundary for supported local tools and recognizable paths in commands. Suna's default data directory remains accessible, subject to sensitive-path checks. Local `read_image` sources currently do not receive the Guard workspace check.

Guard is not an OS sandbox: command analysis cannot constrain every path accessed by a script or program at runtime. MCP tools currently skip Guard, and MCP servers run with their process permissions. Only enable servers you trust. A subtask tool allowlist limits callable tools, not all effects of an authorized command or external tool.

## FAQ

<details>
<summary><b>Do MCP tools go through Guard?</b></summary>

No. MCP servers are external processes that run with their own permissions, and their tools currently bypass Guard entirely. Only enable servers you trust.
</details>

<details>
<summary><b>Is Guard a sandbox?</b></summary>

No. Guard is application-level protection over tool calls. Static command analysis cannot constrain every path a script opens at runtime, and a workspace boundary is a path check, not an isolation boundary.
</details>

<details>
<summary><b>Can a subtask see my conversation?</b></summary>

Only what the main Agent passes explicitly. A subtask does not inherit the main transcript, user memory, or tools; it gets the task, the supplied context and images, and the granted tool allowlist. The allowlist limits callable tools, not the effects of an authorized command.
</details>

<details>
<summary><b>What happens to a running task if I disconnect?</b></summary>

The daemon keeps the run going, but there is no complete event replay for a client that was away. A restored session is not a full archive of tool and reasoning output. Runs waiting on an approval or an answer are cancelled when the last attached client leaves.
</details>

<details>
<summary><b>Does changing the default model change existing sessions?</b></summary>

No. Each session stores its own `model_ref`. The default model only applies to new sessions.
</details>

<details>
<summary><b>Can I use the TUI and Suna App at the same time?</b></summary>

Yes. Both connect to the same daemon and read the same `~/.suna`. Closing one does not cancel a task running in the other.
</details>

<details>
<summary><b>Where is my data, and how do I back it up?</b></summary>

Everything lives under `~/.suna/`. Back up that directory while Suna is stopped. Do not delete database files as a routine recovery step; start diagnosis with the logs under `~/.suna/logs/`.
</details>

## Known limits

- No complete event replay after a client disconnects during a running task.
- No complete history search, vector knowledge base, or full multi-session management UI in the TUI.
- No scheduled tasks, triggers, file watching, or proactive execution.
- MCP is tools-only stdio integration, not full resources/prompts/sampling/OAuth support.
- No Skill sandbox or marketplace, no full OS sandbox, and no complete provider price accounting.

## Update

Quit the clients using the Runtime, stop the daemon if it is still running, then update:

```bash
suna stop
suna update
```

The updater shows release notes and asks before downloading, verifying checksums, and replacing the binary.

Suna is under active development. Back up important local data before upgrades or troubleshooting.

## Local data

| Path | Contents |
|---|---|
| `~/.suna/config.toml` | Model and Runtime configuration |
| `~/.suna/credentials.toml` | API keys |
| `~/.suna/memory.db` | Memory, session state, usage, and audit records |
| `~/.suna/skills/` | Global Skills |
| `~/.suna/themes/` | Custom themes |
| `~/.suna/attachments/` | Images and binary attachments |
| `~/.suna/mcp-workdirs/` | Default stdio MCP server working directories |
| `~/.suna/logs/` | Categorized logs |

Persisted sessions remain until explicitly deleted; this does not imply complete transcript replay. Guard audit entries and per-request usage records are retained for 30 days. SQLite reuses freed pages without automatic `VACUUM`, so cleanup may not immediately shrink the database file.

Project Skills are discovered when a session runtime is created, from compatible directories between its cwd and Git worktree root. They are project-managed, not toggled in Suna.

## Build a client

Run `suna serve --json` to start or discover the Runtime and obtain its authoritative TCP endpoint. The local-only protocol uses JSON-RPC-style NDJSON after `runtime.hello`; it is for trusted local clients, not unauthenticated remote exposure.

- [Client integration guide](docs/tcp-client.md) and [Protocol reference](docs/protocol.md)
- [Documentation index](docs/README.md)

## Development

Requires Go 1.26.2 or newer.

```bash
go build -o suna . && ./suna   # build and run
go test ./...                  # offline tests
go vet ./...
```

Architecture, testing conventions, the release process and the code map are documented in [`docs/`](docs/README.md).

## Stack

| | |
|---|---|
| **Runtime** | Go, single binary, macOS / Linux / Windows |
| **TUI** | [Bubble Tea v2](https://github.com/charmbracelet/bubbletea) with incremental rendering |
| **State** | SQLite (`memory.db`) and TOML config, all under `~/.suna` |
| **Protocol** | JSON-RPC-style NDJSON over Unix socket / Named Pipe, or loopback TCP |
| **Models** | OpenAI Responses, Anthropic Messages, OpenAI Chat compatible |

## Documentation

- [Configuration](docs/configuration.md)
- [Memory and background compaction](docs/memory.md)
- [Subtasks](docs/subtask.md)
- [Architecture](docs/architecture.md) and [Design notes](docs/design.md)
- [Performance](docs/performance.md)
- [Code map](docs/code-map.md) and [Current implementation](docs/current-implementation.md)
- [Development guide](docs/development.md)

## License

Suna is released under the [MIT License](LICENSE). Commercial and noncommercial use, modification, and redistribution are permitted under its terms. Keep the copyright and permission notice in copies or substantial portions of the software.
