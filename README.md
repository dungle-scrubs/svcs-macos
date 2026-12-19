# svcs

Preview changes to one Mac background service before you reload it.

Your backup runs at 2 a.m. and you want it to run at 4. Change the hour
in YAML, then use `svcs diff` to see what would change in the installed
LaunchAgent. The running job stays untouched. This example uses the
sample backup in this repository.

```console
$ HOME="$PWD/testdata/preview" svcs diff --service backup
differs    backup
--- installed
+++ desired
...
			<key>Hour</key>
-			<integer>2</integer>
+			<integer>4</integer>
...
```

## Install

On macOS with Git and Go 1.25.7 or later, run these commands in one shell.

```sh
git clone https://github.com/dungle-scrubs/svcs-macos.git
cd svcs-macos
sh scripts/install.sh
export PATH="$HOME/.local/bin:$PATH"
svcs --help
```

The installer builds one binary and refuses to replace an existing
`~/.local/bin/svcs`. It leaves your LaunchAgents alone. The example above
uses a sample home directory for that command only. Its placeholder command
does no work.

## Usage

### Preview your own schedule change

For an existing service called `backup`, edit its schedule in
`~/.config/svcs/fragments/`. For example, set `schedule: { hour: 4, minute: 0 }`
to run at 4 a.m. daily. Set `runAtLoad: false` to skip the extra run at load time.

```sh
svcs diff --service backup
```

### Apply one service

When the preview looks right, apply only that service. A changed schedule
reloads the job, so wait until any active backup finishes.

```sh
svcs apply --service backup
```

### Check what macOS has loaded

The preview compares files on disk. To check the loaded job and its last
exit code, ask for its status.

```sh
svcs status backup
```

### Check every service before a full apply

Look for removals in the preview. A full apply can remove managed jobs
missing from your YAML files, even when the directory is empty.

```sh
svcs diff
```

## Reference

Each YAML file in `~/.config/svcs/fragments/` contributes services to the
same installation. For a first service, copy the structure of the
[sample schedule](testdata/preview/.config/svcs/fragments/demo.yml) and
replace `/usr/bin/true` with the absolute path to your executable.

The `--fragments` flag changes only the input directory. All copies of svcs
under the same home directory share installation data in `~/.local/share/svcs`
and jobs in `~/Library/LaunchAgents`. Use `--service` to limit an apply or diff
to one job.

See the [command and configuration reference](docs/reference.md) for
status JSON, exit codes, health checks, and optional 1Password support.
Review commands in a service definition before you use it. Both `doctor`
and compact or JSON `status` run configured health checks.

## Contributing

Run the checks from the repository root.

```sh
make test vet smoke
```

The smoke check verifies CLI help. The [manual test](AGENTS.md) uses
a disposable macOS account and changes a LaunchAgent.

## License

[MIT](LICENSE)
