# Service configuration and commands

## Configuration

By default svcs reads every `*.yml` / `*.yaml` file in
`~/.config/svcs/fragments/`. Override with `--fragments <dir>` on any
command. This option changes the input directory only. The same installation
and LaunchAgents directory are used. A full apply treats even an empty
directory as the complete desired set. Use `--service NAME` with apply or
diff to skip pruning. Both reject positional arguments, empty selectors,
and unknown service names.

Each fragment is the top-level shape `version: 1` plus a `services` map,
where each key is a service name (the launchd label defaults to
`com.svcs.<name>`). Key fields per service:

| Field | Description |
|---|---|
| `command` *(required)* | Executable path, absolute or `~`-prefixed. |
| `args` | Arguments passed to `command`. |
| `workingDirectory` | Working directory for the process. |
| `runAtLoad` | Start the job at load time (default `true`). |
| `keepAlive` | `true`/`false`, or a dict of sub-conditions (`successfulExit`, `crashed`, `networkState`, `afterInitialDemand`). |
| `throttleInterval` | Minimum seconds between restart attempts. |
| `schedule` | `StartCalendarInterval` - `minute`/`hour`/`day`/`weekday`/`month`; missing fields mean "any". |
| `processType` | QoS hint: `Background`, `Standard`, `Adaptive`, `Interactive`. |
| `environment` | Env vars. Values beginning with `op://` are exported as references in the wrapper script and resolved into the child environment by `op run` at launch time. |
| `opchainIdentity` | The opchain identity that resolves the service's `op://` references, at launch and in `doctor`. Unset means `primary`, with bare `op` as the fallback when opchain is not installed. When set on a service with `op://` values, the service starts only through `opchain <identity>`; without opchain on the service's `PATH` the wrapper exits 127. On a service without `op://` values it has no effect and is a warning. A failed apply that restores the previous files also restores the previous wrapper, so the previous identity configuration stays in force until a later apply installs a new wrapper. |
| `logs.stdout` / `logs.stderr` | Log file paths. |
| `health.command` | Shell command run by `doctor` and by compact and JSON status. |

Each file must contain one YAML document. The parent directories of any
configured logs must exist before apply. A failed precheck leaves the
installed job in place.

### Fragment rules

- **One writer per fragment.** The file name is the fragment name; svcs
  records it in each plist it installs.
- **Invalid fragments are isolated.** A fragment that fails validation is
  skipped and reported; its existing services are left exactly as they are,
  and the other fragments still apply.
- **Duplicate names are refused.** A service name defined in two fragments is
  skipped in both and reported, so a new definition cannot go live while the
  old one remains.
- **Labels must be unique.** If two names resolve to one label, apply skips
  both, preserves their installations, processes unrelated jobs, and exits
  with an error. The JSON report lists conflicts in `duplicate_labels`.

For inline validation and completion, point your editor's YAML language
server at [`svcs.schema.json`](../svcs.schema.json).

## Commands

| Command | Description |
|---|---|
| `apply` | Reconcile the fragment union to launchd; prunes services that left every fragment. |
| `diff` | Preview plist and wrapper changes, removals, and preserved jobs. Wrapper contents stay hidden. |
| `status [<service>]` | Show service status as a compact summary, `--json`, or `--raw` passthrough of `launchctl print`. |
| `restart <service>` | Reload the installed plist: bootout, wait for removal, then bootstrap. Skip kickstart for RunAtLoad jobs; otherwise start without killing a running instance. |
| `stop <service>` | Unload a service and keep its plist. Requires a plist owned by this installation. An already unloaded job succeeds. |
| `logs <service>` | Tail the configured log paths for a service. |
| `destroy <service>` | Strictly remove a managed service: bootout + delete plist + delete wrapper. |
| `doctor` | Read-only validation of config and runtime state. |

`apply` and `restart` wait for a loaded job to disappear before bootstrapping
its replacement, polling every 100 ms. `--unload-timeout` defaults to `10s`;
set it longer than the job's exit timeout (for example, `--unload-timeout 30s`).
A timeout names the label and stops before bootstrap. Restart uses the installed
plist, not unapplied YAML changes.

### Apply and inspection behavior

A change to the source fragment alone updates the marker without restarting
the job. A change to wrapper contents reloads the job. Apply never sends a
kickstart, even with `--force`. Use `restart` to start a manual job immediately.
Launchd still honors the job's run-at-load and keep-alive settings.

If a replacement fails after unload and the job is absent, svcs attempts
to restore the previous files. It automatically reloads only a previously
loaded job with `keepAlive: true` and no calendar schedule. Apply still exits
with an error. Check the failure details and status before retrying.

Diff shows when removal of an old label depends on successful replacement.
If a plist already exists and svcs cannot verify ownership, diff reports a
blocked replacement and exits with an error. It compares files without
checking live load state. Doctor, diff, logs, and
status never initialize the installation. Doctor, diff, and compact status
report invalid fragments and conflicts, show available results, and exit
with an error when input is incomplete. Raw status reports an unloaded job
as an error. Stop keeps the plist, so a later apply can load the job again.

### Status JSON

`svcs status --json` writes one document, `{"version": 1, "services": [...]}`,
with services sorted by name. `svcs status <service> --json` uses the same
shape with one record. `--json` and `--raw` cannot be combined.

| Field | Value |
|---|---|
| `name`, `label` | Service name and launchd label. |
| `fragment` | Absolute path to the owning `.yml` or `.yaml` file. |
| `file` | `present` or `missing`, for the installed plist. |
| `loaded` | Boolean from `launchctl print`. |
| `kind` | `schedule` when a calendar schedule exists, otherwise `daemon` for keep-alive services, otherwise `at-load`. The last category includes manually started services with `runAtLoad: false`. |
| `schedule` | Present only for schedules, with the configured `minute`, `hour`, `day`, `weekday`, and `month` fields. Unset fields are omitted. |
| `state` | `running`, `waiting`, or `not running`. Launchd's `spawn scheduled` state maps to `waiting`; other inactive states map to `not running`. |
| `pid` | Process ID, or `null` when no process exists. |
| `runs` | Launchd run count, or `0` when the job is unloaded. |
| `lastExitCode` | Last numeric exit code, or `null` when no exit code is available, including jobs that never exited or terminated by signal. |
| `health` | `ok`, `fail`, or `none`. Failed or timed-out health commands report `fail`; an absent health command reports `none`. |
| `checkedAt` | UTC RFC 3339 time after the health check, or the observation time when no health command exists. |

Health checks run with at most four commands concurrently and retain their
configured `timeoutSeconds`, which defaults to five seconds. Missing plists,
unloaded jobs, nonzero last exits, and failing health checks still exit `0`.
For unloaded jobs, `state` is `not running`, and `pid` and `lastExitCode` are `null`.

A failure to read status exits `1`, following the existing CLI convention.
Read failures include invalid fragments, duplicate service names, an unknown
service, filesystem errors, launchctl errors, or missing or malformed runtime
fields. In JSON mode these failures write
`{"version": 1, "error": {"code": "status-read", "message": "..."}}` to stdout.
Diagnostics go to stderr. Status reads do not create directories or an install ID.
