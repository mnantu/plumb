# plumb

PostgreSQL tools for checking resilience and verifying restores. The first planned tool, `pg-resilience`, checks whether a cluster can meet its data-loss and write-recovery targets under a specified failure. See the [toolbox plan](PLAN.md) and [plan review](docs/plan-review.md).

## Local development sandbox

The `plumb-local` Docker Sandbox runs OpenCode with the host's Ollama model `qwen3.8:27b`. It mounts this checkout read-write, so OpenCode edits appear in your working tree. The Go development kit supplies Go 1.27.4. Run Compose workloads against the sandbox's own Docker daemon.

Install Docker Sandboxes and start Docker Desktop's Linux engine for the kit build. With the model available in Ollama on port 11434, run this from the checkout to start or rejoin OpenCode.

```powershell
sbx env run .
```

For a fresh setup you can preview the workspace mount and create the sandbox before opening OpenCode.

```powershell
sbx env plan .
sbx env create .
```

These commands check the toolchain, open a shell, and stop the sandbox when finished.

```powershell
sbx env exec . -- go version
sbx env exec . -- docker compose version
sbx env exec -it . -- bash
sbx stop plumb-local
```

The environment definition is in [sbxenv.yaml](sbxenv.yaml). The three-zone Patroni lab is the next M0 deliverable.
