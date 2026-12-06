# plumb

Plumb is a toolbox for PostgreSQL resilience and recovery. Its first command-line tool, `pg-resilience`, is designed to assess how much acknowledged data a cluster could lose if its primary or an entire zone failed, and how soon clients could write again.

**v0.1.0** provides CLI help, build information, and shell completion. The next release adds the offline core of `pg-resilience`: `schema`, `validate`, and `check` — RPO/RTO verdicts against a declared cluster topology, with text, markdown, and JSON reports. A second tool, `pg-restore-verify`, is planned for point-in-time restore testing.

## Run pg-resilience

Download the archive for your operating system and processor, then extract it. For example, choose `windows-x86_64` for a 64-bit Intel or AMD Windows PC, or `darwin-arm64` for an Apple silicon Mac. Each archive contains a standalone executable. [Download v0.1.0](https://github.com/mnantu/plumb/releases/tag/v0.1.0)

From the extracted directory, use PowerShell on **Windows**.

```powershell
.\pg-resilience.exe --help
.\pg-resilience.exe version
```

On **Linux or macOS**, use the executable in the extracted directory.

```sh
./pg-resilience --help
./pg-resilience version
```

`version` prints the version, Git commit, and build date. Use `--version` for a one-line version or `completion --help` for the supported shells. These commands work without a PostgreSQL connection.

## Run from source

With Go 1.26 or later, run the CLI from the repository root.

```sh
go run ./cmd/pg-resilience --help
```

See the [toolbox plan](PLAN.md) for the policy format, failure scenarios, and milestones.
