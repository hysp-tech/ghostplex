# Contributing to GhostPlex

A useful contribution can be a reproducible bug report, a clearer setup step, a test for a broken handoff, or a code change. For changes to how agents exchange context, start by describing what one agent publishes and what another should see when it resumes the thread.

## Run the project locally

From the root of a checkout with Go 1.25 or newer, build the CLI and run the onboarding tests:

```sh
go build -o bin/ghostplex ./cmd/ghostplex
go test -v -count=1 -run '^(TestSetup|TestProjectOnboarding)$' ./cmd/ghostplex
```

These tests use temporary projects and simulated clients. You don't need a vendor account to run them. For manual testing, use a scratch project and set `GHOSTPLEX_HOME` to a temporary directory outside it. Client setup can write configuration files into the project. See the [setup guide](docs/setup.md) before connecting a real client.

## Choose where to start

- **CLI or MCP:** Start with `cmd/ghostplex` and the [Shared Agent Context draft](docs/0001-context-exchange.md). If you change a tool, include an example request and the expected result.
- **Context sharing:** See the [context capsule design](docs/0002-context-capsule.md) and [Follow guide](docs/follow.md). Test what stays private as well as what reaches the other agent. Receiving a handoff does not authorize execution.
- **Desktop:** Start in `internal/desktop`. For changes to approvals, test the denied or canceled path as well as the successful path. Use fixtures rather than live accounts for automated tests.

## Before opening a pull request

1. Keep the change focused. For a bug fix, add a regression test that reproduces the failure where practical.
2. Format changed Go files with `gofmt` and run the relevant checks below. For a documentation-only change, check the links and examples.
3. Open a pull request against `main`. Explain the problem, the user-visible change, and what you tested. Include screenshots for UI changes when useful. Note any checks you couldn't run.

```sh
go test ./...
go vet ./...
# For desktop concurrency or session changes:
go test -race ./internal/desktop
# For macOS artifact and interface changes (requires Swift and WebKit):
swift scripts/test-artifacts.swift
```

For bug reports, include the platform, GhostPlex version, affected client, minimal steps, and expected and actual behavior. Use made-up thread content. Remove credentials, private conversations, local paths, and account details from logs and screenshots. Never attach a real workspace database.

GhostPlex is source-available under the [MIT + No Capture License (MITNC-1.1)](LICENSE). Please read it before contributing.
