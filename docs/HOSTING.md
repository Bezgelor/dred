# Setting up DRED's server

How dred.bezgelor.com is set up, from an empty server to nightly backups. The files it uses are in `deploy/`. For another
DRED, change the host names in `deploy/Caddyfile`, `deploy/dred.json` and `deploy/forgejo.ini`.

DRED and FCON share Caddy and a local PostgreSQL server. They use separate system accounts, database roles and
databases. Keep game servers on a separate host because DRED accepts uploads and holds the signing key.

| | |
|---|---|
| Server | 4 vCPU, 8 GB of memory, 80 GB of disk, Debian 13 |
| Open ports | 22 (administration, and Git later), 80 and 443 |
| Runs | Caddy, DRED, its signing service, PostgreSQL, ClamAV, FCON, and Forgejo (from step 8) |
| **No host snapshots or image backups** | They would copy the signing key off the server ([SIGNING.md](SIGNING.md)). Step 7 covers DRED and Forgejo. FCON needs its own backup. |

Run the commands as root, in a copy of this repository on the server.

## 1. DNS and the system

Point `dred.bezgelor.com` and `git.dred.bezgelor.com` (A and AAAA) at the server. Open only the three ports in the host's
firewall. Then:

```sh
apt update && apt full-upgrade -y
apt install -y caddy postgresql clamav clamav-freshclam restic git curl unattended-upgrades
dpkg-reconfigure -plow unattended-upgrades
printf 'PasswordAuthentication no\nPermitRootLogin prohibit-password\n' > /etc/ssh/sshd_config.d/10-dred.conf
sshd -t && systemctl reload ssh
```

Check from a second terminal that you can still sign in before closing the first.

## 2. Accounts and the program

Build with `make build` on a machine with Go 1.26 and copy `bin/dred` to the server.

```sh
useradd --system --user-group --no-create-home --shell /usr/sbin/nologin dred
useradd --system --user-group --no-create-home --shell /usr/sbin/nologin dred-signer
install -d -o dred -g dred -m 750 /var/lib/dred
install -d -o dred-signer -g dred-signer -m 700 /var/lib/dred-signer
install -d -m 755 /etc/dred
install -m 755 dred /usr/local/bin/dred
install -m 644 deploy/dred.json /etc/dred/
install -m 644 deploy/*.service deploy/*.timer /etc/systemd/system/
```

## 3. The database

```sh
runuser -u postgres -- createuser dred
runuser -u postgres -- createdb --owner=dred dred
runuser -u postgres -- psql -c 'REVOKE ALL ON DATABASE dred FROM PUBLIC'
```

There is no password: PostgreSQL lets the system account `dred` in as the role `dred` over its local socket, and nobody
else. Debian's PostgreSQL does not listen to other machines; leave it so.

## 4. The signing key

```sh
runuser -u dred-signer -- dred signer init -key /var/lib/dred-signer/key
systemctl daemon-reload && systemctl enable --now dred-signer
```

Write down the key id and public key it prints: the app is built with them. Make the standby key too, on a computer that
is offline. [SIGNING.md](SIGNING.md) has both, and why this key has no backup. (`init` says to back the key up. Here the
standby key takes the place of that.)

## 5. Sign-in and settings

The [deployment example](../deploy/dred.json) uses Bezgelor as an OpenID Connect provider.
Register DRED with the callback `https://dred.bezgelor.com/auth/bezgelor/callback`, changing the
hostname for your own instance. Set the client ID in `providers` and replace the example subject
in `admins` with your own provider subject. DRED grants that account administrator access on sign-in.
Other instances can use [another OpenID Connect provider or GitHub](SERVER.md#sign-in-providers).

Create the service environment file on the first installation. Keep client secrets in this file.

```sh
install -m 600 /dev/null /etc/dred/env
editor /etc/dred/env       # DRED_PROVIDER_BEZGELOR_CLIENT_SECRET=...
```

See [server configuration](SERVER.md#configuration) for mail, Discord announcements and copyright
contacts. Leave `open_uploads` off to restrict publishing to staff.

## 6. Start it

For a fresh installation, omit the forge block until step 8. Keep the `fcon.bezgelor.com` block only on a host
that also serves FCON on `127.0.0.1:4680`. On an existing host, compare the template with the live file and
preserve all active sites before reloading Caddy.

```sh
freshclam || systemctl status clamav-freshclam     # the first virus definitions; the service may have them already
systemctl disable --now clamav-freshclam-once.timer clamav-freshclam-once.service 2>/dev/null || true   # a second updater on some Debian versions; the two clash
systemctl enable --now dred
caddy validate --config deploy/Caddyfile &&
  cp deploy/Caddyfile /etc/caddy/Caddyfile &&
  systemctl reload caddy
curl -fsS https://dred.bezgelor.com/healthz
```

Sign in, turn on 2-step verification when asked, and publish a test addon: it should go from "checking" to published, and
its API entry should have a `signed` field. `journalctl -u dred` has the log.

For the `dred` command's other uses, with the service's settings:

```sh
systemd-run --pipe --wait --quiet -p User=dred -p SupplementaryGroups=dred-signer -p EnvironmentFile=/etc/dred/env \
  /usr/local/bin/dred role grant -config /etc/dred/dred.json bezgelor:SUBJECT dred.moderate
```

## 7. Backups

`deploy/dred-backup` sends the databases, release files, settings and the signing log to another machine every night. It
keeps 7 days, 5 weeks and 12 months. Restic encrypts it all first. With a Hetzner Storage Box, give root an SSH key of
its own, add it to the box, and connect once to accept the box's host key, after checking it against the ones Hetzner
publishes. A box shared with other things needs a sub-account for DRED with a folder of its own, SSH on, and access from
outside Hetzner's network left off: the key is then added from the server itself, with
`ssh -p 23 USER@BOX install-ssh-key < KEY.pub` and the sub-account's password, once. Then:

```sh
install -m 755 deploy/dred-backup /usr/local/sbin/
install -m 600 /dev/null /etc/dred/backup.env
editor /etc/dred/backup.env
```

```sh
RESTIC_REPOSITORY=sftp://u12345@u12345.your-storagebox.de:23/dred
RESTIC_PASSWORD=...        # a long random one
BACKUP_PING=...            # optional: an address to call after each good backup
```

**Keep a copy of that password off the server, in the password manager. Without it the backups cannot be opened.**

```sh
( set -a; . /etc/dred/backup.env; restic init )
systemctl start dred-backup && systemctl enable --now dred-backup.timer
( set -a; . /etc/dred/backup.env; restic snapshots )
```

Someone who takes over the server can also delete the backups it can reach, so turn on the Storage Box's own snapshots.
And a backup that stops is silent: use `BACKUP_PING` with a service that mails you when the call does not come.

**Restoring**, which should be tried once before launch and once a year. Do steps 1 to 3 on a new server, then:

```sh
restic restore latest --tag dred --target /restore    # with the two settings above in the environment
cp -a /restore/var/lib/dred/. /var/lib/dred/ && chown -R dred:dred /var/lib/dred
cp -a /restore/etc/dred/. /etc/dred/
runuser -u postgres -- pg_restore --exit-on-error -d dred < /restore/var/backups/dred/dred.dump
```

Put the standby key in as the service's key, with the restored `signed.log` beside it, both owned by `dred-signer`. Then
go on from step 6. For the forge, do the same with its database and folders.

## 8. The forge

This can wait: until `forge` is in the settings, DRED does not offer it. Forgejo comes from `scripts/forgejo-fetch.sh`,
which checks its SHA-256.

```sh
useradd --system --user-group --create-home --home-dir /var/lib/forgejo --shell /bin/bash git
chmod 750 /var/lib/forgejo
install -m 755 "$(scripts/forgejo-fetch.sh)" /usr/local/bin/forgejo
runuser -u postgres -- createuser git
runuser -u postgres -- createdb --owner=git forgejo
runuser -u postgres -- psql -c 'REVOKE ALL ON DATABASE forgejo FROM PUBLIC'
install -d -o root -g git -m 750 /etc/forgejo
install -o root -g git -m 640 deploy/forgejo.ini /etc/forgejo/app.ini
for k in SECRET_KEY INTERNAL_TOKEN JWT_SECRET; do
  sed -i "s|@$k@|$(forgejo generate secret $k)|" /etc/forgejo/app.ini
done
sed -i "s|@LFS_JWT_SECRET@|$(forgejo generate secret JWT_SECRET)|" /etc/forgejo/app.ini
fj() { ( cd /var/lib/forgejo && runuser -u git -- env HOME=/var/lib/forgejo forgejo --config /etc/forgejo/app.ini "$@" ); }
fj migrate
fj admin user create --admin --username dred-admin --email admin@example.org --random-password
fj admin user generate-access-token --username dred-admin --token-name dred --scopes all --raw
```

Put that token in `/etc/dred/env` as `DRED_FORGE_TOKEN`, with `DRED_FORGE_URL=https://git.dred.bezgelor.com`,
`DRED_FORGE_SOURCE_ID=1` and a `DRED_FORGE_CLIENT_SECRET` from `openssl rand -hex 32`. DRED must be running with them
before Forgejo starts:

```sh
systemctl restart dred
fj admin auth add-oauth --name DRED --provider openidConnect --key forge --secret "THE CLIENT SECRET" \
  --skip-local-2fa --auto-discover-url https://dred.bezgelor.com/.well-known/openid-configuration
fj admin auth list          # DRED is number 1
systemctl enable --now forgejo
```

Put the `git` block back in Caddy's file and reload it.

## Updating DRED

```sh
systemctl start dred-backup          # it waits until the backup is done
install -m 755 dred /usr/local/bin/dred.new && mv /usr/local/bin/dred /usr/local/bin/dred.old
mv /usr/local/bin/dred.new /usr/local/bin/dred
systemctl restart dred-signer dred   # it brings the database up to date as it starts
curl -fsS https://dred.bezgelor.com/healthz
```

To go back when the database did not change, put `dred.old` in its place and restart. When it did, restore the dump too.
