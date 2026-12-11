# How T3 Code stores its state

Date: 2026-12-05. Context: the ws-next map. The user decided `ws` should keep its state in SQLite, as T3 Code does. Read from https://github.com/pingdotgg/t3code at 72d473b6. Paths are relative to `apps/server/src/` unless they start with `packages/`.

## Where it lives

The base directory is `T3CODE_HOME`, or `--base-dir`, defaulting to `~/.t3` (`os-jank.ts:302-308`). The state directory is `<base>/userdata`, set to mode 0700 (`config.ts:148-153,204`). The database is `<stateDir>/statev2.sqlite`. It uses Node's built-in `node:sqlite`, with one writer worker thread and several reader workers (`persistence/Sqlite.ts:111-116`).

## What's in SQLite and what isn't

**In SQLite:**
- An append-only event log, `orchestration_v2_events`, which is the source of truth.
- Projections rebuilt from that log: threads, messages, runs, provider sessions, checkpoints and others.
- Command receipts that make retries safe, and an outbox of pending side effects.
- Full-text search over messages.
- `provider_session_runtime`, which holds each thread's resume cursor.
- Auth sessions and pairing.
- Workflows, PR state, issue tracker links, and other tables.

**Not in SQLite:**
- Settings are in `settings.json`, written atomically and watched for changes. Keybindings and themes are in their own files.
- Per-repo config is `t3.json`, committed to the repo.
- Secrets are one file each in `secrets/`, mode 0700.
- Logs and attachments are in their own directories.
- Caches and worktrees are under the base directory.

## Migrations

Migrations are numbered `001` to `131` and recorded in `effect_sql_migrations`. Each one runs in its own transaction, and the code refuses to run if a migration would be skipped. For the move from v1 to v2, `VACUUM INTO` made a compacted copy that was hard-linked into place. The old `state.sqlite` was left alone so an older build could still roll back (`initializeV2Database.ts`).

## Several writers at once

A long-running server is the main writer, but CLI processes write too (`Sqlite.ts:71`). The pragmas are `busy_timeout=5000`, `foreign_keys=ON`, `journal_mode=WAL`, `synchronous=NORMAL`, `temp_store=MEMORY`, `journal_size_limit=128MB`, and `auto_vacuum=INCREMENTAL` on new databases (`Sqlite.ts:72-89`).

Only the holder of an ownership lock may run migrations. The lock is a `BEGIN EXCLUSIVE` on an empty `server-owner.sqlite`, which the OS releases when the process dies (`serverOwnership.ts:175-195`).

## Practices worth copying

- Turning SQLITE_CORRUPT and SQLITE_NOTADB errors into recovery instructions (`Sqlite.ts:27-51`).
- An offline compact command that refuses to run while the server is up (`persistence/DatabaseMaintenance.ts`).
- Marking the state directory no-copy-on-write.
- Clearing stale `sqlite_stat1` statistics after migrating.

No automatic backup was found; that's inferred from what was read, not confirmed.
