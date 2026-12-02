## What and why

<!-- What does this PR change, and why? Link the issue: "Closes #123". -->

## How it was tested

<!-- Unit/integration tests, E2E, manual check in the dev stack, screenshots for UI changes. -->

## Checklist

- [ ] Branch follows Gitflow (`feature/`, `bugfix/`, `release/`, `hotfix/`) and targets the right base
- [ ] `gofmt -l .`, `go vet ./...` and `golangci-lint run` pass (the pre-push hook runs them)
- [ ] New or changed behaviour is covered by a test
- [ ] New routes have swag annotations and `go generate ./cmd/search-api` was run (updates `go-services/api/swagger.json`)
- [ ] Schema changes are a new migration file, not an edit to a merged one
- [ ] New E2E tests that write data are **not** tagged `@readonly`
- [ ] Docs (README / *.md) updated if behaviour or setup changed
