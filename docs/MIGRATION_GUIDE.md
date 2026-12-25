# Migration guide

## From ThothMemory UltraLite

Lite never opens UltraLite's data directory on its own: it uses `~/.local/share/thoth-lite` (Linux),
`~/Library/Application Support/ThothMemory-Lite` (macOS) or `%LOCALAPPDATA%\ThothMemory-Lite` (Windows),
overridable with `--data DIR` or `THOTH_LITE_HOME`. It ignores UltraLite's `THOTH_HOME`. Both products can
stay installed side by side.

To copy your UltraLite memory:

```bash
thoth-lite import-ultralite                 # from UltraLite's default directory (or THOTH_HOME)
thoth-lite import-ultralite --from DIR      # from another UltraLite data directory
thoth-lite import-ultralite --file FILE.db  # from an UltraLite backup file
thoth-lite connect all                      # register Lite with your agents (new credentials)
```

What happens:

1. A consistent snapshot of the UltraLite database is taken over a **read-only** connection
   (`VACUUM INTO`, which includes committed data still in the WAL). Nothing is written to the UltraLite
   files; this is tested by hashing the source database, WAL and token policy before and after.
2. The snapshot is integrity- and foreign-key-checked, and every applied migration must be one this build
   knows with an identical checksum. A newer or altered schema is refused.
3. The snapshot becomes the Lite database and Lite's migrations are applied to it.
4. Lite generates its own credentials. UltraLite tokens are never copied.

The command refuses to run if the Lite data directory already contains a database.

Export/import of single projects also works between the two products (portable format version 1; a project that uses 0.2.0's checkpoints, relations or tags is exported as version 2, which UltraLite cannot read; `export PROJECT --format 1` leaves those out). This was
checked manually in both directions against the original UltraLite 0.1.0 binary built from `0ff63ab`
(export from one, import into the other, then search the imported decisions); CI does not run it, because
CI has no UltraLite binary.

## From 0.1.0-dev to 0.1.0

```bash
thoth-lite backup                          # with the old executable; keeps a way back
# replace the thoth-lite executable, then:
thoth-lite doctor                          # upgrades the database and checks it
thoth-lite instructions --dir PROJECT      # protocol v4 (or --scope user, as you installed it)
thoth-lite hooks opencode --dir PROJECT    # only if you use the OpenCode plugin
```

Restart every agent afterwards: a server started by the old executable does not follow the new rules. Client
registrations and Claude Code/Codex hooks need no change.

Schema `004_session_isolation.sql` only adds tables. No existing row changes (tested by hashing every table),
and unfinished sessions from before the upgrade stay resumable; no owner is invented for them. The file can no
longer be opened by 0.1.0-dev; to go back, restore the backup with the old executable.

An agent started in a repository can now only use that repository's project. If one of your agents works across
several on purpose, see `--bind none` in [SESSION_ISOLATION.md](SESSION_ISOLATION.md).

## From 0.1.x to 0.2.0

```bash
thoth-lite backup before-0.2.0.db   # 0.1.x cannot open the memory after the upgrade
# replace the thoth-lite executable, then:
thoth-lite doctor                   # adds schemas 5 to 9 and checks the memory
thoth-lite hooks opencode           # only if you use OpenCode 1, in each project or with --scope user
thoth-lite instructions             # optional, in each project: agent protocol 4 explains leases and relations
```

Restart your agents. No row of the history changes. To go back, install 0.1.2 and restore the backup; what was recorded
after it is lost, unless you exported it with `thoth-lite export PROJECT --format 1`, which 0.1.2 can import.

## Between Lite versions

Upgrading the executable upgrades the database on first open: new migrations are applied in one
transaction, so an interrupted upgrade leaves the previous schema intact. Before upgrading you can take a
backup with `thoth-lite backup`.

Downgrades are not supported. An older `thoth-lite` refuses a database that records a migration it does
not know, and leaves the file untouched. Restore a backup taken before the upgrade instead.
