# Safe incremental ingestion

An incomplete listing is not evidence of deletion. Only prune after a successful scan, within the selected files or Confluence pages. A failed update must leave the previous document searchable and eligible for retry. Preserve existing IDs, CLI flags and database schema.

## Approaches

Use the per-document transaction proposed in the review. A transaction across an entire sync would hold SQLite writes open during remote calls. Keep already completed updates on partial scans, but skip pruning and return the scan error. Stream metadata through a synchronous callback so scan completion has one explicit error result; collecting all metadata first would increase memory use.

Treat the existing prefix query as a candidate lookup. The adapter checks exact scope before deletion, including extension and recursion filters or exact page ID. A successful empty listing still prunes eligible records. Both repair and normal ingestion write metadata, chunks and vectors together after embedding. Source registration and CLI exit policy are separate work.
