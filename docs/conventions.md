# plumb — shared conventions

Every tool in the plumb toolbox follows the same conventions so that operators
can rely on one mental model across `pg-resilience`, `pg-restore-verify`, and
any tool added later. This document is the canonical reference; it captures the
conventions from PLAN.md §0 and expands the ones that have a concrete shape
(config envelope, report envelope, exit codes, evidence vocabulary,
credentials, logging).

The conventions have two audiences:

- **Humans** — the text/Markdown report and the CLI surface are designed for
  them.
- **Machines** — the JSON report, the exit codes, and the policy `schema`
  subcommand are stable contracts that CI and the DBaaS can depend on.

Versioning rule: the policy `apiVersion`, the report `reportVersion`, and the
binary version are three independent versioning axes. A binary release (one
semver tag for all tools in the module) does not, by itself, change the policy
or report schema version.

---

## 1. Config (policy) envelope

Every tool reads its configuration from a YAML policy file with a shared
envelope: `apiVersion` identifies the plumb API generation, `kind` identifies
the tool.

| Field | Value (today) | Notes |
|---|---|---|
| `apiVersion` | `plumb/v1alpha1` | Shared across all tools. Keep `v1alpha1` until the schema survives real use, then freeze as `v1` with conversion. |
| `kind` | tool-specific | `ResiliencePolicy` (pg-resilience), `RestorePolicy` (pg-restore-verify), … |
| `metadata.name` | operator label | Used in reports and for drill confirmation. |
| `metadata.environment` | `staging` \| `lab` \| `production` \| … | Drills check this against `drills.allowed_environments`. |

Example (pg-resilience):

```yaml
apiVersion: plumb/v1alpha1
kind: ResiliencePolicy
metadata:
  name: orders-db
  environment: staging
# ... cluster, scenarios, objectives, evidence, drills, report ...
```

### Validation, in layers

Policy validation runs in three ordered layers. The `kind`-specific semantics
are enforced in Go; the first two layers are tool-agnostic.

1. **Syntactic** — the file parses as YAML. Errors carry line and column.
2. **Schema** — JSON Schema validation: types, enums, required fields,
   duration types. The canonical schema is what the `schema` subcommand prints.
3. **Semantic** — Go code that only the tool can know: objectives reference
   existing scenarios, `lose` selectors refer to known failure domains,
   `rpo: 0s` combined with a percentile statistic warns (a percentile can't
   prove zero), the drill write path is not the monitoring DSN, and credentials
   never appear inline.

A `validate`-style entry point in every tool runs all three layers and reports
where a failure occurred.

### `schema` subcommand (every binary)

Every plumb binary exposes a `schema` command that prints the JSON Schema for
its policy `kind`. This makes the policy reference self-documenting and lets
editors/CI validate policies without running the tool.

```
pg-resilience schema     # print JSON Schema for ResiliencePolicy
```

---

## 2. Report envelope

A single run produces **one JSON report envelope**. Text and Markdown are
renderers over that envelope — the JSON is the contract.

```json
{
  "reportVersion": "1alpha1",
  "tool": "pg-resilience",
  "cluster": "orders-db",
  "generatedAt": "2026-12-05T10:12:00Z",
  "results": [
    {
      "scenario": "zone-loss",
      "case": "eu-west-1a",
      "objective": "RTO",
      "target": "2m",
      "verdict": "pass",
      "evidence": {
        "strength": "drilled",
        "detail": "71s to first write @ 0.9x peak",
        "refs": ["drill:2026-11-20/zone-loss/eu-west-1a"]
      }
    }
  ]
}
```

Envelope fields:

| Field | Meaning |
|---|---|
| `reportVersion` | Version of the report schema. Independent of the binary version. Lets CI and the DBaaS depend on the shape without breaking. |
| `tool` | Which plumb tool produced the report (`pg-resilience`, `pg-restore-verify`, …). |
| `cluster` | `metadata.name` from the policy — the cluster the report is about. |
| `generatedAt` | UTC RFC 3339 timestamp of the report. |
| `results[]` | One entry per objective × case, each with a verdict and evidence. |

### Verdict

Each result carries exactly one verdict:

| Verdict | Meaning |
|---|---|
| `pass` | The objective is met, backed by evidence. |
| `fail` | The objective is not met. |
| `unknown` | The objective can't be determined from available evidence. |

`unknown` is not the same as `fail`. Whether an all-`unknown` run exits non-zero
is controlled by the policy's `report.unknown_is` (`fail` \| `warn` \| `pass`).

### Evidence

Every verdict is paired with an **evidence strength** (one of the shared
vocabulary, §4) and **evidence references**. References point at the durable
records that justify the verdict (a stored drill result, a lag sample, a
configuration fact) so a reader can trace the number back to its source.

The text and Markdown renderers show this as a compact, scannable form; for
example:

```
orders-db · check · 2026-12-05T10:12Z · policy v1alpha1

zone-loss[eu-west-1a]  RPO ≤5s   FAIL     measured  max lag 18s at 2026-11-28 19:02 (14d window; 41m over target)
zone-loss[eu-west-1a]  RTO ≤2m   PASS     drilled   71s to first write @ 0.9x peak (2026-11-20)
zone-loss[eu-west-1b]  RTO ≤2m   UNKNOWN  estimated ≥34s; no valid drill (stale: failover_config changed 2026-11-02)
primary-crash          RPO 0s    FAIL     proven    synchronous_commit=local; no synchronous standby   [REP-002]

1 pass · 2 fail · 1 unknown
```

---

## 3. Exit codes

Exit codes are a stable contract for CI and scripting. All tools use the same
table:

| Code | Meaning |
|---|---|
| `0` | All pass. |
| `1` | At least one objective failed. |
| `2` | Unknown only — no objective passed or failed; every verdict is `unknown`. Honors `report.unknown_is`. |
| `3` | Invalid policy — the policy failed validation (§1). The tool did not reach evaluation. |
| `4` | Runtime error — a discovery, connection, or internal failure. The tool could not complete. |

Exit codes encode the *outcome of the run*, not a shell-level error. Code `3`
means "your config is wrong, fix it and re-run"; code `4` means "the tool
couldn't reach the cluster (or crashed)".

---

## 4. Evidence vocabulary

A small, shared set of words describes how much trust a verdict deserves. The
vocabulary is shared across tools so that evidence from one (e.g. a restore
drill) can be combined with evidence from another (e.g. a failover drill).

| Word | Meaning |
|---|---|
| `proven` | Derived directly from configuration or invariants — no measurement needed. Strongest. |
| `measured` | Observed from telemetry (e.g. a lag sample) without an active drill. |
| `drilled` | Observed from a deliberate fault-injection drill. |
| `estimated` | Inferred from model or partial data; weakest, and must be labeled as such. |

Strengths are ordered `proven > drilled ≈ measured > estimated`. A report never
upgrades a weaker piece of evidence to a stronger word.

---

## 5. Credentials and secrets

Credentials are **never inlined** in a policy, a command line, a log line, or a
report. The tool refuses a policy that embeds a secret and says so.

Accepted forms, in order of preference:

1. **pgpass** files (`PGPASSFILE`).
2. **`${ENV}` references** expanded from the process environment.
3. **Mounted secret files** (e.g. from a secret store or a mounted volume).

Rules:

- DSNs and connection strings are **redacted** in logs and reports. Where a
  value is printed, credentials and tokens are replaced with a redaction marker.
- The tool uses **least-privilege roles**: the monitor role has `pg_monitor`
  only; the drill role owns only its own schema; no superuser anywhere.
- TLS is **verified by default** for Postgres, Patroni, and etcd. Insecure
  modes require an explicit flag.
- The policy `validate` layer treats an inline credential as a validation error
  (exit code `3`), not a warning.

---

## 6. Logging

- **Library:** the standard `log/slog`.
- **Default format:** structured JSON. In non-interactive runs (CI, scripted
  use) JSON is the default so logs parse cleanly.
- **Interactive runs** (a human at a terminal) may use a human-readable text
  handler.
- **Levels** via `--log-level` (`debug` \| `info` \| `warn` \| `error`);
  defaults to `info`.
- Logs go to stderr; the report goes to stdout. Keeping them separate means a
  piped report stays valid JSON.
- Every drill writes an **append-only audit log** of each step with timestamps,
  independent of the level-filtered slog output.

---

## 7. Shared lab

One shared lab lives in `lab/` and is used by **every** tool's integration
tests, so no tool maintains its own throwaway cluster. The lab provides a
real, three-zone topology:

- 3 availability zones
- Patroni × 3 (one per zone)
- etcd × 3 (one per zone)
- PgBouncer × 3 (one per zone)
- Toxiproxy, for injecting known lag/outages to test the tool's own accuracy

`make lab-up` brings the lab up; `make lab-down` tears it down. (These targets
ship with the lab milestone, PLAN.md §18 M0.)

---

## 8. Where these conventions live in code

Shared, tool-agnostic implementations live under `internal/` (PLAN.md §6):

- `internal/config/` — envelope parsing, schema, validation, defaults.
- `internal/report/` — report envelope, renderers, **exit codes**.
- `internal/evidence/` — evidence store and the vocabulary.

Tool-specific code lives under `internal/<tool>/`. A public `pkg/` package
(used by the DBaaS) is introduced in M6 and may only expose types from the
shared packages, never from `internal/`.
