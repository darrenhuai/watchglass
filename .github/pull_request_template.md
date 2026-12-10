## What this changes

<!-- What and why, in a few sentences. Link the issue if there is one. -->

## How it was checked

<!-- What you ran or tried. For UI changes, a screenshot. -->

- [ ] `go build ./... && go vet ./... && test -z "$(gofmt -l .)" && go test -timeout 20m ./...` passes
- [ ] Docs updated if behaviour or wording changed
- [ ] No real tokens, webhook URLs or passwords anywhere in the diff
