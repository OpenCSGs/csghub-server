# UTC timestamps and PostgreSQL upgrades

The server stores absolute instants in PostgreSQL as UTC values in
`timestamp without time zone` columns. Server sessions use UTC. New table
definitions and defaults must follow the same convention. Keep calendar dates
and local schedules distinct from absolute instants.

Migration `20261215083528` converts eligible `timestamptz` columns and
records their original definitions for rollback. Existing zone-less timestamps
are assumed to be UTC. Check that assumption against known historical events
before upgrading. The migration skips partition keys and externally managed
schemas such as River and OpenFGA.

## Upgrade and recovery

Back up the database and schedule a maintenance window. Stop older migration
runners and run one migration job with the new binary and the same database
and Redis configuration as the server. Check the migration marker first.

```sql
SELECT name, group_id FROM bun_migrations WHERE name = '20261215083528';
```

- If the marker is absent, run `starhub migration migrate` to apply pending
  migrations in order. A retry resumes committed work.
- If the marker exists but the conversion is incomplete, run
  `starhub migration resume_utc_timestamps`. This repairs the conversion
  without changing Bun history. Run regular migrations for other pending
  versions. Keep the marker and journal intact.
- On a lock timeout, clear the contention and retry during low traffic.
  If a dependent view is missing from both the catalog and the saved views,
  restore its definition from a verified backup before retrying.

Before starting replicas, verify expected views and grants and check that
both queries return zero.

```sql
SELECT count(*) FROM utc_timestamp_column_conversions WHERE state = 'pending';
SELECT count(*) FROM utc_timestamp_saved_views;
```
