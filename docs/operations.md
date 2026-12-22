# Operating Agentifi

How to run Agentifi on a host of your own: first install, upgrades and
rollback, secrets, backups, restoring, HTTPS and the Camoufox browser. Every
command runs in the directory that holds `docker-compose.yml`, the clone of
this repository. Every setting is in [`configuration.md`](configuration.md).

## The stack

[`docker-compose.yml`](../docker-compose.yml) runs six services:

| Service | What it is |
| --- | --- |
| `secrets` | a one-shot that writes the secrets into `./data/secrets`, generating any that are missing |
| `postgres` | retained Postgres 17 source in `./data/postgres`, used only for the one-time legacy import; not application storage |
| `chrome` | a one-shot that downloads Google Chrome stable from Google into the `chrome` volume (see [The browsers](#the-browsers)) |
| `migrate` | a one-shot `agentifi migrate`, run before the application; it backs up before changing the schema |
| `agentifi` | the application: the API, the frontend, the scheduler, the nightly backup and an in-process Chrome |
| `camoufox` | the Camoufox (Firefox) browser server for providers that run in Firefox |

The application image and the Camoufox image share a name:
`AGENTIFI_IMAGE` (default `ghcr.io/cornhead764/agentifi`) names the first,
and the second is the same name with `-camoufox` appended. CI publishes both with the same tags on every build of
`master` (`latest` and the commit sha) and on a `v*` tag (also the version),
so `AGENTIFI_TAG` always pins a matching pair. Each tag is built for
linux/amd64 and linux/arm64, and a pull picks the host's architecture; on
arm64 the connectors that drive Chrome do not run (see
[On an arm64 host](#on-an-arm64-host)).

## First install

```sh
git clone https://github.com/CornHead764/agentifi.git
cd agentifi
docker compose up -d
```

The app is then on port 8100 of the host. Nothing has to be set first:
`SECRET_KEY` and the Camoufox websocket path are generated on the first start
(see [Secrets](#secrets)). SQLite stores the application's data in
`./data/server.db` and `./data/households/<id>.db`. The retained source database
is only for [legacy upgrades](#upgrading-from-postgres). Most installs want two settings
soon after, in a `.env` beside `docker-compose.yml` (copy
[`.env.example`](../.env.example)):

- `TZ`, the host's time zone. The daily sync runs in it, and the browser
  reports it to the sign-in pages, some of which check it.
- `FRONTEND_URL`, the address people reach the app on, once that is not
  `http://localhost:8100`. Single sign-on and links back into the app use it;
  the app itself works on any address that reaches the server.

`docker compose up -d` again applies a change.

The first account is created on the sign-in screen: a server with no
accounts offers to make one, with a space of its own, and that account
administers the server. Two people trying at once get one account and one
refusal, and once any account exists the screen offers only sign-in. Open
the app before exposing the port to anyone else, since until then whoever
reaches it first becomes the administrator. An OIDC sign-in with automatic
registration on is the same: the first account it creates administers the
server.

From the shell, `docker compose exec agentifi /agentifi user add --email
you@example.com --superuser` makes an account instead. `user add` prompts
for a password, creates the account with a space of its own (`--space`,
default "Household"; `--currency`) and makes it change the password at first
sign-in unless `--no-force-change` is given. `--superuser` lets that account administer the server from the app.
`agentifi user passwd --email <address>` resets a password.

`agentifi user admin --email <address> --on` lets an existing account
administer the server, and `--off` takes that away. The last active
superuser keeps it: make another account a superuser first.
`agentifi user list` prints every account with whether it is active and
whether it is a superuser, which is the way back in when nobody remembers
which account administers the server.

`docker compose up` prepares secrets and the legacy import source, runs
`migrate` and `chrome`, then starts the application and Camoufox. `docker compose ps`
should show `agentifi` healthy within a minute; its healthcheck is the binary probing
itself (`/agentifi healthcheck`).

Every variable in [`configuration.md`](configuration.md) is honoured by
setting it in `.env`, because compose hands the whole file to the container.
An empty value is a value: `SYNC_AT=` sets the empty string, and deleting the
line is what gets the default.

## Upgrading from Postgres

The SQLite release imports an existing Postgres installation automatically
when `agentifi migrate` runs and `DATA_DIR/server.db` does not exist.
`docker compose up -d` runs that migration before starting the application.
Keep the Postgres service, its data volume, `DATABASE_URL` secret, and the old
`STORAGE_PATH` attachment directory available for this first upgrade.
Compose retains Postgres only for this one-time import; a later release
removes it.
Compose forces `DATA_DIR=/data/db` for both application and migration, backed by
host `./data/db`; a `DATA_DIR` entry in `.env` cannot move it off that mount.

Replace your `docker-compose.yml` with this release's before pulling the new
image. A compose file from a Postgres release has no `./data/db` mount, so
`migrate` refuses the import: inside a container it imports only into a
`DATA_DIR` on a mounted volume, because a container's own filesystem is
discarded when it is recreated.

Runtime attachments always live in `DATA_DIR/attachments`, and stored keys
are relative to `DATA_DIR`, beginning with `attachments/`. `STORAGE_PATH` is
only the legacy import input (default `./data/attachments`), not a runtime
override. Compose sets it to `/data/attachments` for `migrate` and mounts the
old host `./data/attachments` directory there read-only. Imported and newly
uploaded attachments live in host `./data/db/attachments` instead. If the old
installation stored attachments elsewhere, change only the host side of the
legacy mount in `migrate` to that directory. Ensure uid 65532 can read the
source files; the secrets service no longer changes their ownership.

Stop the old application before upgrading and keep it stopped. The migration
takes PostgreSQL table locks without waiting: an in-flight legacy writer causes
an error telling you to stop the old agentifi. These locks prevent writes during
the repeatable-read snapshot, verification and publication; they do not prevent
an old application from resuming writes after the importer exits.

The migration copies data and attachments into a staging directory inside
`DATA_DIR`, verifies the import, then publishes `server.db` last. Just before
publication it durably records a one-time `agentifi_sqlite_migrated` marker in
the source PostgreSQL schema, outside `DATA_DIR`. The legacy data and attachments
are otherwise unchanged and remain the fallback snapshot. The import user needs
permission to lock the source tables and create this marker table. Keep the old
image tag and Postgres data until you have checked the imported households and
attachments.

For a non-Compose installation, preserve the old configuration and run:

```sh
DATA_DIR=/path/to/sqlite DATABASE_URL='postgres://...' \
  STORAGE_PATH=/path/to/old/attachments agentifi migrate
DATA_DIR=/path/to/sqlite agentifi serve
```

The importer requires the last Postgres schema supported by this release;
an older schema or an unrepresentable value stops the upgrade with an error.
Fix the reported source issue and rerun `agentifi migrate`. Before publication,
a crashed import's staging directory is discarded and retried. Once the durable
PostgreSQL marker is recorded, a missing `server.db` (including an accidentally
deleted or repointed `DATA_DIR`) makes both migrate and serve refuse: restore the
SQLite data directory from backup, rather than re-importing the stale Postgres
snapshot. If publication fails, the import clears the marker and Postgres is as
it was, so `agentifi migrate` can simply be rerun. A crash between recording the
marker and publication fails closed: with Postgres untouched and no `server.db`,
run `DELETE FROM agentifi_sqlite_migrated` against the old database, empty
`DATA_DIR` and rerun `agentifi migrate`. Once `server.db` exists, subsequent
migrations never import Postgres again.

SQLite backup retention never deletes legacy format-1 `pg_dump` backup sets,
even when they are older than the retention window or cannot be restored by the
SQLite binary. Keep these sets for rollback and remove them manually only when
you no longer need the PostgreSQL fallback.

Starting `agentifi serve` directly against an empty `DATA_DIR` while reachable
Postgres holds users or spaces refuses with an instruction to run
`agentifi migrate`; it does not silently start a new installation. A fresh
installation is allowed only when `DATABASE_URL` is unset or reachable Postgres
contains no users or spaces. With `DATABASE_URL` set, both commands retry an
unreachable source for up to 30 seconds, then refuse and name its host.
Start Postgres or unset `DATABASE_URL` explicitly to create a fresh installation.
To roll back, stop the SQLite application
and run the previous image with its original Postgres database and attachment
directory. Writes made in SQLite after the upgrade are not copied back.

## The browsers

The bill and merchant connectors sign in to websites with a real browser:
Google Chrome, inside the application container, driven through
playwright-go.

**The image does not include Chrome.** Google's terms do not allow
redistributing it, so each install downloads its own from Google, and that
copy is subject to [Google's terms](https://www.google.com/chrome/terms/).
The one-shot `chrome` service runs `scripts/install-chrome.sh` on every
start: it reads Google's apt repository index
(`https://dl.google.com/linux/chrome/deb/dists/stable/main/binary-amd64/Packages`),
downloads the `google-chrome-stable` package it lists over HTTPS, checks it
against the SHA-256 the index gives, and unpacks it into the `chrome`
volume, which the application mounts read-only at `/chrome`. An install
tracks Chrome stable, updated whenever the stack starts:

- The first start downloads about 120 MB; the volume holds about 450 MB per
  version.
- A later start installs the newer stable when the index lists one, beside
  the installed version, and switches to it only once it is fully unpacked,
  so a failed or partial download never breaks the Chrome that is there.
  The version before it is kept, for a browser still running from it.
- A start that cannot reach Google keeps the installed Chrome, says so in
  `docker compose logs chrome`, and exits 0.
- With no Chrome installed and no route to Google, the service exits 1. The
  application starts anyway (it waits for `chrome` but does not require
  it), and everything except the connectors works; a connector fails with an
  error that says how to install Chrome. `docker compose up -d` once the
  host can reach `dl.google.com` installs it.

```sh
docker compose exec agentifi /agentifi browser-selftest
```

launches that Chrome, loads a page and prints a PDF, and reports where the
driver and Chrome came from: the package, URL and checksum the `chrome`
service installed it from, and the version that launched. The connectors
need it to pass; nothing else does.

**A host with no route out** gets Chrome by copying the volume's contents
from a machine that has one. On a Docker host that can reach Google, with
the same image:

```sh
docker volume create chrome-seed
docker run --rm -v chrome-seed:/chrome --entrypoint install-chrome \
  ghcr.io/cornhead764/agentifi:latest /chrome
docker run --rm -v chrome-seed:/chrome --entrypoint tar \
  ghcr.io/cornhead764/agentifi:latest -C /chrome -cf - . > chrome.tar
```

then on the offline host, in the directory that holds `docker-compose.yml`:

```sh
docker compose run --rm -T --no-deps --entrypoint tar chrome -C /chrome -xf - < chrome.tar
```

The next start finds that Chrome, cannot reach Google, and keeps it.
`AGENTIFI_CHROME_PATH` points the engine at a Chrome somewhere else
([configuration.md](configuration.md#internals)).

Providers that run in Firefox are served by the `camoufox`
container ([`tools/camoufox/`](../tools/camoufox/README.md)), and so
does the optional estimate for a house or car (Zillow, Kelley Blue Book). A
Playwright server has no authentication of its own, and during a pull the
browser behind it is signed in to a provider, so the container publishes no
port, shares a network (`agentifi-browser`) with the application only, and
refuses to start unless its websocket path is at least 24 characters. That
path is the shared secret: the `secrets` service generates it into
`./data/secrets/CAMOUFOX_WS_PATH` and builds the application's `CAMOUFOX_URL`
from the same value. To change it, delete both files (or set
`CAMOUFOX_WS_PATH` in `.env`) and run `docker compose up -d --force-recreate
agentifi camoufox`. A provider that needs Camoufox fails with a clear
error when `CAMOUFOX_URL` is unset; it never falls back to Chrome.

The connectors' signed-in browser profiles live in the
`merchant-agent-profiles` volume, one per connection. Compose prefixes the
volume with the project name, which is the directory's name unless
`COMPOSE_PROJECT_NAME` says otherwise, so moving the directory needs
`COMPOSE_PROJECT_NAME` set to the old name.

### On an arm64 host

Both images run natively on arm64, but Google publishes Google Chrome for
Linux on amd64 only. On arm64 the `chrome` service installs nothing, says
why in `docker compose logs chrome`, and exits 1; the application starts
without it, as it does with no route to Google, and `browser-selftest`
fails. What needs an amd64 host is every connector that drives Chrome:

- the bill providers that sign in with a browser: Erie Insurance,
  Spectrum, We Energies, T-Mobile, rsync.net, Northwestern Mutual, TruGreen
  and MyChart;
- the Amazon and eBay merchant connectors.

Everything else works on arm64: bank sync through SimpleFIN, every import
(Simplifi, CSV, OFX and merchant order files), Alliant Energy (an API
connector), bills read from email, and the connectors that run in the
`camoufox` container (Our Community Connect, Costco, and the house and car
estimates), since Camoufox is built for arm64.

## Upgrades and rollback

```sh
git pull
docker compose pull agentifi camoufox && docker compose up -d
```

Every `up` runs `migrate`, which takes a backup set before it applies a
migration (see [Backups](#backups)), then starts the application. To pin or
roll back, set `AGENTIFI_TAG` (in `.env` or on the
command line) to a commit sha or version. The compose file and the image go
together, so a rollback past a change to `docker-compose.yml` checks out that
commit's file too. Rolling the application back does not roll back a
migration it has already applied; restore the set taken before the upgrade
(named `…_upgrade`) if the schema must go back too.

Agentifi tells its administrators when a newer release is out: Server admin
shows the running version beside the newest one, and the app shows a notice
until it is dismissed for that release. The check is one anonymous request to
`api.github.com` for the repository's tags, made at most every six hours and
only when an administrator opens the app; the newest `vX.Y.Z` tag is the
release, whether or not a GitHub Release page was written for it. Nothing is
sent but the request. `UPDATE_CHECK_ENABLED=false` (or the toggle in Server
admin) turns it off. A build that was not stamped with a version, as `go run`
is, reports no update.

`serve` refuses a database that is behind the binary's own migrations, not
only an empty one, and exits saying to run `agentifi migrate`. Compose runs
`migrate` first, so a normal upgrade never meets this.

New households copy a blank schema template built once per application process
from the embedded migrations, including their recorded versions and change-capture
triggers. Each new file gets its own household identity and clock; no household
data is cached in the template. Existing files still follow the normal migration
and identity checks, and schema upgrades still require the pre-migration snapshot.

After an upgrade, `docker compose ps` should show `agentifi` healthy. A
`migrate` that exited with an error is a held upgrade: `docker compose logs
migrate` says why, and a backup that could not be written is the usual
reason. A `git pull` brings the compose file up to date; a new setting
missing from `.env` gets its default.

The upgrade to server-side sessions signs everyone out once. Tokens issued
before it were signed rather than stored, and none of them is accepted
afterwards, so each browser signs in again. A script or the MCP server
(`tools/agentifi-mcp`) that signed in with an email and password now needs a
personal token from Settings → Security instead.

An import or sync that was interrupted can leave rows waiting on the settle
that follows it (rules, transfer pairing, recurring matches, running
balances). A space's next sync clears that backlog. For a space that does not
sync, `docker compose exec agentifi /agentifi settle --space <id>` (or
`--owner-email <address>`) settles it.

## Secrets

The secrets live in `./data/secrets`, one file each, and the other services
mount that directory at `/run/secrets`. On every start the `secrets` service
writes `SECRET_KEY` and `CAMOUFOX_WS_PATH`: a value set in `.env` is written
as given, and otherwise a missing file is generated once and kept.
`CAMOUFOX_URL` is rebuilt from them. Compose also retains
`POSTGRES_PASSWORD` and `DATABASE_URL` solely for the one-time legacy import;
preserve these until that upgrade is verified. An install whose `.env`
already carries its secrets keeps using them.

The application refuses to start with a `SECRET_KEY` shorter than 32
characters. Sessions do not depend on it: they are rows in `server.db`, and
changing the key signs nobody out.

`CREDENTIAL_ENCRYPTION_KEY` seals every stored credential: the SimpleFIN
Access URLs, the bill and merchant connectors' sessions and kept passwords
and authenticator keys, mailbox secrets and the assistant's API key. Left
empty, it is derived from `SECRET_KEY`, which ties the two together: rotating
`SECRET_KEY` would then make every sealed credential unreadable, and so would
losing `./data/secrets`. Before rotating `SECRET_KEY`, set
`CREDENTIAL_ENCRYPTION_KEY` in `.env` to the derived value:

```sh
printf 'agentifi:credential-encryption:v1:%s' "$(cat data/secrets/SECRET_KEY)" | sha256sum
```

(the hex digest is the value). Then delete `data/secrets/SECRET_KEY`, or set a
new `SECRET_KEY` in `.env`, and run `docker compose up -d`. There is no re-key
command, so changing `CREDENTIAL_ENCRYPTION_KEY` itself strands every sealed
credential; each connection then has to be set up again.

The retained legacy import source initializes its password only on first
use. Do not rotate its source credentials during the upgrade; see
[Upgrading from Postgres](#upgrading-from-postgres).

Other secrets (`SMTP_PASSWORD`, `OIDC_CLIENT_SECRET` and so on) may be set in `.env`, or placed in a file named after them in
`data/secrets`, owned by uid 65532, where a process listing cannot read them.

## Backups

The application writes the backups itself, into `./backups` on the host
(mounted at `/backups`, which is `BACKUP_DIR`). Each backup is a *set*, one
directory named by its local time and what took it, such as
`backups/2026-03-03_033000_nightly/`. One run takes one set, of the server
and every household. The set's directory holds:

- `server.db.gz.age`: a standalone SQLite snapshot of `DATA_DIR/server.db`,
  including committed WAL data,
- `attachments.json.gz.age`: the index of `DATA_DIR/attachments`: each file's
  path, its size and SHA-256, and the object that holds it,
- `secrets.tar.gz.age`: `data/secrets`. Without `SECRET_KEY` (or
  `CREDENTIAL_ENCRYPTION_KEY`) the stored connections in the snapshots cannot
  be decrypted.
- `manifest.json`: plaintext, and nothing secret in it: when the set was
  taken and why, the size and SHA-256 of each file as stored, the schema
  version, the public keys it was encrypted to, how many rows each table
  had, and the objects it names.

Beside the sets, `backups/objects/` is the store the sets share, one sealed
file per object under the first two characters of its name:

- **a snapshot of each household** (`DATA_DIR/households/<id>.db`, gzipped),
  named by the SHA-256 of its sealed bytes. The manifest lists every
  household separately, so one can be restored without touching the others.
- **each attachment**, named by a keyed hash of its contents and the keys it
  is sealed to, so the same file is stored once however many sets and
  households hold it, and its own SHA-256 is never on disk in the clear.

A household whose file has not changed since an earlier set is not
snapshotted again: the new set names the earlier set's object, and the
manifest's `taken_in` says which set took it. "Not changed" means the
household's two counters (`change_counter`, which the synced tables move,
and `write_counter`, which every write to any table moves), its schema
version, and the file itself (device, inode, size and modification time)
are all as that snapshot recorded them, so a file put back from a backup or
copied over is snapshotted afresh. A snapshot sealed to other keys than the
new set's is never named again: changing the keys snapshots every
household, and seals every attachment, once more. `server.db` and the
secrets are small and are taken whole every time.

A set is taken:

- **nightly**, at the time set in **Settings → Server admin → Backups**
  (`BACKUP_AT` until one is saved, default `03:30`, in `TZ`). A server that
  was down at that time takes it when it starts again.
- **before every upgrade that changes the schema.** `agentifi migrate` writes
  a set before it applies a migration to a database that holds data, and a
  set it cannot write holds the upgrade: migrate exits with the reason and
  the application does not start. `docker compose run --rm migrate migrate
  --skip-backup` goes ahead without one.
- **before a restore**, of what the restore is about to overwrite.
- **before a space is deleted** (`…_space-delete`). An owner deletes a space
  from **Settings → Spaces & sharing**, typing its name; the delete waits for
  the set, and a set that fails deletes nothing. With backups off the space
  is deleted with no set behind it, and the dialog says so. Restoring that
  set brings the space back, along with everything else as it was then.
- **on request**: the button on the same screen, or
  `docker compose exec agentifi /agentifi backup`.

### Encryption

Every file in a set is encrypted with [age](https://age-encryption.org) to
the public keys (recipients, `age1…`) saved under **Backups**. The server
holds only the public half, so a copy of `backups/`, or the whole machine's
backup including `data/secrets`, cannot be read without the private key
(the identity, `AGE-SECRET-KEY-1…`), which is kept somewhere else.

**Generate a key pair** makes one in the browser, shows the private key once
with a download (`agentifi-backup-key.txt`), and saves only the public key.
**Save to password manager** in the same dialog submits the key as a login,
user name `agentifi-backup@<host>` and the key as its password, which the
browser's own password manager or an extension such as Bitwarden offers to
save; where the browser supports the Credential Management API in a secure
context (Chromium over HTTPS) it is asked directly as well. The rehearsal
form asks for the key under the same login, so the manager fills it back
in. Keep the download too: a password manager is one copy, not a backup.

`age-keygen` makes a key pair too; paste its public key under **Add a public
key**. An SSH public key you already keep the private half of works the same
way: `ssh-ed25519`, or `ssh-rsa` of at least 2048 bits, pasted as a line
from `~/.ssh/*.pub`. Its comment becomes the label when none is given, and
the list shows its SHA-256 fingerprint as `ssh-keygen -l` prints it. Its
private key, passphrase-protected or not, then opens the sets. These are
age's own SSH recipient types, so `age -d -i ~/.ssh/id_ed25519` opens a set
without the application. ECDSA and security-key (`sk-`) SSH keys cannot be
encrypted to. There is no plain RSA or OpenSSL format beside these: age
already covers RSA keys with a vetted, specified construction (RSA-OAEP
wrapping a per-file key), and a second format would be a second thing to
get right and a set the age CLI cannot read.

Any one of several keys opens a set, so a second person or an offline copy
can each have their own. Lose every key a set was encrypted to and the set
is lost: no one can decrypt it.

Until a key is saved, sets are still written, unencrypted, and the screen
says so in a warning that stays until a key is added. Every file is mode
0600 and every set directory 0700, owned by uid 65532, encrypted or not.

### Checks, retention and failures

Each database is snapshotted with SQLite's `VACUUM INTO`, then opened,
checked with `PRAGMA integrity_check`, and its rows counted into the
manifest. **Verified** means every snapshot the set names returned `ok`.
**Intact** means every file in the set and every object it names is on disk
at its recorded size; a restore or a rehearsal also checks each one's
SHA-256. A rehearsal proves a key opens the set, compares every table's rows
with the manifest, and opens each file through the store as the server
would: it applies this binary's migrations to the copy and refuses a
household file that records a different household than its name.

The manifest format is now **3**. Sets in format **2**, one sealed tar of
every database and one of the attachments, are still listed, rehearsed and
restored, whole or one household at a time. Old Postgres dump sets (format
**1**) are refused: restore them with the previous release, then run
`agentifi import-postgres` to move the recovered data into SQLite.

After a set is written, sets older than the days to keep (`BACKUP_KEEP_DAYS`
until saved, default 14) are deleted, except the newest intact set, which is
kept whatever its age, and format-1 sets, which are kept for a rollback. A
failed run deletes nothing. Retention deletes set directories only; a set
never depends on another set's directory, only on objects. Then every
object no remaining set names is deleted, along with any object a run that
died left half written. So a household that has not changed in months keeps
the snapshot an expired set took, for as long as a kept set names it. While
any set's manifest cannot be read, no object is deleted, since that set
might name any of them; the server log says which set.

An object is never written over. A new set names an earlier object again
only after checking it against its recorded size and SHA-256; one that is
missing or damaged is sealed again under a new name, so the new set is
whole and the sets that named the old one stay what they are. Those sets are
shown as not intact when the object is missing or a different size; damage
that keeps the size is found by a rehearsal's checksum. A run checks the set
it wrote is intact before it counts as succeeded.

Writing a set, retention and reading a set for a restore each take
`BACKUP_DIR/.lock`, beside the data directory's own `backup.lock`, so two
installs that share one backups directory never collect objects while the
other is writing or restoring a set that names them.

The screen shows the last runs and the full error of a failed one. A nightly
run that fails, or cannot start (for example, no writable backup directory),
raises **Server backup failed** for every server
administrator, in each household they belong to: on the bell, and by push or
email where those are switched on for it. The next successful run withdraws
it.

`docker compose exec agentifi /agentifi backup list` lists the sets from the
shell.

### Keeping a copy elsewhere

The sets sit on the same disk as the data. The machine's own backup, or a
copy job of your own, is what takes `backups/` off the host; with a key
saved, that copy is safe to keep anywhere. To write the sets somewhere else
on the host, change the host side of the `./backups:/backups` mounts on both
`agentifi` and `migrate` in `docker-compose.yml`; the directory must be
owned by uid 65532.

**Not backed up:** the `merchant-agent-profiles` volume. Losing it costs each
connector one fresh sign-in, not data. It is as sensitive as the database
(anyone holding it is signed in to those accounts), so restrict access to the
host accordingly.

## Restoring

### Rehearse first

On **Server admin → Backups**, **Restore…** on a set, then paste the
identity or upload the key file and **Rehearse**. The SQLite files are unpacked
into a scratch directory, integrity-checked, every table's rows counted and
compared with the manifest, and each file opened through the store. The
attachments are read through and checked against their SHA-256, the secrets
archive is listed, then the scratch directory is deleted. Live data is not
touched; the identity is used for that one request and never stored. **What
to restore** picks one household instead of the whole set, for both the
rehearsal and the restore command. From the shell:

```sh
docker compose exec -T agentifi /agentifi restore --from 2026-03-03 --rehearse \
  --identity - < agentifi-backup-key.txt
```

`--from` takes a set's name, a day (that day's newest intact set), or
`latest`. `--household <id>` rehearses or restores one household; `agentifi
backup list` prints each set's households.

`--identity` takes the age key file or an SSH private key. For an SSH key
with a passphrase, the screen shows a passphrase field once the identity is
an SSH key; from the shell the passphrase is read from
`BACKUP_IDENTITY_PASSPHRASE`, or asked for on the terminal when there is
one. `docker compose run -T` and `exec -T` have none, so pass it through:

```sh
read -s BACKUP_IDENTITY_PASSPHRASE && export BACKUP_IDENTITY_PASSPHRASE
docker compose exec -T -e BACKUP_IDENTITY_PASSPHRASE agentifi /agentifi restore \
  --from 2026-03-03 --rehearse --identity - < ~/.ssh/id_ed25519
```

### Restore

A restore overwrites the live database and attachments, so it runs on the
host with the application stopped, not from the screen: the running server
would go on writing syncs, imports and automations into the database being
overwritten. The screen shows these commands once the set's name is typed
back:

```sh
docker compose stop agentifi
docker compose run --rm -T migrate restore --from <set> --confirm <set> \
  --identity - < agentifi-backup-key.txt
docker compose up -d
```

`--confirm` is the set's name, typed back. In order, the restore:

1. takes the `DATA_DIR/server.lock` instance lock, refusing if the server is running;
2. checks the database checksum, unpacks snapshots into `DATA_DIR/.restore-<timestamp>/`,
   opens every file and checks its integrity;
3. unpacks the attachments into staging and takes a set of the current database,
   attachments and secrets, encrypted to the saved keys; failure changes nothing;
4. moves current data into `DATA_DIR/.before-restore-<timestamp>/`, preserving lock
   files and dot-directories, and publishes staged files with `server.db` last;
5. sets the current attachments aside and moves restored ones in;
6. applies this binary's migrations, then removes staging.

The replaced data directory contents are always kept for recovery. The
`--keep-previous` flag also keeps replaced attachments. Staging and swapping
entries inside `DATA_DIR` works when it is a Docker bind mount.
There is no `--disconnect`: stop the server before restoring.

Secrets are not restored in place: the install keeps its own. Each set
records which credential key sealed its stored connections, and a restore
refuses a set sealed with a different `SECRET_KEY` or
`CREDENTIAL_ENCRYPTION_KEY` until that set's secrets are put back (below), or
`--ignore-key-mismatch` restores it anyway and each connection is set up
again.

Then check a number, not a page: sign in and confirm net worth and the
current month's spending plan match what they were before. A restore from the
wrong set is undone by restoring the set it took first (named `…_restore`).

### One household

`--household <id>` restores one household and leaves `server.db`, every
other household and their attachments as they are:

```sh
docker compose stop agentifi
docker compose run --rm -T migrate restore --from <set> --confirm <set> \
  --household <id> --identity - < agentifi-backup-key.txt
docker compose up -d
```

It takes the same lock and the same set of what it replaces first. It
unpacks and checks only `households/<id>.db`, moves the live file and any
`-wal` or `-shm` file beside it into
`DATA_DIR/.before-restore-<timestamp>/households/`, puts the restored file in
its place, and swaps `DATA_DIR/attachments/<id>/` for the set's copy. The
household must still exist on this install: the space, its members and its
name live in `server.db`, so a deleted space comes back only by restoring the
whole set it was deleted after. The same key check applies, since the
household's stored connections are sealed with the install's key.

### On a new host

The secrets go back before the first start, since starting without them
generates new ones. With the [age CLI](https://age-encryption.org):

```sh
git clone https://github.com/CornHead764/agentifi.git && cd agentifi
# copy the backups/ directory across, then:
mkdir -p data
age -d -i agentifi-backup-key.txt backups/<set>/secrets.tar.gz.age | sudo tar -xz -C data/
docker compose run --rm -T migrate restore --from <set> --confirm <set> \
  --identity - < agentifi-backup-key.txt
docker compose up -d
```

A `SECRET_KEY` in `.env` overrides the restored file.

### Without the application

If the image cannot run, a set opens with the age CLI, `gunzip` and `jq`.
Stop the application first, unpack into a fresh directory, and check each `.db`
with `sqlite3 FILE 'PRAGMA integrity_check'` before replacing the live files.
For an unencrypted set, read each file directly instead of using `age -d`.
The manifest names each household's object, and the attachments index each
attachment's:

```sh
docker compose stop agentifi
key=agentifi-backup-key.txt set=backups/<set>
mkdir -p recovered/db/households recovered/attachments
age -d -i $key $set/server.db.gz.age | gunzip > recovered/db/server.db
jq -r '.households[] | "\(.id) \(.object)"' $set/manifest.json | while read -r id object; do
  age -d -i $key backups/objects/${object:0:2}/$object | gunzip > recovered/db/households/$id.db
done
age -d -i $key $set/attachments.json.gz.age | gunzip | jq -r '.[] | "\(.object) \(.path)"' |
  while read -r object path; do
    mkdir -p "recovered/attachments/$(dirname "$path")"
    age -d -i $key backups/objects/${object:0:2}/$object > "recovered/attachments/$path"
  done
# Check recovered/db/server.db and every recovered/db/households/*.db.
sudo mv data/db data/db.before-restore
sudo mv recovered/db data/db
sudo mv data/attachments data/attachments.before-restore
sudo mv recovered/attachments data/attachments
sudo chown -R 65532:65532 data/db data/attachments
docker compose up -d
```

One household by hand is the same household line alone, moved over
`data/db/households/<id>.db` after the live file and its `-wal` and `-shm`
are moved aside. A format-2 set is two tars instead:
`age -d -i $key $set/database.tar.gz.age | tar -xz -C recovered` gives
`recovered/databases/`, and `attachments.tar.gz.age` unpacks the same way
into `attachments/`.

`migrate` on that `up` brings recovered SQLite data up to the current schema.
For format-1 Postgres sets, use the previous release to restore, then run
`agentifi import-postgres`; do not unpack them into `DATA_DIR`.

## HTTPS

The stack serves plain HTTP on `AGENTIFI_PORT`. Put a TLS-terminating reverse
proxy with a hostname in front of it (Caddy, Traefik, nginx), set
`FRONTEND_URL` to the `https://` address people use, and set
`TRUSTED_PROXY_CIDRS` to the proxy's address so the login rate limiter reads
the real client from `X-Forwarded-For`. Empty, it trusts no proxy and meters
on the TCP peer, which is right when the app is reached directly.

Reached over plain HTTP by an IP address or any name other than `localhost`,
the application cannot be signed in to: the session cookie is `Secure`, and a
browser keeps it only over HTTPS or on `localhost`. Browsers also withhold two
features outside a secure context:

- **Passkeys.** WebAuthn requires a secure context. The login page hides the
  passkey button and Settings → Security says passkeys need HTTPS.
- **Web push.** The service worker and `PushManager` are unavailable, so no
  browser can subscribe. Email alerts still work.

Sign-in and both features work once the app is served over HTTPS with a hostname. Nothing else
changes: `FRONTEND_URL`, and for passkeys possibly `WEBAUTHN_RP_ID` and
`WEBAUTHN_ORIGIN` (empty follows the browser's origin).

## Odometer feed

Something on your network that knows a car's exact reading, such as Home
Assistant, can send it. Create the car's token in its account settings under
**Odometer feed**, or from the shell:

```sh
docker compose exec agentifi /agentifi vehicle list
docker compose exec agentifi /agentifi vehicle feed-token --name "Car 1"
```

The token is shown once, sets that one odometer and can do nothing else.
Creating another ends the last. Send each reading with it:

```sh
curl -X POST https://money.example.com/api/odometer \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"value": 50000, "unit": "km"}'
```

`unit` is `km` or `mi`. `value` is a number, or the same digits as a string.

| Status | |
| --- | --- |
| 200 | recorded, or already on record; the body is the reading in whole miles and its date |
| 401 | the token is missing, wrong or replaced |
| 403 | the request did not come from the local network |
| 409 | the reading is below the last exact one |
| 422 | the value is missing, null, zero, negative or not a number, the unit is not `km` or `mi`, or the reading is more than 1,000 miles a day above the last exact one |

A 409 or 422 changes nothing. Its body has the cause as one sentence in
`reason`, for a notification, and the account's settings show the last refused
reading. If the reading on record is the wrong one, correct it there: a feed
cannot lower it.

Send the reading again daily even when it has not changed: each one confirms
it, and an odometer not heard from for 30 days is estimated from the miles a
year instead.

The endpoint is for the local network only. It refuses a client outside
`ODOMETER_FEED_CIDRS`, and any request that crossed a proxy other than one in
`TRUSTED_PROXY_CIDRS`. A proxy in front of the app must be listed there and
must send `X-Forwarded-For`; one that adds no header at all cannot be told
from a device. When the same proxy serves the internet and your
network, or a proxy in front passes on no `X-Forwarded-For`, a private address
may be the proxy's own: narrow `ODOMETER_FEED_CIDRS` to the device, and refuse
`/api/odometer` at the public proxy as well.

## Other settings

[`configuration.md`](configuration.md) lists every setting, and most that are
not secrets can be changed in **Settings → Server admin → Settings**, beneath
whatever `.env` sets. The ones most installs touch:

- `SIMPLEFIN_ENABLED`, and `SYNC_ENABLED` / `SYNC_AT` for the daily bank sync
  and connector pulls.
- `SMTP_*` for email alerts; unset `SMTP_HOST` leaves email off.
- `VAPID_SUBJECT` for web push, which otherwise needs no setting: the server
  makes its own keypair and keeps it in the database.
- `ASSISTANT_ALLOWED_HOSTS`, which restricts the hosts a space may point its
  assistant at (see [`assistant.md`](assistant.md)).
- `OIDC_*` for single sign-on. These are defaults; what is saved in
  Settings → Server admin wins.
- `OPENEXCHANGERATES_APP_ID` for foreign-exchange rates; unset, the install
  makes no calls for them.
