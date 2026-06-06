# Novotron Production Deploy

This runbook is the production path for a single VM deployment. It keeps the Go
API private on `8090`; public traffic enters through Caddy on `80` and `443`.
Do not bind Novotron services to `8080` or `8081`.

## One-Command Deploy

Create a private env file on your workstation:

```sh
cp deploy/prod.env.example deploy/prod.env
```

Rotate every `change-me` and `replace-with` value, set `CADDY_DOMAIN` to the
real domain, and point DNS `A`/`AAAA` records to the VM.

Local production simulation:

```sh
make deploy
```

Remote deployment with pushed images:

```sh
export NOVOTRON_REGISTRY=ghcr.io/YOUR_ORG/novotron
export DEPLOY_HOST=deploy@YOUR_SERVER_IP
export DEPLOY_PATH=/opt/novotron
export DEPLOY_HEALTH_URL=https://YOUR_DOMAIN/readyz
make deploy
```

`make deploy` builds `api`, `worker`, and `migrate` images, pushes them when a
registry is configured, syncs deploy config to the server, starts Postgres and
MinIO, runs migrations through the `migrate` image, restarts API and worker, and
checks Caddy `/readyz`. The command is idempotent; re-running it applies only
new image, migration, or compose changes.

Use a dry run to inspect commands without changing the server:

```sh
DEPLOY_DRY_RUN=true make deploy
```

## VM Baseline

Install Docker Engine with the Compose plugin, `rsync`, `curl`, and an SSH user
that can run Docker. The deployment directory defaults to `/opt/novotron`.

Firewall inbound rules:

- allow SSH from your admin IP only;
- allow HTTP `80` from the internet;
- allow HTTPS `443` from the internet;
- deny direct public access to Postgres, MinIO, Grafana, Loki, ntfy, and the API
  app port.

Keep Docker data on encrypted storage. See [Production Security
Notes](SECURITY.md) for the volume encryption baseline.

## Oracle Always Free

Recommended shape: Ampere A1 with at least 2 OCPUs and 12 GB RAM, Ubuntu LTS,
and a separate block volume for Docker data. In the VCN security list or network
security group, open only SSH, HTTP, and HTTPS. Attach the block volume before
the first deploy, mount it at `/var/lib/novotron`, and configure Docker data or
bind-mounted volumes to live there.

Oracle public IPs can change if the VM is recreated. Use a reserved public IP
for pilot environments so DNS and Caddy certificates remain stable.

## Hetzner

Recommended shape: CAX or CPX with 2 vCPU and 4-8 GB RAM for a single pilot
outlet, with a Hetzner Volume for durable Docker data. Use a Hetzner Cloud
Firewall with inbound SSH from your admin IP and inbound HTTP/HTTPS from the
internet. Enable provider snapshots, but treat them as convenience only; WAL-G
and MinIO off-server replication remain the recovery source of truth.

## Release Workflow

`.github/workflows/release.yml` deploys on a published GitHub release or manual
dispatch. Configure these repository secrets:

- `NOVOTRON_PROD_ENV`: the full contents of the private `deploy/prod.env`;
- `NOVOTRON_DEPLOY_HOST`: SSH target such as `deploy@203.0.113.10`;
- `NOVOTRON_SSH_PRIVATE_KEY`: private key for the deploy user.

Recommended repository variables:

- `NOVOTRON_DEPLOY_PATH`: defaults to `/opt/novotron`;
- `NOVOTRON_DEPLOY_HEALTH_URL`: `https://YOUR_DOMAIN/readyz`;
- `NOVOTRON_DEPLOY_HEALTH_INSECURE`: set `true` only for temporary localhost
  certificate checks.

The workflow pushes images to GitHub Container Registry under
`ghcr.io/<owner>/novotron`. The server must be able to pull those images, either
because the package is public or because Docker is logged in with a deploy token.

## Migrations

Migrations run through the production `migrate` image using the admin
`PROD_DATABASE_URL`. The app and worker use restricted database roles. A failed
migration stops the deployment before API restart.

Manual status check:

```sh
PROD_ENV_FILE=deploy/prod.env docker compose -f deploy/docker-compose.prod.yml --env-file deploy/prod.env run --rm --no-deps migrate status
```

## Demo Seed

For sales demos and full-loop smoke tests, seed a deterministic demo tenant
after migrations:

```sh
make seed-demo
```

The command requires an admin `DATABASE_URL`. It creates the demo organization,
outlet, owner login, paired device, staff PINs, menu, shifts, realistic bills,
sync evidence, leakage alerts, a completed manager task, daily digest, and sent
digest notification. It is idempotent for repeated demo refreshes.

## Health Checks

After deployment:

```sh
curl -fsS https://YOUR_DOMAIN/readyz
curl -fsS https://YOUR_DOMAIN/healthz
docker compose -f deploy/docker-compose.prod.yml --env-file deploy/prod.env ps
```

Run `make restore-test` after the first production backup and keep the evidence
with the launch checklist. Backup and restore procedures are in
[Backup and Restore Runbook](backup/README.md).
