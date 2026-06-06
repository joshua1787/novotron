# Production Security Notes

## Secrets

- Keep runtime secrets in the deployment host environment file or Docker secrets.
- Commit only `deploy/.env.example`; never commit `deploy/.env`, `.env`, keys, or PEM files.
- Rotate all example values before a live pilot: database passwords, MinIO keys, JWT secret, GlitchTip secret, Razorpay webhook secret, WhatsApp token, and any AI provider key.
- Run `make gitleaks` before every release branch and rely on the CI secret-scan gate.

## Encrypted Data Volumes

Novotron stores durable data in Postgres, MinIO, Loki/Grafana, Uptime Kuma, and backup volumes. On a production VPS, place Docker data under an encrypted block device before the first `make deploy`.

Recommended Linux baseline:

1. Create a provider-encrypted disk or attach a dedicated block volume.
2. If provider encryption is unavailable, initialize LUKS on the volume with `cryptsetup luksFormat`.
3. Open it as `/dev/mapper/novotron-data`, create an ext4 filesystem, and mount it at `/var/lib/novotron`.
4. Set Docker volume bind paths or the Docker data root to live under `/var/lib/novotron`.
5. Store the LUKS recovery key outside the server, in a password manager controlled by the owner.

Backups must still go off-server. Disk encryption protects data at rest on the VPS; it does not replace WAL-G, MinIO replication, or restore testing.

## DPDP Controls

Staff privacy workflows are documented in [DPDP Controls](../docs/DPDP_CONTROLS.md). Run migrations before production use so staff PII export, owner-requested erasure, and retention anonymization are available.

## Reserved Ports

Do not bind Novotron services to local ports `8080` or `8081`. The API default is `8090`; production traffic should enter through Caddy on `80` and `443`.
