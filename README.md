# Asset round-trip integration test

The optional `TestAssetRoundTripMySQL` test runs create, update and retrieval
for every asset category against MySQL/MariaDB. Set `ASSET_ROUNDTRIP_TEST_DSN`
to a **dedicated, disposable** database named `cmms_asset_roundtrip_test`,
then run `go test -run TestAssetRoundTripMySQL -v`. The test migrates the
database schema and rolls back its test records; never point it at a live
database.

# Work-order and maintenance integration test

`TestWorkflowRoundTripsMySQL` exercises 50 work orders, 50 OM records and 50
PM records, including file uploads, downloads and closure. Set
`CMMS_WORKFLOW_ROUNDTRIP_TEST_DSN` to a **dedicated, disposable** database named
`cmms_workflow_roundtrip_test`, then run
`go test -run TestWorkflowRoundTripsMySQL -v`. This test creates and commits
records in that database and uses a temporary directory for files. Never use
a live database.

# OM and PM form swap

OM now uses the checklist and recurring schedules; PM uses the start/end time
form. The API field is `omChecklist` and the database column is `om_checklist`.
This is a breaking API change: stop old API and web instances, back up the
database, deploy the API and web together, and restart the API before use.
Startup adds the new column and runs a one-time transaction that swaps existing
OM/PM record types and copies `pm_checklist` to `om_checklist`, including
deleted records. The old column remains as a legacy backup and is not updated.
Do not run older application versions against the migrated database.
To test this migration, set `CMMS_MAINTENANCE_MIGRATION_TEST_DSN` to an empty,
dedicated database named `cmms_maintenance_migration_test` and run
`go test -run TestMaintenanceMigrationMySQL -v`. The test creates tables and
commits records; never point it at a live database.

# Building deletion

Deleting a building marks `buildings.deleted_at` instead of removing the row.
Normal building queries and asset building lists exclude it, and it cannot be
selected for new associations. Existing asset-building links remain in the
database, including when an asset is edited. Back up the database and deploy
the API first: startup AutoMigrate adds the nullable column and its index.
Deletion uses `DELETE /api/v1/building/id/:id`; restoring a building requires
an administrative database operation.

# Fire pump specifications

Back up the database and deploy the API first. Startup AutoMigrate adds the
diesel-engine, fire-pump and battery specification columns. Existing values
stored in generic motor, pump or battery fields are not copied to the new
fields; review and enter them for existing fire pumps.

# Jockey pump specifications

The form uses category ID 15 and the existing `spec_pump_id` relationship.
Ensure that category 15 is the jockey pump category in each environment.
Back up the database and deploy the API first; startup AutoMigrate adds the
jockey pump brand, model, power and unit columns. Existing free-text
`jockey_pump_specs` values are retained and shown for review, not converted
automatically. Jockey details embedded in other pump records are not moved.

# Aeration pump specifications

Back up the database and deploy the API first. Startup AutoMigrate adds the
blower and air-flow capacity columns. Existing values stored in generic pump
or flow-rate fields are not copied into them; review and enter them for
existing aeration pumps.

# Submersible pump specifications

Back up the database and deploy the API first. Startup AutoMigrate adds the
location-point and power-rating unit columns. Previous single flow-rate
values are not converted into minimum and maximum values; review and enter
the range and power unit for existing submersible pumps.

# Engine-driven pump specifications

The engine-driven pump form uses the existing `SpecPump` rating, flow range
and battery fields. It retains and displays legacy single flow-rate and
free-text battery values for review; they are not automatically converted.
On save, `power_unit` is synchronized with `power_rating_unit` for older clients.

# Electric pump specifications

The electric pump form uses the existing `SpecPump` rating and flow-range
fields. Legacy single flow-rate values are retained and shown for review,
not automatically converted to a range. Existing `motor_rpm` values are
retained even though the field is no longer displayed. On save, `power_unit`
is synchronized with `power_rating_unit` for older clients.

# Sprinkler pump specifications

Back up the database and deploy the API first. Startup AutoMigrate adds the
nullable `type` column; the old `power_unit` and `flow_rate` remain available.
When editing an existing sprinkler, the form reads its legacy power unit and,
when possible, its integer flow range. Saving stores the new fields without
removing the legacy values. Unrecognized ranges are shown for manual review;
existing records are not automatically backfilled.

# Paddle-wheel specifications

Back up the database and deploy the API first. Startup AutoMigrate adds the
separate paddle-wheel specification fields without removing the old fields.
The asset form reads recognized legacy RPM, voltage and phase values and
saves them to the new fields when the asset is saved. Unrecognized legacy
values are shown for review and retained alongside the new fields.

# Authentication and administrator audit logs

The API writes newline-delimited JSON to `log/authentication-YYYY-MM.log`
and `log/admin-audit-YYYY-MM.log`, relative to its working directory. Set
`CMMS_LOG_DIR` to use another directory. Store it on a persistent volume,
restrict access to the service account, and back it up. On Unix the directory
must be private (mode 0700) and log files mode 0600; on Windows configure
equivalent directory ACLs. The API refuses to start if the directory cannot be
locked or has unsafe Unix permissions. Run only one API process per log
directory; use a separate persistent directory per instance.

Authentication logs include login attempts (including rate-limited attempts),
logout, session checks and denied authorization. Administrator audit logs
include POST, PUT, PATCH and DELETE requests made with a valid active
Administrator session, including failures. Entries contain the time, actor
when verified, method, route, path, HTTP status and client IP. They do not
include passwords, tokens, request bodies or query strings. The HTTP status
does not describe individual results in a partially successful upload.

Some API operations do not require authentication. Requests without a valid
session cannot be attributed to an Administrator and are not included in the
administrator audit log. A database error during session lookup blocks a
mutation bearing a session token rather than executing it without attribution.
Configure trusted proxies correctly for reliable client IP addresses.

At the end of each month in Asia/Bangkok, the API archives its preceding
month's log files to `log/cmms-YYYY-MM.zip`, verifies the ZIP and only then
deletes those original files. ZIP files are retained indefinitely. Other files
are not deleted. The check runs every minute and on startup, so missed months
are processed after a restart. If archiving or verification fails, the
originals remain and the API logs an error and retries. Existing archives are
never overwritten; mismatched source files require operator investigation.

If logging fails after a request has completed, the API emits a `CRITICAL`
error to its normal server log; the completed operation cannot be rolled
back. Monitor these errors and available disk space to avoid audit gaps.
