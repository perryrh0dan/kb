# Ingestion Reliability Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Prevent incomplete scans, narrowed selections and failed writes from removing valid indexed content.

**Architecture:** Stream metadata through a callback and gate pruning on successful completion and source membership. Replace one document per transaction.

**Tech Stack:** Go 1.26.4, SQLite, sqlite-vec, httptest.

**Spec:** [Safe incremental ingestion](../specs/2026-12-17-ingestion-reliability-design.md)

## Global Constraints

Preserve IDs, CLI flags and schema. Keep embedding outside transactions. No commits.

## Review Focus

- A missing directory must preserve indexed files.
- A failed second page must preserve unseen pages.
- Cancellation must surface even at end of scan.
- A successful empty scan must still prune matching records.
- A late vector failure must preserve old search results.

---

### Task 1: Scan completion

- [ ] In `internal/ingest/ingest_test.go`, add `TestIncompleteScan` with missing directory, initial and paginated HTTP 503, malformed listing and cancellation cases. Assert `err != nil`, `stats.Pruned == 0` and retained IDs. Check `errors.Is(err, context.Canceled)` for cancellation.
- [ ] Run `go test ./internal/ingest -run TestIncompleteScan` and confirm failures.
- [ ] In `internal/adapters/adapter.go`, `file/file.go` and `confluence/confluence.go` under that package, implement `Scan(context.Context, func(DocumentMeta)) error`. Propagate traversal, read, HTTP and decoding errors. Update adapter tests and ingest stubs. In `internal/ingest/ingest.go` check scan error and context before pruning and cancellation during pruning.
- [ ] Run `go test ./internal/adapters/... ./internal/ingest` expecting PASS.

### Task 2: Pruning scope

- [ ] In `internal/ingest/ingest_test.go`, add `TestPruneSelection`: page `1234` survives syncing `123`; an empty nonrecursive Markdown scan removes a missing root `.md` but preserves `.pdf` and nested `.md` records.
- [ ] Run `go test ./internal/ingest -run TestPruneSelection` expecting excess deletions.
- [ ] Add `Includes(id string) bool` to `Source` and implementations from step 1. Verify literal prefix, then exact page ID or relative depth and normalized extension. Gate deletion in `RunWithProgress`.
- [ ] Run `go test ./internal/ingest` expecting PASS.

### Task 3: Atomic replacement

- [ ] In `internal/ingest/ingest_test.go`, add `TestReplaceRollback` for normal and repair paths. Fail a replacement with a wrong-sized vector. Assert `stats.Errors == 1`, original hash, chunks and search result; verify a valid retry succeeds.
- [ ] Run `go test ./internal/ingest -run TestReplaceRollback` expecting lost old state.
- [ ] In `internal/store/store.go` and `internal/store/sqlite.go`, add `ReplaceDocument(context.Context, adapters.Document, []Chunk) error`. Share SQL helpers for deletion, upsert and insertion under one transaction with deferred rollback. Use it in both write paths in `internal/ingest/ingest.go`.
- [ ] Run `CGO_ENABLED=1 go test ./...`, `go vet ./...` and `git diff --check` expecting exit 0.
