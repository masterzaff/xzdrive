# Deploying xzdrive

Two parts:

- **Server**: the Go API in a container (`compose.yaml`).
- **Web app**: static files built from `web/`, hosted on any static host.

They use two https origins on the same domain, for example `api.drive.example.com` and `drive.example.com`.

## Server

```sh
cd deploy
cp .env.example .env    # fill it in
docker compose build
docker compose up -d
docker compose logs -f xzdrive
```

- **First start:** the log prints a setup token, unless `XZD_SETUP_TOKEN` is set. Open the web app and set up with that token. Then save the recovery kit it gives you.
- **The volume `xzdrive-data`** holds everything:
  - the database
  - key files (`keys/`)
  - caches
  - upload staging
  - local backups

  Treat it like the keys themselves. Without them, encrypted files can't be read.
- **Behind Cloudflare** (proxy or tunnel):
  - Set `XZD_TRUSTED_IP_HEADER=CF-Connecting-IP`.
  - Keep `XZD_CHUNK_MAX` under the 100 MB request limit. The 32 MiB default is fine.
- **Off-server backups:** set them up on the Settings page.

## Web app

```sh
cd web
VITE_API_URL=https://api.drive.example.com pnpm build
```

- **Cloudflare Pages** (what drive.fhi.me uses): connect the GitHub repo with root directory `web`, build command `pnpm build`, output directory `dist`, and the environment variables `VITE_API_URL`, `NODE_VERSION=24.19.0` and `PNPM_VERSION=12.15.0`. Pages sends unknown paths to `index.html` on its own, and `web/public/_headers` sets the asset caching.
- Or use the compose file's `web` service, which serves `web/dist/` with Caddy (`web/Caddyfile`). To turn it off, give it `profiles: [disabled]` in an override.
- Add the web app's origin to `XZD_ALLOWED_ORIGINS`.
- Keep the web app and the API on the same site, as two subdomains of one domain. The login cookie is `SameSite=Lax`, so browsers don't send it to an API on a different domain.

## Upgrading

1. Run a backup from Settings.
2. In `.env`, set `XZD_VERSION` to the new version.
3. Build and restart:
   ```sh
   docker compose build
   docker compose up -d
   ```
4. Check `docker compose logs` and the version shown by `/v1/status`.

The server upgrades its database by itself at start. Before changing an existing database, it saves a copy next to it as `xzdrive.sqlite.before-v<N>`.

## Rolling back

An older server refuses a database that a newer one upgraded, with an error that names both schema versions. To go back:

1. Stop the server: `docker compose stop`.
2. Inside the volume, replace `xzdrive.sqlite` with the `xzdrive.sqlite.before-v<N>` copy. Delete `xzdrive.sqlite-wal` and `xzdrive.sqlite-shm`.
3. Set the old `XZD_VERSION` and run `docker compose up -d`.

Changes made since the upgrade are lost. Restoring a backup works too (`xzdrive restore`; see the server's `--help`).

## Commands in the image

- `/xzdrive version`: prints the build version.
- `/xzdrive health`: exits 0 when the server answers. This is the image's health check.
- `/xzdrive restore`: restores an app backup; run it while the server is stopped.
