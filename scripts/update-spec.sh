#!/usr/bin/env bash
# Regenerate the embedded public OpenAPI snapshot.
#
# Usage:
#   scripts/update-spec.sh                 # build from the platform repo (../../apps/api)
#   scripts/update-spec.sh https://api.wazzapi.com
#
# The platform repo is the source of truth. Use a URL only to match a
# deployed engine.
set -euo pipefail

cd "$(dirname "$0")/.."
target="internal/spec/openapi.json"

if [[ $# -ge 1 ]]; then
	curl -fsSL "${1%/}/api/v1/openapi.json" -o "$target.tmp"
else
	api="$(cd ../../apps/api && pwd)"
	(cd "$api" && uv run --project . python -c '
import json, logging, sys
logging.disable(logging.CRITICAL)
from app.main import _get_public_openapi_schema
json.dump(_get_public_openapi_schema(), sys.stdout, indent=1, sort_keys=True)
') >"$target.tmp"
fi

mv "$target.tmp" "$target"
go run ./cmd/wazzapi schema status
