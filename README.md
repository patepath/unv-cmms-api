# Building deletion

Deleting a building marks `buildings.deleted_at` instead of removing the row.
Normal building queries and asset building lists exclude it, and it cannot be
selected for new associations. Existing asset-building links remain in the
database, including when an asset is edited. Back up the database and deploy
the API first: startup AutoMigrate adds the nullable column and its index.
Deletion uses `DELETE /api/v1/building/id/:id`; restoring a building requires
an administrative database operation.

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
