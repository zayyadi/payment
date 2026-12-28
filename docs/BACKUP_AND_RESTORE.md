# Backup, restore, and migrations (simple version)

This project does **not** have "down" migrations. If a migration is wrong, we
fix it forward with a new migration. Here is what to do instead.

## Rules

1. **Never edit an old migration file.** The migrator stores a SHA-256 checksum
   for every applied migration. If a file changes after it was applied, the
   server refuses to start (`migration ... was modified after it was applied`).
   To change the schema, add a new numbered file (for example
   `0011_add_something.sql`).
2. **Migrations run one at a time and only once.** A Postgres advisory lock stops
   two servers from migrating at the same time. Each migration runs inside its
   own transaction.
3. **Back up before migrating in production.**

## Take a backup

```bash
# Full logical backup (custom format)
pg_dump --format=custom --file=payments-$(date +%F).dump "$DATABASE_URL"

# Or plain SQL
pg_dump "$DATABASE_URL" > payments-$(date +%F).sql
```

Keep backups off the database host. The ledger is append-only, so backups are
also your audit history.

## Restore a backup

```bash
# 1. Create an empty database (or drop/recreate one).
createdb -h localhost -U payments payments_restore

# 2. Load the backup.
pg_restore --dbname=postgres://payments:payments@localhost:5432/payments_restore \
  --no-owner --clean --if-exists payments-YYYY-MM-DD.dump

# 3. Point DATABASE_URL at the restored database and start the server.
#    Migrations are checked (checksums) and any new ones applied.
```

## Undo a bad migration

You cannot "undo" it. Do this instead:

1. Stop the servers.
2. Restore the backup taken before the migration (fastest, data since then is
   lost), **or** write a new migration `NNNN_fix_<thing>.sql` that repairs the
   schema/data forward (keeps recent data).
3. Start one server to apply the new migration, then the rest.

## What the migrator records

`schema_migrations` has `version`, `applied_at`, and `checksum` (SHA-256 of the
file). Existing rows from before checksums existed are backfilled on the next
start.
