# AGENTS.md

Guidelines for coding agents working in `byo-cli-agents`.

## Git Worktree Workflow (Required)

Always do all work inside a dedicated git worktree under `.worktrees/` (already ignored in `.gitignore`). Do **not** edit files or commit directly on the main checkout.

1. Fetch the latest `origin/main` and create a new worktree and branch:

   ```sh
   git fetch origin
   git worktree add -b <branch-name> .worktrees/<worktree-name> origin/main
   ```

2. Perform all file edits, builds, tests, commits, pushes, and PR creation from inside `.worktrees/<worktree-name>`.
3. Keep the root checkout clean on `main`.
4. After the PR is merged, clean up the worktree when appropriate:

   ```sh
   git worktree remove .worktrees/<worktree-name>
   ```

## Repository Overview

- `main.go` — CLI entrypoint (`byo-cli-agents actor|runner`) and shared request/response types & limits.
- `actor.go` — kagent BYO A2A actor server; manages `/data/sessions/<sha256(ContextID)>` and calls the runner at `AGY_RUNNER_URL`.
- `runner.go` — Private HTTP runner (`:8080`, `GET /readyz`, `POST /v1/turn`); authenticates via `AGY_BRIDGE_TOKEN` and runs `/opt/agy/agy acp` over stdin/stdout.
- `bridge_test.go` — Go unit tests for ACP session handling and runner token validation.
- `Dockerfile` — Multi-stage `linux/amd64` image (`golang` build + `alpine` runtime as UID/GID `1000:1000`).
- `install-agy.sh` — Init-container script that downloads, SHA-512 verifies, and installs the Antigravity CLI to `/opt/agy/agy`.
- `.github/workflows/image.yaml` — CI build/test verification on PRs & `main`, and GHCR image publishing on `vMAJOR.MINOR.PATCH` tags from `main`.
- `.github/workflows/lint.yaml` — CI lint checks (`gofmt`, `go vet`, `shellcheck`) on PRs & `main`.

## Verification

Run the relevant checks from inside your worktree before opening or updating a PR:

```sh
# Go formatting, vet, and unit tests
gofmt -l .
go vet -mod=readonly ./...
go test -mod=readonly ./...

# Shell script lint (when install-agy.sh changes)
shellcheck install-agy.sh

# Container image build (when Dockerfile, Go code, or install-agy.sh changes)
docker buildx build --platform linux/amd64 --load -t byo-cli-agents:local .

# Installer smoke test (when install-agy.sh or Dockerfile changes)
docker run --rm --entrypoint /usr/local/bin/install-agy byo-cli-agents:local
```

## Documentation

- `README.md` (English) is the primary README, with translations in `README.ko.md` (Korean) and `README.ja.md` (Japanese).
- Whenever user-facing behavior, configuration, or deployment instructions change, update all three README files and keep their cross-language links intact.

## Safety & Releases

- Never commit credentials, Google account tokens, or `AGY_BRIDGE_TOKEN` values.
- Target Pull Requests against `main`.
- Release tags (`vMAJOR.MINOR.PATCH`) must point to commits on `main`.
