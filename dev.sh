#!/bin/sh
# Runs the API against the local Postgres and SeaweedFS S3 (docker compose -f docker-compose.dev.yml up -d).
# Login codes are printed in this terminal because SMTP is not configured.
# Cookies on localhost ignore the port, so the apps running locally see this session too.
cd "$(dirname "$0")/api"
export DATABASE_URL=postgres://accounts:accounts@127.0.0.1:5436/accounts
export S3_ENDPOINT=127.0.0.1:8335 S3_ACCESS_KEY=accounts S3_SECRET_KEY=accounts-dev-secret
export S3_BUCKET=accounts S3_USE_SSL=false S3_REGION=us-east-1 S3_CREATE_BUCKET=true
export ADDR=127.0.0.1:8092 INTERNAL_ADDR=127.0.0.1:8093 INTERNAL_TOKEN=dev-internal-token
export PUBLIC_URL=http://localhost:8092
# The apps' local web servers (Cotinha 5173, Games Night 5175) may call this API from the browser.
export ALLOWED_ORIGINS=http://localhost:5173,http://localhost:5175
exec go run . "$@"
