# Contributing

## Build and test

```bash
go vet ./...
go test ./...
go build -o wazzapi ./cmd/wazzapi
```

## Update the built-in schema

The CLI embeds the public OpenAPI schema in `internal/spec/openapi.json`. Regenerate it after a public API change:

```bash
scripts/update-spec.sh                          # from the WazzAPI platform repo (../../apps/api)
scripts/update-spec.sh https://api.wazzapi.com  # from a deployed API
```

Only `/api/v1` paths become commands. The command name comes from the FastAPI handler name in the operationId, without the tag noun. A name collision fails `spec.Parse` and the test suite.

## Design

- All API calls go through the [WazzAPI Go SDK](https://github.com/wazzapihq/wazzapi-go) (`Client.Do`). The CLI adds command generation, credential storage, and output.
- The CLI sends the credential as `Authorization: Bearer` and never verifies it. The engine verifies API keys and OAuth tokens.
- `auth login` uses Ory Hydra: discovery (RFC 8414), Dynamic Client Registration (RFC 7591), and authorization code with PKCE S256 on a loopback redirect (RFC 8252). The client registers the API base URL as its audience, so token refresh works.
- Hydra rotates refresh tokens and revokes a token family when a refresh token is reused. The CLI refreshes under a lock file and reloads the config inside the lock.

Call graph:

```ts
Production
main → cli.Run
  → spec.Load (cache file, else embedded schema) → spec.Parse → assignNames
  → rootCommand → operationCommand (one per public operation)
  → runOperation
    → wazzapi.PathSegment, jsonBody | multipartBody
    → app.send
      → wazzapi.Client.Do
        → tokenSource.Token → auth.Resolver.Token (flag > env > profile; refresh under lock)
      → on 401 with OAuth: tokenSource.force → wazzapi.Client.Do
    → writeResponse
  → auth login → OAuthClient.Discover → Register (DCR) → Login (PKCE loopback) → UpdateConfig

Tests
cli_test → cli.Run → httptest engine and httptest Hydra token endpoint
spec_test → spec.Parse (embedded schema)
```

## Release

Push a `v*` tag. The `Release` workflow runs the tests, then GoReleaser builds archives for Linux, macOS, and Windows (`amd64`, `arm64`), writes `checksums.txt`, and publishes the GitHub release. `install.sh` installs the latest release.

```bash
git tag v0.2.0
git push origin v0.2.0
```

Keep the archive name `wazzapi_<version>_<os>_<arch>` in `.goreleaser.yaml`. `install.sh` and the README depend on it.
