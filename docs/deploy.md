# Deploying the histori sync server

`histori serve` is the same static binary as the CLI. All its state is one
SQLite database (`histori.db`, WAL mode) in one directory. It stores
**ciphertext only**: sealed records, opaque IDs, key checks and wrapped
pairing offers, plus the account data needed to sign in (emails, passkey
public keys, hashed device tokens). See [security.md](security.md).

The repository's `Dockerfile` packages it:

```sh
docker build -t histori --build-arg VERSION=$(git rev-parse --short HEAD) .
docker run -d --name histori -p 8080:8080 -v histori-data:/data \
  -e HISTORI_SERVER_PUBLIC_URL=https://histori.example.com histori
curl -fsS http://localhost:8080/healthz    # ok
curl -fsS http://localhost:8080/readyz     # ready
```

The image is Alpine 3.22 with the binary (built with `CGO_ENABLED=0` on
`golang:1.27.3-alpine`), `tini` as PID 1, `wget` for the `HEALTHCHECK`
and `ca-certificates`. It runs as user `histori` (uid 10001), listens on
`:8080` and keeps everything in the volume `/data`, which that user must
be able to write. On SIGTERM it stops accepting connections, closes SSE
streams and gives running requests 10 s.

This was verified with Docker 29.10: the image builds, the
container starts, `/healthz` and `/readyz` answer 200, the Docker health
status turns `healthy`, `/data/histori.db` is created owned by uid 10001,
and `histori serve user add` works through `docker exec`.

## Configuration

| Variable | Default | |
| --- | --- | --- |
| `HISTORI_SERVER_ADDR` | `:8080` | listen address |
| `HISTORI_SERVER_DATA` | `/data` | data directory |
| `HISTORI_SERVER_PUBLIC_URL` | – | the public URL, e.g. `https://histori.example.com`. Its origin is the only browser origin accepted for passkeys and cookie requests, and the device sign-in link is `<public url>/device`. |
| `HISTORI_SERVER_RP_ID` | host of the public URL | WebAuthn relying party ID. Passkeys are off without it (and without a public URL). Changing it later invalidates every passkey. |
| `HISTORI_SERVER_SIGNUP` | `invite` | `invite`, `open` or `closed` |
| `HISTORI_SERVER_MAX_BYTES` | `5368709120` (5 GiB) | per-account quota of stored ciphertext |
| `HISTORI_SERVER_TRUSTED_PROXIES` | none | reverse proxies whose `X-Forwarded-For` is believed for rate limits: IPs, CIDRs or `private`. Behind Coolify's Traefik use `private`. |
| `HISTORI_SERVER_EXTRA_ORIGINS` | – | further browser origins, comma-separated (local development only) |

Health: `GET /healthz` answers `ok` while the process serves HTTP;
`GET /readyz` also checks the database and that `/data` takes writes
(`503` otherwise).

Behind a proxy: terminate TLS there and forward to 8080. `GET /v1/events`
is a Server-Sent Events stream; the server sends `X-Accel-Buffering: no`,
flushes every event and writes a keepalive comment every 25 s, so proxy
idle timeouts above that are fine (Cloudflare's is 100 s).

## Accounts

Sign-up is invite-only by default. Create your account inside the
container; it prints a link that registers your passkey:

```sh
histori serve user add you@example.com
# user you@example.com (id 1)
# register a passkey within 168h0m0s:
#   https://histori.example.com/signup?invite=hinv_…
```

Also: `histori serve user list`, `histori serve invite create [--email]
[--note] [--ttl]`.

---

## Deploying on Coolify

This is the sequence used for the hosted instance (histori.banjoanton.com),
with placeholders: `<server>` is your Coolify server, `<registry>` your
image registry, `https://histori.example.com` your public URL. Values
marked `<…>` come from your Coolify (an existing app on the same server
has the same project, environment, server and destination).

### 0. Prerequisites

- `main` is green in CI: `gh run list --repo banjo/histori --branch main --limit 1`.
- Coolify can read the repository (a public repo needs nothing; for a fork
  that is private, give your Coolify GitHub app access to it).
- Look up the IDs to reuse:

  ```sh
  coolify app list                       # an existing app on <server>
  coolify app get <other-app-uuid>       # note project / environment / server / destination
  coolify github list                    # uuid of your Coolify GitHub app (private repos only)
  ```

### 1. DNS

Point `histori.example.com` at `<server>` (an A record to its IP, or a
CNAME to its host name). If you proxy through Cloudflare (orange cloud),
SSL mode must be **Full (strict)** so the Let's Encrypt certificate that
Traefik gets is used end to end. Passkeys need the page served over HTTPS
on exactly the host in `HISTORI_SERVER_RP_ID`.

### 2. A deploy branch

Coolify deploys a branch on every push. Using a dedicated branch (here
`<deploy-branch>`) means pushes to `main` don't deploy by themselves:

```sh
git fetch origin && git push origin origin/main:refs/heads/<deploy-branch>
```

### 3. Create the Coolify app (API)

Options such as the build server and the registry are only settable
through the API. With `COOLIFY_URL` and `COOLIFY_TOKEN` from your Coolify
CLI context (use `/applications/public` with `"git_repository":
"https://github.com/banjo/histori"` and no `github_app_uuid` for the
public repo):

```sh
curl -fsS -X POST "$COOLIFY_URL/api/v1/applications/private-github-app" \
  -H "Authorization: Bearer $COOLIFY_TOKEN" -H "Content-Type: application/json" \
  -d '{
    "project_uuid": "<project-uuid>",
    "environment_name": "production",
    "server_uuid": "<server-uuid>",
    "destination_uuid": "<destination-uuid>",
    "github_app_uuid": "<github-app-uuid>",
    "git_repository": "banjo/histori",
    "git_branch": "<deploy-branch>",
    "build_pack": "dockerfile",
    "ports_exposes": "8080",
    "domains": "https://histori.example.com",
    "name": "histori",
    "use_build_server": true,
    "docker_registry_image_name": "<registry>/histori",
    "docker_registry_image_tag": "latest",
    "health_check_enabled": true,
    "health_check_path": "/healthz",
    "health_check_port": "8080",
    "instant_deploy": false
  }'
# → {"uuid":"<app-uuid>", ...}
```

Drop `use_build_server` and the two `docker_registry_*` keys to build on
the server itself.

### 4. Persistent storage

`coolify app storage create <app-uuid> --type persistent --mount-path /data --name histori-data` (this works with the CLI; the UI does the same). Without it, every redeploy starts with an empty database.

### 5. Environment variables

```sh
for kv in \
  HISTORI_SERVER_PUBLIC_URL=https://histori.example.com \
  HISTORI_SERVER_RP_ID=histori.example.com \
  HISTORI_SERVER_SIGNUP=invite \
  HISTORI_SERVER_DATA=/data \
  HISTORI_SERVER_TRUSTED_PROXIES=private ; do
  curl -fsS -X POST "$COOLIFY_URL/api/v1/applications/<app-uuid>/envs" \
    -H "Authorization: Bearer $COOLIFY_TOKEN" -H "Content-Type: application/json" \
    -d "{\"key\":\"${kv%%=*}\",\"value\":\"${kv#*=}\",\"is_preview\":false}"
done
```

(Or set them in the UI under **Environment Variables**. None of them is
secret.)

### 6. Deploy

```sh
curl -fsS -X POST "$COOLIFY_URL/api/v1/applications/<app-uuid>/start" -H "Authorization: Bearer $COOLIFY_TOKEN"   # first deploy (returns deployment_uuid); later: push <deploy-branch>
```

With a build server, the deploy log shows `Found a suitable build server`
and a pushed image `<registry>/histori`. Then:

```sh
curl -fsS https://histori.example.com/healthz    # ok
curl -fsS https://histori.example.com/readyz     # ready
curl -fsS https://histori.example.com/v1/auth/config -H 'Histori-Protocol: 1'
# {"signup":"invite","rp_id":"histori.example.com","passkeys":true}
```

`passkeys:false` means `HISTORI_SERVER_PUBLIC_URL` / `RP_ID` are not set.

### 7. Your account

Run it in the container: Coolify UI → histori → **Terminal**, or on the
server (over SSH) `docker exec $(docker ps --format "{{.Names}}" | grep <app-uuid>) histori serve user add ...`:

```sh
histori serve user add you@example.com
```

Open the printed `https://histori.example.com/signup?invite=…` link,
enter the same email and create the passkey. Save the recovery codes it
shows (they sign in to the web page if you lose every passkey; they are
not the encryption recovery key).

### 8. First machine

```sh
histori login https://histori.example.com     # approve in the browser
histori setup                                 # write down the 24 words
histori sync                                  # or: histori watch
```

Further machines: `histori login …` there, `histori device add` on a
set-up machine, `histori setup --code <code>` on the new one.

### 9. Verify no plaintext on the server

```sh
# in the container
grep -ac "<a word from one of your sessions>" /data/histori.db    # 0
```

### Updating

```sh
git fetch origin && git push origin origin/main:refs/heads/<deploy-branch>
```

The deploy branch never gets commits of its own, so this never needs
`--force`.

### Backups

Everything is in `/data/histori.db` (+ `-wal`). A consistent copy:

```sh
sqlite3 /data/histori.db ".backup /data/backup.db"   # if sqlite3 is available
```

or stop the app and copy the volume. Losing the server loses nothing
that is not also on your machines: every client keeps its full index and
can push it again.
