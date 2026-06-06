#!/usr/bin/env sh
set -eu

ROOT_DIR="${ROOT_DIR:-$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)}"
cd "$ROOT_DIR"

PROD_COMPOSE_FILE="${PROD_COMPOSE_FILE:-deploy/docker-compose.prod.yml}"
PROD_ENV_FILE="${PROD_ENV_FILE:-deploy/prod.env}"
COMPOSE_PROJECT_NAME="${COMPOSE_PROJECT_NAME:-novotron}"
DEPLOY_HOST="${DEPLOY_HOST:-}"
DEPLOY_PATH="${DEPLOY_PATH:-/opt/novotron}"
DEPLOY_WAIT_TIMEOUT="${DEPLOY_WAIT_TIMEOUT:-240}"
DEPLOY_DRY_RUN="${DEPLOY_DRY_RUN:-false}"
ALLOW_EXAMPLE_ENV="${ALLOW_EXAMPLE_ENV:-false}"
NOVOTRON_REGISTRY="${NOVOTRON_REGISTRY:-${CONTAINER_REGISTRY:-}}"
IMAGE_TAG="${IMAGE_TAG:-$(git rev-parse --short HEAD 2>/dev/null || date +%Y%m%d%H%M%S)}"
DEPLOY_HEALTH_URL="${DEPLOY_HEALTH_URL:-}"
DEPLOY_HEALTH_INSECURE="${DEPLOY_HEALTH_INSECURE:-auto}"

if [ "$NOVOTRON_REGISTRY" != "" ]; then
	NOVOTRON_API_IMAGE="${NOVOTRON_API_IMAGE:-$NOVOTRON_REGISTRY/api:$IMAGE_TAG}"
	NOVOTRON_WORKER_IMAGE="${NOVOTRON_WORKER_IMAGE:-$NOVOTRON_REGISTRY/worker:$IMAGE_TAG}"
	NOVOTRON_MIGRATE_IMAGE="${NOVOTRON_MIGRATE_IMAGE:-$NOVOTRON_REGISTRY/migrate:$IMAGE_TAG}"
else
	NOVOTRON_API_IMAGE="${NOVOTRON_API_IMAGE:-novotron/api:$IMAGE_TAG}"
	NOVOTRON_WORKER_IMAGE="${NOVOTRON_WORKER_IMAGE:-novotron/worker:$IMAGE_TAG}"
	NOVOTRON_MIGRATE_IMAGE="${NOVOTRON_MIGRATE_IMAGE:-novotron/migrate:$IMAGE_TAG}"
fi

export COMPOSE_PROJECT_NAME
export NOVOTRON_API_IMAGE
export NOVOTRON_WORKER_IMAGE
export NOVOTRON_MIGRATE_IMAGE

log() {
	printf '%s\n' "$*"
}

fail() {
	printf 'deploy-prod: %s\n' "$*" >&2
	exit 1
}

run() {
	printf '+'
	for arg in "$@"; do
		printf ' %s' "$arg"
	done
	printf '\n'
	if [ "$DEPLOY_DRY_RUN" != "true" ]; then
		"$@"
	fi
}

run_sh() {
	printf '+ %s\n' "$*"
	if [ "$DEPLOY_DRY_RUN" != "true" ]; then
		sh -c "$*"
	fi
}

sq() {
	printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")"
}

compose() {
	docker compose -p "$COMPOSE_PROJECT_NAME" -f "$PROD_COMPOSE_FILE" --env-file "$PROD_ENV_FILE" "$@"
}

compose_run() {
	printf '+ docker compose'
	for arg in -p "$COMPOSE_PROJECT_NAME" -f "$PROD_COMPOSE_FILE" --env-file "$PROD_ENV_FILE" "$@"; do
		printf ' %s' "$arg"
	done
	printf '\n'
	if [ "$DEPLOY_DRY_RUN" != "true" ]; then
		compose "$@"
	fi
}

ensure_inputs() {
	[ -f "$PROD_COMPOSE_FILE" ] || fail "missing compose file: $PROD_COMPOSE_FILE"
	[ -f "$PROD_ENV_FILE" ] || fail "missing production env file: $PROD_ENV_FILE"

	case "$PROD_ENV_FILE" in
		*.example|*example*)
			if [ "$ALLOW_EXAMPLE_ENV" != "true" ]; then
				fail "refusing to deploy with example env file; copy deploy/prod.env.example to deploy/prod.env and rotate secrets"
			fi
			;;
	esac

	if [ "$DEPLOY_HOST" != "" ] && [ "$NOVOTRON_REGISTRY" = "" ]; then
		fail "remote deploy requires NOVOTRON_REGISTRY or CONTAINER_REGISTRY so the server can pull images"
	fi
}

build_images() {
	log "Building production images as:"
	log "  api:     $NOVOTRON_API_IMAGE"
	log "  worker:  $NOVOTRON_WORKER_IMAGE"
	log "  migrate: $NOVOTRON_MIGRATE_IMAGE"
	compose_run config >/dev/null
	compose_run build migrate api worker

	if [ "$NOVOTRON_REGISTRY" != "" ]; then
		compose_run push migrate api worker
	fi
}

default_health_url() {
	if [ "$DEPLOY_HEALTH_URL" != "" ]; then
		return
	fi

	domain="$(sed -n 's/^CADDY_DOMAIN=//p' "$PROD_ENV_FILE" | tail -n 1)"
	if [ "$domain" = "" ]; then
		domain="localhost"
	fi
	DEPLOY_HEALTH_URL="https://$domain/readyz"
}

check_health() {
	default_health_url
	if [ "$DEPLOY_HEALTH_URL" = "" ]; then
		return
	fi

	case "$DEPLOY_HEALTH_INSECURE:$DEPLOY_HEALTH_URL" in
		true:*|auto:https://localhost/*|auto:https://127.0.0.1/*)
			run curl -k -fsS --max-time 20 "$DEPLOY_HEALTH_URL"
			;;
		*)
			run curl -fsS --max-time 20 "$DEPLOY_HEALTH_URL"
			;;
	esac
}

deploy_local() {
	compose_run up -d --no-build --wait --wait-timeout "$DEPLOY_WAIT_TIMEOUT" postgres minio minio-init
	compose_run run --rm --no-deps migrate
	compose_run up -d --no-build --no-deps --wait --wait-timeout "$DEPLOY_WAIT_TIMEOUT" api
	compose_run up -d --no-build --no-deps worker
	compose_run up -d --no-build --wait --wait-timeout "$DEPLOY_WAIT_TIMEOUT" ntfy caddy loki promtail grafana uptime-kuma
	compose_run ps
	check_health
}

remote_run() {
	remote_root="$(sq "$DEPLOY_PATH")"
	printf '+ ssh %s cd %s && %s\n' "$DEPLOY_HOST" "$remote_root" "$*"
	if [ "$DEPLOY_DRY_RUN" != "true" ]; then
		ssh "$DEPLOY_HOST" "cd $remote_root && $*"
	fi
}

remote_compose() {
	printf 'COMPOSE_PROJECT_NAME=%s NOVOTRON_API_IMAGE=%s NOVOTRON_WORKER_IMAGE=%s NOVOTRON_MIGRATE_IMAGE=%s docker compose -p %s -f %s --env-file %s' \
		"$(sq "$COMPOSE_PROJECT_NAME")" \
		"$(sq "$NOVOTRON_API_IMAGE")" \
		"$(sq "$NOVOTRON_WORKER_IMAGE")" \
		"$(sq "$NOVOTRON_MIGRATE_IMAGE")" \
		"$(sq "$COMPOSE_PROJECT_NAME")" \
		"$(sq "$PROD_COMPOSE_FILE")" \
		"$(sq "$PROD_ENV_FILE")"
}

sync_remote_files() {
	env_dir="$(dirname "$PROD_ENV_FILE")"
	run ssh "$DEPLOY_HOST" "mkdir -p $(sq "$DEPLOY_PATH/deploy") $(sq "$DEPLOY_PATH/$env_dir")"
	run rsync -az --delete --exclude prod.env --exclude '*.local.env' --exclude '.env*' deploy/ "$DEPLOY_HOST:$DEPLOY_PATH/deploy/"
	run rsync -az "$PROD_ENV_FILE" "$DEPLOY_HOST:$DEPLOY_PATH/$PROD_ENV_FILE"
}

deploy_remote() {
	sync_remote_files
	rc="$(remote_compose)"
	remote_run "$rc config >/dev/null"
	remote_run "$rc pull migrate api worker"
	remote_run "$rc up -d --no-build --wait --wait-timeout $(sq "$DEPLOY_WAIT_TIMEOUT") postgres minio minio-init"
	remote_run "$rc run --rm --no-deps migrate"
	remote_run "$rc up -d --no-build --no-deps --wait --wait-timeout $(sq "$DEPLOY_WAIT_TIMEOUT") api"
	remote_run "$rc up -d --no-build --no-deps worker"
	remote_run "$rc up -d --no-build --wait --wait-timeout $(sq "$DEPLOY_WAIT_TIMEOUT") ntfy caddy loki promtail grafana uptime-kuma"
	remote_run "$rc ps"
	check_health
}

ensure_inputs
build_images

if [ "$DEPLOY_HOST" = "" ]; then
	deploy_local
else
	deploy_remote
fi

log "Deploy complete for tag $IMAGE_TAG"
