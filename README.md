# kagent-agy-bridge

Use the [Antigravity CLI](https://antigravity.google/docs/install/?tab=cli) from a kagent Bring Your Own agent. A kagent Actor accepts text chat over A2A and forwards each turn to a runner. The runner calls the Antigravity Agent Client Protocol (ACP) over standard input and output.

## Deploy

- Use kagent 1.0.1 and Agent Substrate 1.0.0. The image targets `linux/amd64`.
- Run the image with the `runner` argument on a private network. Set `AGY_BRIDGE_TOKEN` from a Kubernetes Secret with a value of at least 32 bytes. The runner listens on port 8080 and responds to `GET /readyz`. This endpoint checks HTTP availability.
- Run `/usr/local/bin/install-agy` in an init container using the same image. Mount a shared writable volume at `/opt/agy` for both containers. The installer fetches the official Antigravity CLI, checks its SHA-512 digest and version, and installs it as `/opt/agy/agy`.
- Give the runner a writable home at `/home/agy` and workspace under `/tmp`. The containers run as UID/GID 1000. Sign in as the account owner with `kubectl exec -it deployment/agy -- env HOME=/home/agy /opt/agy/agy acp --login`, substituting your deployment name. Sign in again when the runner home is recreated.
- Use the image with the `actor` argument in your BYO agent. Set `AGY_RUNNER_URL` to the runner's HTTP origin, without a trailing slash. Configure the Substrate egress policy to replace the Actor's placeholder bearer header with the runner Secret for that origin. The Actor uses the kagent bootstrap configuration in `/config` and stores the linked Antigravity session ID in `/data`.

The runner uses the signed-in Google account. Limit access to that account's owner. The bridge accepts text only, handles one turn at a time, and uses Antigravity's plan mode.

## Build and release

```sh
go test -mod=readonly ./...
docker buildx build --platform linux/amd64 --load -t agy-bridge:local .
docker run --rm --entrypoint /usr/local/bin/install-agy agy-bridge:local
```

Pull requests run the build, Go tests, and installer smoke test. A `vMAJOR.MINOR.PATCH` tag on a commit from `main` publishes the bridge image to `ghcr.io/antfrog/kagent-agy-bridge` using the repository's GitHub Actions token. Restrict creation and updating of `v*` tags to maintainers. Make the GHCR package public after its first publish and use the digest from the workflow summary in deployments.

The image includes the bridge and installer. The installer downloads the CLI directly from Google. Use of Antigravity is subject to [Google's terms](https://antigravity.google/terms).

## License and coffee

Feel free to use this project commercially, modify it, and share it under the [Apache License 2.0](LICENSE).

If it helped you, buy me a coffee. ☕ It's entirely optional.
