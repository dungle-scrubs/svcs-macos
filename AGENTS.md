# Build and test svcs

```bash
make build    # go build ./...
make test     # go test ./...
make vet      # go vet ./...
make smoke    # build + run --help, assert all 8 commands appear
```

`make smoke` exercises only `--help`. The full smoke procedure against real
launchctl is manual and described below.

## Smoke procedure (M7 hello-world)

This procedure runs `svcs apply` against `testdata/smoke/fragments/hello.yml`,
which defines a single `sleep 999` service under the label
`com.svcs.test-helloworld`. Use a disposable test account for these steps.

**Scope every apply to the test service.** The fragments flag changes the
input directory but uses the same installation. A full apply here can
remove unrelated jobs. Use a test account if the label is already in use.

Build the binary with `make build` and create the log directory first.

```bash
mkdir -p "$HOME/Library/Logs/svcs-test"
```

### Install the test service

```bash
./svcs apply --service test-helloworld --fragments testdata/smoke/fragments
launchctl print "gui/$UID/com.svcs.test-helloworld" | head -5
```

Expect: summary reports `applied=1`, and `launchctl print` exits 0 (job is
loaded). The plist is written to
`~/Library/LaunchAgents/com.svcs.test-helloworld.plist`.

### Apply the same file again

```bash
./svcs apply --service test-helloworld --fragments testdata/smoke/fragments
```

Expect: summary reports `unchanged=1`. No file mutation, no bootout/bootstrap
on the launchctl side. only the loaded-state `print` runs.

### Restore an unloaded job

```bash
launchctl bootout "gui/$UID/com.svcs.test-helloworld"
./svcs apply --service test-helloworld --fragments testdata/smoke/fragments
launchctl print "gui/$UID/com.svcs.test-helloworld" | head -5
```

Expect: summary reports `applied=1` with a "loaded-state self-heal" reason.
The plist on disk does not change (mtime preserved). The job is loaded again
after the second apply.

### Remove the test job

```bash
./svcs destroy test-helloworld --fragments testdata/smoke/fragments
```

## JSON Schema

`svcs.schema.json` at repo root encodes the v1 service schema (JSON
Schema 2020-12). Editor linting via `# yaml-language-server: $schema=...`
in the user's `services.yml`.
