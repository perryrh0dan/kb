# Local KB on Linux

## Docker

Use a local SSD for the Docker data volume. The Compose service defaults to two ingestion workers, a four-CPU quota, a 4 GiB container limit and a 2 GiB Go memory target. Native SQLite and MuPDF allocations are outside the Go target. It is a CLI, not a background daemon.

```sh
export KB_DOCUMENTS="$HOME/Documents"
docker compose build
docker compose run --rm kb config init
docker compose run --rm kb ingest file /documents --recursive
docker compose run --rm kb doctor
docker compose run --rm kb search 'Self Service Prozess' --context 1
docker compose run --rm kb ingest
```

Export `KB_OPENAI_API_KEY` before ingestion, or configure an alternate provider. `/documents` must be readable by container UID 10001. `/config` and `/data` are separate persistent named volumes. To edit YAML locally, replace `kb-config:/config` with a writable directory mount; mount the directory because updates use atomic rename. If overriding `KB_UID` and `KB_GID`, ensure both writable volumes belong to that user. Pass other provider environment variables explicitly with `-e` or configure the YAML. For MCP, run `docker compose -f /absolute/path/compose.yaml run --rm -T kb serve` from your client. Use the same mounts on every run to preserve file IDs.

For a native build, follow the [README](../README.md). The recommended `sqlite_fts5` build uses BM25; an untagged build uses FTS4 with a compatibility ranker. An FTS5 binary upgrades an FTS4 index, not vice versa.

## Updating an existing database

1. Stop writers and use SQLite's backup command to make a consistent backup. Keep the old binary and configuration. Use the same SQLite build for all clients.
2. The first open migrates the schema and populates full-text search transactionally. Allow extra disk space and time. Old indexes have no model identity. **Only if the old provider and model are known**, confirm them once, for example `KB_LEGACY_MODEL=openai:text-embedding-3-large kb doctor`. In Compose use `docker compose run --rm -e KB_LEGACY_MODEL=openai:text-embedding-3-large kb doctor`. If uncertain, build a separate index.
3. Run `kb ingest`. New chunking and metadata require a first reprocessing pass, which can incur provider charges. Subsequent syncs skip unchanged hashes and reuse unchanged embedding inputs within each document. `--force` bypasses both optimizations. `kb doctor` checks SQLite integrity, orphan documents and index counts; it does not validate search relevance.
4. For a different embedding model or dimension, set a new `db.path` or `KB_DB_PATH` and ingest all registered sources. Verify the new index before switching clients. Never mix vectors from different models. Restore the backup with its original binary if rolling back.

## Configuration and limits

`kb config init` generates a complete example. This excerpt shows optional settings:

```yaml
workers: 2
db:
  path: ~/.kb/kb.db
  binary_candidates: false
embedder:
  provider: openai
  model: text-embedding-3-large
  # dimensions: 1024
chunker:
  chunk_size: 512
  chunk_overlap: 50
vision:
  enabled: false
  provider: openai
  model: gpt-4o
  dpi: 150
# rerank:
#   url: https://your-endpoint.example/v2/rerank
#   model: your-multilingual-reranker
```

- Default vectors have 3072 dimensions. Only set `dimensions` for an endpoint supporting that request field. The model identifier includes the provider and deployment name; use a new DB if the model backing a deployment changes.
- Local CL100K tokenization requires no network. The body budget is 8–2048 tokens with less overlap than the chunk size. Up to 128 extra context tokens plus separators accompany each embedding. Markdown and Confluence chunks inherit headings; code and tables remain text, with long sections split at preferred boundaries. PDF pages remain separate. Use `--ext md,txt,pdf,docx,pptx,xlsx` to include Office files. Office extraction reads text runs and spreadsheet cached values, not chart semantics, formulas or exact visual layout.
- Vision is opt-in and sends selected page images to the provider. For qualifying images it describes visuals, or requests transcription when the text layer is empty. This is not guaranteed OCR for every scan. Extraction errors preserve the previous document. Limits include 4 MiB of extracted text, 4096 chunks per document, 10000 PDF pages, 16 megapixels per rendered page and 64 MiB of selected Office XML. Split oversized files. Files are hashed with streaming reads; parsing still materializes one document per worker. PDF rendering is serialized.
- Each successful document is a restart checkpoint. Rerun `kb ingest` to rescan configured sources; completed unchanged documents are skipped. A temporary SQLite table tracks unseen IDs. Pruning requires complete enumeration and applies only inside the current selection. Partial document failures yield nonzero exit status and the source remains registered. A failed initial listing requires repeating the explicit command. Run only one sync process at a time. Source selections are stored in YAML; remove obsolete entries there.
- `kb search --mode keyword` does not use remote inference. Hybrid retrieval uses the two best-ranked candidate lists, weighted title/heading BM25 in FTS5 and reciprocal rank fusion with constant 60. The `rank_score` is not cosine similarity. A positive `--min-score` restricts results to matching vector candidates and disables lexical-only fallback. Without that constraint an unavailable embedding provider switches hybrid requests to keyword search, reported as `degraded`. The query cache is process-local, primarily benefiting MCP.
- Optional reranking sends query and candidate texts to a Cohere-compatible URL using `KB_RERANK_API_KEY` if set. Invalid responses or timeouts fall back to fused order. `--json` reports whether reranking was used. MCP search returns the same envelope, with `max_tokens` controlling excerpts (default 4096, excluding metadata). `list_documents` supports `offset` and `limit` (default 50). `get_document` returns eight chunks at a time. `get_section` returns up to twelve consecutive chunks within the current section/page.

## Measure quality and latency

Collect representative questions and expected document IDs from `kb search --json` or `list_documents`. Save them in a local YAML file:

```yaml
queries:
  - query: Wie bekomme ich Zugriff?
    expected: ["file:///documents/access.md"]
  - query: ERR_AUTH_401
    expected: ["confluence://ENG/12345"]
```

```sh
kb evaluate --dataset queries.yaml --mode keyword
kb evaluate --dataset queries.yaml --mode vector
kb evaluate --dataset queries.yaml --mode hybrid
kb benchmark 'Self Service Prozess' --iterations 50
```

Evaluation averages Recall@5, Recall@10, MRR@10 and binary nDCG@10. Repeated hits on one document earn credit only once. Benchmark reports first-query latency separately from warm P50/P95 and disables remote reranking. Compare runs on the same corpus, machine and power profile.

`db.binary_candidates: true` adds an experimental one-bit-per-dimension index. It shortlists by Hamming distance before exact cosine rescoring. Dimensions must be divisible by eight. This is still a scan, not HNSW. Enabling it backfills vectors; disabling it restores exact retrieval and keeps the derived index synchronized. Check recall as well as latency before relying on it. A literal ID prefix (`--source confluence://ENG/` or `--source file:///documents/team/`) uses exact scoring within that range instead. Include the trailing slash to avoid also selecting sibling names that start with the same characters.

The optional synthetic benchmarks below use identical 1024-dimensional vectors and several GB of temporary storage. They isolate scan cost, not representative ranking accuracy or end-to-end latency. On the development host, three exact top-50 scans averaged 222 ms at 100k, 4.47 s at 500k and 2.06 s at 1M; five binary top-400 scans averaged 1.67 s at 1M **excluding rescoring**. The non-monotonic results show substantial environmental noise. Neither path demonstrated sub-300 ms million-scale retrieval.

```sh
go test -tags sqlite_fts5 ./internal/store -run '^$' -bench '^BenchmarkVectorScale$' -benchtime=3x -timeout=15m
go test -tags sqlite_fts5 ./internal/store -run '^$' -bench '^BenchmarkBinaryScale$' -benchtime=5x -timeout=10m
```
