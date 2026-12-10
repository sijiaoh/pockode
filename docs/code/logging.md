# Logging

A server logs through `log/slog` to `<dataDir>/server.log`, or to the path
`-log-file` names; in dev mode it logs to stdout and none of this applies.
`logger.Init` sets the handler up and returns the file (`logger.File`), which
rotates itself.

```
// server/logger/logger.go — Init
// server/logger/file.go   — File
```

## Rotation

Once a write would take the file past **10 MB**, the file is first renamed to a
backup beside it and a fresh one is opened at the same path, so the configured
path always names the current log. Backups are named
`server-<UTC timestamp>.log` (`server-20261210T141503.042.log`); for a
`-log-file` path the base name and extension are that file's own. The
timestamp is UTC and fixed-width, so sorting the names sorts them in the order
they were rotated, across DST changes, and its milliseconds keep two rotations
in one second apart.

At most **5** backups are kept; each rotation deletes the oldest beyond that.
Only names that parse as this timestamp are counted, so a `server-old.log`
someone left there is never touched. There is no compression and no age limit:
the log stays plain text that `tail` and `grep` read, and its size is bounded
by count alone — about 60 MB, for as long as renames succeed.

It is our own writer rather than a library such as lumberjack because of the
two rules below, which lumberjack does not offer: rotation that waits for the
lock, and a failed rename that loses nothing (lumberjack fails the write).

### A failed rotation keeps writing

The file is closed before it is renamed, since Windows refuses to rename an
open file — and may still refuse if another process has it open. Whatever the
rename does, the path is reopened for the write that triggered it, so a failed
rotation costs no line: the log just grows past its limit for a while. The
rename is tried once, not with `filestore.Rename`'s patient retries, because
every `slog` caller waits on the file meanwhile; the next try is one minute
later (`rotateRetryInterval`), not on every line.

The failure is reported on stderr *and* in the log itself, because a cluster's
nodes run with stderr discarded. The log line is written from a goroutine of
its own: the failure is found inside a write that slog's handler makes while
holding its own lock, so logging through that handler there and then would wait
on that lock forever. It cannot loop, since the failed rotation is not retried
until the minute is up. If even the reopen fails, the line goes to stderr and
the open is tried again on the next write.

## Only the lock holder rotates

`logger.Init` runs before the server takes the data-directory lock
(`datadir.Lock`; see
[data-model.md](../projects/data-model.md#atomic-persistence)), so that a
second server refused the directory can still say why — in the same
`server.log`. The file therefore appends only until `main` calls
`StartRotating`, right after the lock is taken. A refused server never rotates:
it shares the file with the running one, and two processes renaming it would
pull it out from under each other. Its lines land in plain `server.log`, where
a reader looking for why the server would not start will look.
`StartRotating` re-reads the size, since a refused server may have appended
after this one opened the file.

A cluster node is a server started through the same `main`, so it rotates its
own log. **The cluster process's own `server.log` does not rotate**: `cluster.Run`
takes no data-directory lock, so under this rule it has nothing that entitles it
to. If it ever needs to, it needs a lock of its own first.

## Where a reason is

Anything the docs send a reader to `server.log` for is a recent line, which is
in `server.log` itself. Older lines are in the `server-*.log` backups beside it,
newest name last. What never reaches the log at all — a flag the program does
not know, printed before logging is set up — is on the process's stderr; see
[self-restart.md](self-restart.md#when-the-last-step-fails).
