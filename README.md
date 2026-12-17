# kb — Private Knowledge Base CLI & MCP Server

`kb` indexes local documents and Confluence into SQLite. CLI and MCP use the same hybrid keyword and vector retrieval service. No GPU or database server is required. Embedding and optional Vision/reranking calls use your configured providers.

## Features

- Ingest Markdown, plain text, and PDF files; opt in to DOCX, PPTX and XLSX text with `--ext`
- Ingest pages from Confluence Cloud (API token) or Confluence Data Center (PAT)
- SQLite FTS5 BM25 and cosine search with reciprocal rank fusion; offline keyword mode
- Incremental sync with hash-based change detection and pruning of deleted documents
- Local MCP stdio server with document, section and page citations
- [Operation, migration, evaluation and resource limits](docs/local-kb.md)

## Installation

### Prerequisites

- Go 1.26.4+, CGO, C compiler and SQLite headers (`libsqlite3-dev` on Debian)
- An OpenAI API key

### Build from source

```bash
git clone https://github.com/user/kb
cd kb
CGO_ENABLED=1 go build -tags sqlite_fts5 -o kb .
# Optionally move to PATH
mv kb /usr/local/bin/kb
```

## Quick Start

### 1. Initialize configuration

```bash
kb config init
```

This creates `~/.kb/config.yaml` with default settings. Edit it to add your OpenAI API key and any sources.

### Benchmark search

Measure first-query and warm retrieval latency. The benchmark disables remote reranking:

```bash
kb benchmark "Self Service Prozess" --iterations 20 --limit 10
```


### 2. Ingest local files

```bash
kb ingest file ./docs/ --recursive
```

Ingests all `.md`, `.txt`, and `.pdf` files recursively. Subsequent runs only process changed or new files.

### 3. Search the knowledge base

```bash
kb search "query"
```

Returns the top matching document chunks with source, score, and content preview.

### 4. Check status

```bash
kb status
```

Shows all registered sources, document counts, and database statistics.

## OpenCode MCP Integration

To use `kb` as an MCP server with OpenCode, add the following to your `opencode.json`:

```json
{
  "mcp": {
    "kb": {
      "type": "local",
      "command": ["/path/to/kb", "serve"]
    }
  }
}
```

Replace `/path/to/kb` with the absolute path to the `kb` binary. The server exposes five tools:

| Tool | Description |
|---|---|
| `search_knowledge_base` | Hybrid search with an excerpt token budget |
| `list_sources` | List all registered ingest sources |
| `get_document` | Read by ID; pass `next_chunk` as `start_chunk` to continue |
| `get_section` | Read a section from a hit's document ID and chunk index |
| `list_documents` | Browse by source with limit and offset |

## Environment Variables

| Variable | Description | Default |
|---|---|---|
| `KB_OPENAI_API_KEY` | OpenAI API key for generating embeddings | — |
| `KB_DB_PATH` | Path to the SQLite database file | `~/.kb/kb.db` |
| `KB_CONFIG_PATH` | YAML config location | `~/.kb/config.yaml` |
| `KB_CONFLUENCE_API_TOKEN` | Confluence Cloud API token (set username separately) | — |
| `KB_CONFLUENCE_PAT` | Confluence Data Center personal access token | — |
| `KB_OAUTH_OPENAI_ENDPOINT` | oauth_openai gateway URL | — |
| `KB_OAUTH_OPENAI_TOKEN_URL` | OAuth2 token endpoint URL | — |
| `KB_OAUTH_OPENAI_CLIENT_ID` | OAuth2 client ID | — |
| `KB_OAUTH_OPENAI_CLIENT_SECRET` | OAuth2 client secret | — |
| `KB_OAUTH_OPENAI_SCOPE` | OAuth2 scope | — |

Environment variables override values set in the config file.

> See the [OAuth OpenAI Provider](#oauth-openai-provider) section for the full list of `KB_OAUTH_OPENAI_*` variables.

## Confluence Integration

### Confluence Cloud

```bash
# Set credentials
export KB_CONFLUENCE_API_TOKEN="ATATT..."

# Ingest a space
kb ingest confluence --space 1234

# Ingest a single page
kb ingest confluence --space 1234 --page 12345
```

### Confluence Data Center (PAT)

```bash
# Set PAT
export KB_CONFLUENCE_PAT="your-personal-access-token"

# Ingest a space
kb ingest confluence --space ENG
```

Configure `confluence.base_url` and, for Cloud, `confluence.username` in YAML. Use the space ID with `api_version: v2` (default), or the space key with `api_version: v1` for Data Center.

## Search Options

```bash
kb search "kubernetes deployment" --limit 10 --source file --context 1
```

| Flag | Description | Default |
|---|---|---|
| `--limit` | Maximum number of results to return | `10` |
| `--min-score` | Minimum similarity score (0.0–1.0) | `0.0` |
| `--source` | `file`, `confluence`, or a literal ID prefix such as `file:///docs/` or `confluence://ENG/` | — |
| `--mode` | `hybrid`, `keyword` or `vector` | `hybrid` |
| `--context` | Adjacent chunks on each side (0–3) | `0` |
| `--json` | Structured results | false |

## Ingest Options

```bash
kb ingest file ./docs/ --ext .md --force
```

| Flag | Description |
|---|---|
| `--ext` | Only ingest files with this extension (e.g. `.md`) |
| `--recursive` | Include subdirectories |
| `--force` | Force re-index of all documents, even unchanged ones |

## Running Tests

### Unit tests

```bash
CGO_ENABLED=1 go test -tags sqlite_fts5 -race ./...
```

### Integration tests (requires `KB_OPENAI_API_KEY`)

```bash
export KB_OPENAI_API_KEY="sk-..."
CGO_ENABLED=1 go test -tags integration ./...
```

## Configuration File

`kb config init` creates a YAML config at `~/.kb/config.yaml`:

```yaml
db:
  path: ~/.kb/kb.db
workers: 2
embedder:
  provider: openai
  model: text-embedding-3-large
sources: []
```

Sources are automatically registered when you run `kb ingest file` or `kb ingest confluence` and stored in the config for subsequent incremental syncs.

## OAuth OpenAI Provider

The `oauth_openai` provider supports any OpenAI-compatible API endpoint protected by OAuth2 client credentials. It fetches a Bearer token from a configurable `token_url` (any OAuth2-compliant identity provider) and optionally sends an additional `api-key` header. This works with Azure OpenAI gateways, corporate proxies, or any endpoint that follows the client credentials flow.

Configure via `~/.kb/config.yaml` or environment variables:

```yaml
providers:
  oauth_openai:
    endpoint: "https://api.my-gateway.example.com"
    api_key: ""             # KB_OAUTH_OPENAI_API_KEY (optional — sent as api-key header)
    token_url: "https://login.microsoftonline.com/YOUR_TENANT_ID/oauth2/v2.0/token"  # KB_OAUTH_OPENAI_TOKEN_URL
    client_id: ""           # KB_OAUTH_OPENAI_CLIENT_ID
    client_secret: ""       # KB_OAUTH_OPENAI_CLIENT_SECRET
    scope: "api://your-app-id/.default"  # KB_OAUTH_OPENAI_SCOPE
    api_version: "2024-02-15-preview"    # KB_OAUTH_OPENAI_API_VERSION
    routing: "azure"        # "azure" (deployment paths) or "openai" (/v1 paths)  (KB_OAUTH_OPENAI_ROUTING)
    # tls_insecure_skip_verify: false
    # tls_ca_cert_file: ""  # path to PEM CA cert (KB_OAUTH_OPENAI_TLS_CA_CERT_FILE)

embedder:
  provider: oauth_openai
  model: your-deployment-name   # deployment name for azure routing, model name for openai routing
```

The `routing` field controls the API path convention:
- `"azure"` (default): Azure deployment paths (`/openai/deployments/{model}/embeddings?api-version=...`)
- `"openai"`: Standard OpenAI paths (`/v1/embeddings`)

| Env var | Config field |
|---|---|
| `KB_OAUTH_OPENAI_ENDPOINT` | `providers.oauth_openai.endpoint` |
| `KB_OAUTH_OPENAI_API_KEY` | `providers.oauth_openai.api_key` |
| `KB_OAUTH_OPENAI_TOKEN_URL` | `providers.oauth_openai.token_url` |
| `KB_OAUTH_OPENAI_CLIENT_ID` | `providers.oauth_openai.client_id` |
| `KB_OAUTH_OPENAI_CLIENT_SECRET` | `providers.oauth_openai.client_secret` |
| `KB_OAUTH_OPENAI_SCOPE` | `providers.oauth_openai.scope` |
| `KB_OAUTH_OPENAI_API_VERSION` | `providers.oauth_openai.api_version` |
| `KB_OAUTH_OPENAI_ROUTING` | `providers.oauth_openai.routing` |
| `KB_OAUTH_OPENAI_TLS_INSECURE_SKIP_VERIFY` | `providers.oauth_openai.tls_insecure_skip_verify` |
| `KB_OAUTH_OPENAI_TLS_CA_CERT_FILE` | `providers.oauth_openai.tls_ca_cert_file` |

## License

MIT
