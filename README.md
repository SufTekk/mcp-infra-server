# mcp-infra-server

A small, **governed MCP server in Go** that gives an AI assistant (Claude Desktop) **safe, read-only access** to real infrastructure: a live web app's health endpoint, GitHub Actions pipeline history, and AWS ECS.

It's a miniature version of an **AI / MCP gateway**: the AI does the reasoning, and the server decides exactly what it's allowed to see, logs everything it does, and can't change anything.

![Claude using two tools together](screenshots/mcp-04-ecs-tool-empty.png)

---

## What is MCP?

The **Model Context Protocol** is a standard way to give an AI assistant tools.

- **Claude is the brain:** it decides *what* to do.
- **This server is the hands:** it does the actual work, but only with the tools I've written and the permissions I've given it.

Claude reads each tool's **name and description** and decides by itself which tool to call, and when.

## Architecture

```
You ──► Claude Desktop (MCP client)
            │  starts the server as a child process
            │  JSON-RPC over stdin/stdout (no network port)
            ▼
        mcp-infra-server (Go)
            │  allowlist ──► only enabled tools are registered
            │  audited() ──► every call written to audit.jsonl
            ├─► get_service_health ──► https://tm.labs.sufyaanmoalim.co.uk/health
            ├─► get_recent_deploys ──► GitHub Actions API (SufTekk/ecs-project)
            └─► list_ecs_services ──► AWS ECS (assumed read-only IAM role)
```

## Tools

| Tool | What it does | Guardrails |
|---|---|---|
| `get_service_health` | Calls the app's `/health`; returns status code, latency, healthy true/false | URL fixed in code; 5s timeout |
| `get_recent_deploys` | Lists recent CI/CD runs: workflow, result, trigger, commit SHA, time | Repo fixed in code; `limit` clamped to 1–10 |
| `list_ecs_services` | Lists ECS clusters and services with desired/running/pending counts | Read-only IAM role; ARNs stripped to names |

## Security design

**1. Read-only, least-privilege AWS access, with no stored keys.**
The ECS tool uses a dedicated IAM role, `mcp-readonly`, that allows only four actions: `ecs:ListClusters`, `ecs:DescribeClusters`, `ecs:ListServices` and `ecs:DescribeServices`. The server **assumes** it with **temporary credentials** through an AWS profile (`role_arn` + `source_profile`), so no new access keys exist. The role trusts **only my IAM user**, not the whole account.

AI can be tricked through **prompt injection**, so I don't rely on the AI behaving. If it were fooled into trying something destructive, AWS would refuse:

![Read-only proof](screenshots/mcp-03-readonly-proof.png)

**2. Fixed targets: the AI can't choose where requests go.**
URLs and the GitHub repo are constants in code. Tools take no URL input, which blocks attacks like pointing the server at internal addresses (e.g. the cloud metadata service at `169.254.169.254`).

**3. Deny by default.**
Tools are only registered if they're listed in `MCP_ALLOWED_TOOLS`. If the variable is missing or wrong, **no tools are exposed**. A configuration mistake fails *closed* (safe), not *open*. Tools can be switched off with config alone, no code change:

![Allowlist blocking a tool](screenshots/mcp-06-allowlist-blocked.png)

**4. Audit log for every tool call.**
Every call goes through `audited()`, which writes one structured JSON line (tool, input, outcome, duration) to `%USERPROFILE%\.mcp-infra-server\audit.jsonl` and to stderr, ready to ship to Loki/Grafana.

```json
{"time":"2026-12-16T18:25:11Z","level":"INFO","msg":"tool_call","tool":"get_recent_deploys","input":{"limit":10},"outcome":"ok","duration_ms":682}
```

> **A real finding from the log:** I asked Claude for my *last 3* deploys, but the log showed it requested **10** and filtered them itself. The answer looked right, but the AI pulled more data than needed. You only see what the AI *actually* did by logging inputs. With sensitive data, I'd enforce tighter limits server-side.

**5. Minimal data to the model.**
ARNs are stripped to resource names, so the AWS account ID is never sent to the AI.

**6. No network exposure.**
The server talks over stdin/stdout, so there's no open port and only the app that launched it can talk to it. A remote MCP server over HTTP would need authentication and TLS, which is what a central gateway provides.

**7. Graceful failures.**
Tools return a clear error field instead of crashing (e.g. `site unreachable: no such host`), so Claude can explain what's wrong. Logs go to stderr because stdout is reserved for MCP messages.

## Code layout

| File | Purpose |
|---|---|
| `main.go` | Loads AWS config, registers allowed tools, starts the stdio server |
| `tools.go` | The three tools |
| `governance.go` | Allowlist, audit logger, `audited()` wrapper |

## Run it

**Requirements:** Go, Claude Desktop, AWS CLI with a `default` profile.

```powershell
go build -o mcp-infra-server.exe .
```

Add an AWS profile that assumes the read-only role (`~/.aws/config`):

```ini
[profile mcp-readonly]
role_arn = arn:aws:iam::<account-id>:role/mcp-readonly
source_profile = default
region = eu-north-1
```

Claude Desktop → Settings → Developer → Edit Config:

```json
{
  "mcpServers": {
    "infra": {
      "command": "C:\\path\\to\\mcp-infra-server.exe",
      "env": {
        "MCP_ALLOWED_TOOLS": "get_service_health,get_recent_deploys,list_ecs_services"
      }
    }
  }
}
```

Restart Claude Desktop and ask: *"Is my site up, and what were my last deploys?"*

The `mcp-readonly` role is defined in Terraform in [ecs-project](https://github.com/SufTekk/ecs-project/tree/main/terraform/bootstrap).

## What I'd add next

- **Remote MCP over HTTP** behind a gateway with authentication (OIDC/OAuth), TLS and per-team allowlists
- **OpenTelemetry traces** for each tool call, exported to Grafana
- **Rate limiting** per tool
- **Server-side data limits** for any tool that could return sensitive data
