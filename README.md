# byo-cli-agents

[![Build](https://img.shields.io/github/actions/workflow/status/antfrog/byo-cli-agents/image.yaml?branch=main&label=build)](https://github.com/antfrog/byo-cli-agents/actions/workflows/image.yaml)
[![Lint](https://img.shields.io/github/actions/workflow/status/antfrog/byo-cli-agents/lint.yaml?branch=main&label=lint)](https://github.com/antfrog/byo-cli-agents/actions/workflows/lint.yaml)
[![GHCR](https://ghcr-badge.egpl.dev/antfrog/byo-cli-agents/latest_tag?label=ghcr&color=%23007ec6)](https://github.com/antfrog/byo-cli-agents/pkgs/container/byo-cli-agents)
[![Go Version](https://img.shields.io/github/go-mod/go-version/antfrog/byo-cli-agents)](go.mod)
[![License](https://img.shields.io/github/license/antfrog/byo-cli-agents)](LICENSE)

English | [한국어](README.ko.md) | [日本語](README.ja.md)

Run OAuth-authenticated coding CLIs as Bring Your Own (BYO) **A2A (Agent-to-Agent)** agents in Kubernetes.

`byo-cli-agents` exposes CLI-based agents over the A2A text chat protocol (currently integrated with [kagent](https://kagent.dev/) BYO agents and supporting the [Antigravity CLI (`agy`)](https://antigravity.google/docs/install/?tab=cli) over ACP, with additional OAuth-authenticated CLIs planned).

---

## How It Works

The same container image runs in two roles: **Actor** and **Runner**.

```mermaid
flowchart LR
    K["kagent (A2A)"] -->|"A2A text chat"| A["Actor (byo-cli-agents actor)"]
    A -->|"HTTP POST /v1/turn + placeholder token"| E["Agent Substrate Egress"]
    E -->|"Replaces with AGY_BRIDGE_TOKEN"| R["Runner (byo-cli-agents runner)"]
    R -->|"ACP over stdin/stdout"| CLI["Antigravity CLI (/opt/agy/agy)"]
```

1. **Actor (`byo-cli-agents actor`)** — Runs as your kagent BYO A2A agent. It receives text messages over A2A, tracks the Antigravity session ID per context, and forwards each turn to the Runner.
2. **Runner (`byo-cli-agents runner`)** — Runs on a private network. It validates the shared bearer token, launches `/opt/agy/agy acp` over stdin/stdout, and returns Antigravity's response.
3. **Installer (`/usr/local/bin/install-agy`)** — Runs in an init container alongside the Runner. On pod startup, it resolves the latest official Antigravity CLI release from Google (or a pinned version via `AGY_VERSION`), verifies its SHA-512 checksum and version, and installs it to `/opt/agy/agy`.

---

## Requirements

- **kagent**: `1.0.1`
- **Agent Substrate**: `1.0.0`
- **Platform**: `linux/amd64`
- **Container user**: runs as UID/GID `1000:1000`

---

## Deployment

### 1. Deploy the Runner

Run the container image on a **private network** with the `runner` argument:

- **Init container**: Use the same image with entrypoint `/usr/local/bin/install-agy`. Mount a shared writable volume at `/opt/agy` in both the init container and the Runner container.
  - By default (`AGY_VERSION` unset or `latest`), the installer checks Google's official release manifest on pod startup and installs or updates to the latest Antigravity CLI (skipping re-download if `/opt/agy/agy` already matches the target version).
  - To pin a specific release, set `AGY_VERSION` (for example, `1.5.25-4542227695927296`) together with `AGY_SHA512` (and optionally `AGY_URL` for a custom HTTPS mirror).
- **Writable directories**: Mount writable storage for the Runner's home directory at `/home/agy` and workspace area under `/tmp` (owned by or writable by UID/GID `1000`).
- **Authentication token**: Set `AGY_BRIDGE_TOKEN` from a Kubernetes Secret (must be at least **32 bytes**).
- **Port & health check**: The Runner listens on port `8080` and exposes `GET /readyz` (returns HTTP `204` when the HTTP server is up).

### 2. Sign In to Google

The Runner authenticates with Antigravity using a Google account stored in `/home/agy`. Sign in as the account owner from inside the Runner pod:

```sh
kubectl exec -it deployment/agy -- env HOME=/home/agy /opt/agy/agy acp --login
```

*(Replace `deployment/agy` with your actual Runner deployment name.)*

> **Note:** If `/home/agy` is wiped or recreated, you will need to sign in again.

### 3. Deploy the Actor (kagent BYO Agent)

Configure your kagent BYO agent to use the same image with the `actor` argument:

- **Runner URL**: Set `AGY_RUNNER_URL` to the Runner's HTTP origin (for example, `http://agy-runner.default.svc.cluster.local:8080`).
- **Egress policy**: Configure the Agent Substrate egress policy to replace the Actor's placeholder `Authorization` bearer header with the Runner's `AGY_BRIDGE_TOKEN` Secret for that origin.
- **Instructions**: When the AgentTemplate sets `systemPrompt`, the Actor prepends it to the first turn of each conversation (sharing the 16 KiB limit on that turn).
- **Paths**: The Actor reads kagent's bootstrap configuration from `/config` and stores per-context Antigravity session IDs under `/data/sessions`. When upgrading from a version that used `/data/agy-session-id`, existing conversations start a new Antigravity session on their next turn.

### Configuration Summary

| Component | Argument / Entrypoint | Environment Variables | Volumes / Paths | Network |
| --- | --- | --- | --- | --- |
| **Init container** | `/usr/local/bin/install-agy` | `AGY_VERSION` (optional, default `latest`), `AGY_SHA512` (optional; required for older pinned versions or `AGY_URL`), `AGY_URL` (optional) | `/opt/agy` (writable, shared with Runner) | Outbound HTTPS to Google |
| **Runner** | `runner` | `AGY_BRIDGE_TOKEN` (Secret, ≥ 32 bytes) | `/opt/agy` (from init), `/home/agy` (writable), `/tmp` (writable) | Listens on `:8080` (`GET /readyz`, `POST /v1/turn`) |
| **Actor** | `actor` | `AGY_RUNNER_URL` | `/config` (kagent bootstrap), `/data` (session state) | A2A via kagent; egress to Runner via Substrate |

---

## Security & Limitations

- **Single account owner**: The Runner uses the signed-in Google account. Restrict access to that account's owner only.
- **Text-only**: Text messages only (prompts up to 16 KiB, replies up to 256 KiB, 2-minute timeout per turn).
- **One turn at a time**: The Runner processes a single turn concurrently; overlapping requests return HTTP `429`.
- **Plan mode**: Antigravity runs in `plan` mode, and ACP tool/permission requests are automatically declined.
- **Terms of service**: The container image contains only this runtime and the installer script—the installer downloads the Antigravity CLI directly from Google. Use of Antigravity is subject to [Google's Terms of Service](https://antigravity.google/terms).

---

## Development & Release

### Local Build & Test

```sh
# Run unit tests
go test -mod=readonly ./...

# Build the container image
docker buildx build --platform linux/amd64 --load -t byo-cli-agents:local .

# Smoke-test the Antigravity CLI installer
docker run --rm --entrypoint /usr/local/bin/install-agy byo-cli-agents:local
```

### CI & Publishing

- **Pull requests and `main` pushes** automatically run the `linux/amd64` image build, Go tests, CLI installer verification, and lint checks (`gofmt`, `go vet`, `shellcheck`).
- **Releases** are triggered by pushing a `vMAJOR.MINOR.PATCH` tag on a commit from `main`. GitHub Actions publishes the image to `ghcr.io/antfrog/byo-cli-agents` using the repository's `GITHUB_TOKEN`.
- **Maintainer checklist**:
  - Restrict creating and updating `v*` tags to maintainers.
  - Make the GHCR package public after the first publish.
  - Pin deployments to the image digest printed in the workflow summary.

---

## License

Feel free to use this project commercially, modify it, and share it under the [Apache License 2.0](LICENSE).

If this project helped you, buy me a coffee. ☕ It's entirely optional.
