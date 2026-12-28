# Failover runbook (simple version)

Goal: if the main database or server dies, get the wallet back safely within
**30 minutes**, losing at most **5 minutes** of data (PRD N-7 / N-8).

Money never depends on guessing. A payment in an unknown state stays
`AWAITING_CONFIRMATION` until a worker or reconciliation resolves it. Never
edit the ledger by hand.

## What you need before an incident

1. **A standby Postgres** with streaming replication from the primary.
   - Primary: `wal_level = replica`, `max_wal_senders >= 1`, a replication
     role, and `pg_hba.conf` allowing the standby.
   - Standby: `pg_basebackup -h <primary> -U replicator -D /var/lib/postgresql/data -Fp -Xs -P -R`
     (the `-R` writes `standby.signal` and `primary_conninfo`).
   - Check lag often: `SELECT client_addr, state, sent_lsn, replay_lsn,
     pg_wal_lsn_diff(sent_lsn, replay_lsn) AS lag_bytes FROM pg_stat_replication;`
2. **WAL archiving** (point-in-time recovery):
   - Set `archive_mode = on` and an `archive_command` that copies WAL files to
     off-host storage (for example `wal-g`, `pgBackRest`, or object storage).
   - Test a restore monthly; an archive you have never restored is not a backup.
3. **A recent logical backup** (`pg_dump`) as a second safety net. See
   [`BACKUP_AND_RESTORE.md`](./BACKUP_AND_RESTORE.md).
4. **A way to move traffic** to a new server: DNS TTL kept low (60s or less)
   or a load balancer / proxy in front of the API.
5. **Secrets and config** available outside the dead host (env vars injected
   from your secrets manager; no secrets only on one machine).

## When to fail over

Fail over when the primary is gone or unhealthy and will not be back quickly:

- database host unreachable, or disk full / corrupt;
- API `/readyz` returns 503 and the database cannot be recovered in minutes;
- data centre / provider outage.

If only the API process died, restart it. Do not fail over the database for a
single crashed API process.

## Failover steps (target: under 30 minutes)

1. **Announce** in the incident channel and assign one person to run the steps.
   Freeze admin actions except the emergency ones.
2. **Stop writers.** Stop the API on the old host (if reachable) so it cannot
   write to both databases. Also stop background workers.
3. **Promote the standby**:
   ```sql
   -- run as superuser on the standby
   SELECT pg_promote(wait => true);
   ```
   Or, if the standby is gone too, restore the latest base backup and replay
   archived WAL to the latest safe point.
4. **Verify the new primary**:
   ```sql
   SELECT pg_is_in_recovery();          -- must be false
   SELECT count(*) FROM ledger_entries; -- compare with last known / backup
   ```
   Check the ledger invariant checker output after startup.
5. **Point the API at the new primary** (`DATABASE_URL`) and start **one**
   instance first. Migrations are checksum-checked and locked; if it starts
   cleanly, start the rest.
6. **Check health**:
   - `GET /readyz` returns 200 and outbox lag is falling.
   - `GET /metrics` shows requests arriving and no rising 5xx rate.
   - Payment workers are running (inquiry and settlement logs).
7. **Reconcile the gap.** Compare the last processed PSP events and run
   `POST /v1/admin/recon/run` for the affected business dates (up to 31 days
   per call). Resolve exceptions through the admin API; write a reason for
   every admin action (it is added to the audit log).
8. **Unfreeze** normal traffic and monitor for 30 minutes.

## After the incident

- Write a short note: what failed, when, data lost (if any), payments affected.
- Check the audit log chain (`POST /v1/admin/audit/verify`).
- Rebuild the failed standby before the next change window.

## Monthly game day (30–60 minutes)

Do this on a scheduled day with someone watching. Use a non-production copy or
an isolated network.

1. [ ] Take a fresh backup and confirm its checksum.
2. [ ] Simulate losing the primary (stop the container / instance).
3. [ ] Promote the standby and start the API against it.
4. [ ] Time the whole thing. Record actual RPO and RTO.
5. [ ] Run `/readyz`, a test transfer, a test top-up (fake PSP), and one
       reconciliation date.
6. [ ] Verify audit chain and ledger invariant checker are clean.
7. [ ] Note anything unclear in this runbook and update it the same week.

## Known gaps

- The actual streaming replica and WAL archive live in deployment
  infrastructure, not in this repository. This runbook is the procedure; the
  monthly game day is an ongoing operations task.
