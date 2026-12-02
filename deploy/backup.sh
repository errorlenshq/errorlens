#!/bin/sh
# ErrorLens database backups, run by the "backup" service in docker-compose.yml (postgres:17-alpine image).
#
#   docker compose -f deploy/docker-compose.yml --profile backup up -d     # daily backups
#   docker compose -f deploy/docker-compose.yml run --rm backup now        # one backup right away
#
# Every day at BACKUP_HOUR (UTC) it writes /backups/errorlens-<time>.dump (pg_dump custom format, compressed),
# keeps the newest BACKUP_KEEP files, and when BACKUP_S3_URL is set also uploads each dump to S3-compatible
# storage (AWS S3, Cloudflare R2, Backblaze B2, MinIO, ...). Restore: see docs/self-hosting.
set -eu

: "${BACKUP_HOUR:=3}"
: "${BACKUP_KEEP:=14}"
: "${BACKUP_S3_URL:=}"     # https://<endpoint>/<bucket>[/<prefix>]
: "${BACKUP_S3_REGION:=auto}"

log() { echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) backup: $*"; }

backup() {
	name="errorlens-$(date -u +%Y%m%dT%H%M%SZ).dump"
	tmp="/backups/.$name.partial"
	log "dumping to /backups/$name"
	if ! pg_dump --format=custom --compress=6 --no-owner --file="$tmp"; then
		rm -f "$tmp"
		log "FAILED: pg_dump"
		return 1
	fi
	mv "$tmp" "/backups/$name"
	log "done: $(du -h "/backups/$name" | cut -f1)"

	# keep the newest BACKUP_KEEP dumps
	ls -1t /backups/errorlens-*.dump 2>/dev/null | tail -n +"$((BACKUP_KEEP + 1))" | while read -r old; do
		log "removing $old"
		rm -f "$old"
	done

	if [ -n "$BACKUP_S3_URL" ]; then
		command -v curl >/dev/null 2>&1 || apk add --no-cache curl >/dev/null
		log "uploading to ${BACKUP_S3_URL%/}/$name"
		# --aws-sigv4 signs the request like the AWS SDKs do; works with any S3-compatible storage
		if ! curl --fail --silent --show-error --retry 3 \
			--aws-sigv4 "aws:amz:${BACKUP_S3_REGION}:s3" \
			--user "${BACKUP_S3_ACCESS_KEY_ID}:${BACKUP_S3_SECRET_ACCESS_KEY}" \
			-H "x-amz-content-sha256: UNSIGNED-PAYLOAD" \
			--upload-file "/backups/$name" "${BACKUP_S3_URL%/}/$name"; then
			log "FAILED: upload (the dump is kept in /backups)"
			return 1
		fi
		log "uploaded"
	fi
}

if [ "${1:-}" = "now" ]; then
	backup
	exit $?
fi

log "daily at ${BACKUP_HOUR}:00 UTC, keeping ${BACKUP_KEEP}${BACKUP_S3_URL:+, uploading to S3}"
while true; do
	now=$(date -u +%s)
	next=$(date -u -d "$(date -u +%Y-%m-%d) ${BACKUP_HOUR}:00:00" +%s 2>/dev/null || echo 0)
	[ "$next" -le "$now" ] && next=$((next + 86400))
	sleep $((next - now))
	backup || true
done
