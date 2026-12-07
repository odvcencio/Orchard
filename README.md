# Orchard

**Open-source structural code hosting built for humans and coding agents** — compiled as a single static Go binary with zero Node.js runtime.

Hosted at [orchard.m31labs.dev](https://orchard.m31labs.dev) · MIT Licensed · Self-host in 60 seconds.

---

## Why Orchard?

Git hosts treat code as plain lines of text. Orchard understands **functions, types, methods, and call graphs** natively — while staying 100% compatible with standard `git` and automatic GitHub push mirrors.

- **Entity-Aware Diffs, Merges & Blame**: Parallel edits to different functions in the same file merge with zero line conflicts. Cross-file refactors track move+edit lineage instead of red/green noise.
- **PR Impact Analysis & Duplicate Detection**: Every pull request surfaces downstream callers affected by signature changes, near-duplicate helpers, and interactive 3D call graphs.
- **Semantic Search, AST Grep & Token-Budgeted Context Packing**: Find code by meaning or AST structure, and pack the exact functions and callers needed for reviews or coding agents.
- **36 Built-in MCP Tools & Multi-Agent Relay**: Connect Claude Code, Cursor, or Codex directly via `orchard mcp` and coordinate concurrent agents with live branch leases and a speculative merge queue.
- **`.graftowners` & Post-Quantum Security**: Assign code ownership to individual functions and types, enforce dead-code/lint/signed-commit merge gates, and verify NIST FIPS 204 Hybrid ML-DSA-65 + Ed25519 signatures.
- **Dynamic Custom Language Highlighting**: Drop a `grammar.json`, `grammar.js`, `tree-sitter.json`, or `*.blob` anywhere in a repo and Orchard compiles, highlights, and caches your bespoke language on the first view (206+ built-in languages included).
- **Git-Native + Automatic GitHub Push Mirrors**: Push with standard `git` or `graft`, and mirror automatically out to GitHub on every commit.

---

## Self-Host in 60 Seconds

### Single Binary (Zero Dependencies, SQLite)

```bash
git clone https://github.com/odvcencio/Orchard.git
cd Orchard
go build -o orchard ./cmd/orchard

ORCHARD_JWT_SECRET="$(openssl rand -hex 32)" \
ORCHARD_BASE_URL="http://localhost:3000" \
./orchard serve
```

Open `http://localhost:3000`. SQLite migrations run automatically on startup.

### Docker Compose (PostgreSQL)

```bash
cp .env.example .env
# Set ORCHARD_JWT_SECRET and optional OAuth/Passkey settings in .env
docker compose up -d --build
```

### YAML Config

Copy [`orchard.example.yaml`](orchard.example.yaml) to `orchard.yaml` and run:

```bash
./orchard serve --config orchard.yaml
```

All features are unlocked in **self-hosted mode** by default (`ORCHARD_MODE=self-hosted`) — no pricing pages, no plan/quota UI, no license server, no telemetry, and no per-agent seat tax. (Managed cloud deployments opt into paid plans and hosted copy with `ORCHARD_MODE=hosted` / `ORCHARD_HOSTED_MODE=true`.)

---

## Use Orchard with Standard Git (and Mirror to GitHub)

Every repository speaks **both** standard Git Smart HTTP/SSH and the Graft protocol:

```bash
# Push any existing Git repo straight to Orchard
git remote add orchard https://orchard.m31labs.dev/git/you/your-repo.git
git push orchard --all
git push orchard --tags
```

Want Orchard as your primary forge while keeping GitHub in sync? Add a **Push Mirror** in **Repository Settings → Push Mirrors** and every commit, merge, and tag pushed to Orchard mirrors automatically to GitHub.

---

## Connect Coding Agents (MCP)

Orchard ships with **36 built-in MCP tools** (`orchard_semantic_search`, `orchard_context_pack`, `orchard_call_graph`, `orchard_impact_analysis`, `orchard_grep`, `orchard_entity_edit`, `orchard_pr_intelligence`, `orchard_coord_status`, and full PR/issue/commit tools):

```json
{
  "mcpServers": {
    "orchard": {
      "command": "orchard",
      "args": ["mcp"],
      "env": {
        "ORCHARD_URL": "https://orchard.m31labs.dev",
        "ORCHARD_TOKEN": "your-scoped-agent-token"
      }
    }
  }
}
```

---

## Architecture & Stack

One static Go binary (`orchard`) serves every surface on port `3000` (with optional SSH on `ORCHARD_SSH_PORT`):

| Surface | Path | Role |
|---------|------|------|
| Web UI | `/`, `/explore`, `/search`, `/pricing`, `/docs/*`, `/{owner}/{repo}/*` | In-process GoSX SSR + interactive 3D call graphs (zero Node.js) |
| REST API | `/api/v1/*` | Auth, OAuth/OIDC, Passkeys, repos, semantic search, PR intelligence, mirrors, grammars |
| Git Smart HTTP | `/git/{owner}/{repo}/*` | Standard Git clone, fetch, and push interoperability |
| Graft Protocol | `/graft/{owner}/{repo}/*` | Entity-native sync, coordination feeds, and structural indexes |
| MCP Server | `orchard mcp` | Stdio MCP server exposing 36 structural code intelligence and forge tools |

Built on:
- [**Graft v0.13.1**](https://github.com/odvcencio/graft) — entity-native object model, structural merge, coordination feeds, and ML-DSA-65 PQC signing
- [**gotreesitter**](https://github.com/odvcencio/gotreesitter) — 206+ pure-Go parsers and dynamic in-repo grammar compilation (`grammargen`)
- [**Canopy v0.19.0**](https://github.com/odvcencio/canopy) — structural indexing, cross-file call graphs, hybrid semantic search, and context packing
- [**GoSX v0.62.0**](https://m31labs.dev/gosx) — typed pure-Go SSR web framework and 3D graph rendering

---

## Development & Verification

- **Requirements**: Go 1.26+ (zero Node.js / npm required)
- **Contributor workflow**: see [CONTRIBUTING.md](CONTRIBUTING.md)
- **Vet & `.gsx` check**: `make check`
- **Full test suite**: `TMPDIR=/tmp go test -race ./...`
- **Static binary build**: `CGO_ENABLED=0 go build ./cmd/orchard`
- **Vulnerability scan**: `govulncheck ./...`

## License

MIT
