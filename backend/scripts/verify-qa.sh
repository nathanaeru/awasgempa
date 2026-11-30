#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname -- "${BASH_SOURCE[0]}")/../.."
COMPOSE_PROJECT_NAME="awsgempa-qa-$(date +%s)-$$"
export COMPOSE_PROJECT_NAME
qa() { docker compose -p "$COMPOSE_PROJECT_NAME" -f backend/compose.qa.yml "$@"; }
trap 'qa down --remove-orphans' EXIT
qa config --quiet
qa up -d --wait --wait-timeout 75 mongo
qa build api
qa up -d api
port=$(qa port api 8000)
[[ "$port" =~ ^127[.]0[.]0[.]1:[0-9]+$ ]]
base="http://$port"
for ((attempt = 0; attempt < 40; attempt++)); do
  if curl -fsS --max-time 2 "$base/health" >/dev/null 2>&1; then break; fi
  sleep 1
done
curl -fsS --max-time 3 "$base/health" | jq -e '.status == "ok"' >/dev/null
[[ "$(curl -sS --max-time 3 -o /dev/null -w '%{http_code}' "$base/ready")" == 503 ]]
qa run --rm --no-deps api migrate
qa run --rm --no-deps api migrate
qa exec -T mongo mongosh --quiet /fixtures/seed.js
qa exec -T mongo mongosh --quiet /fixtures/seed.js
bash backend/scripts/smoke.sh "$base"
qa run --rm test go test -mod=readonly -tags=integration -count=1 -json ./... \
  | jq -s -e '
    [ .[] | select(.Test? and (.Test | startswith("TestIntegration"))) ] as $t
    | ([$t[] | select(.Action == "pass") | .Test] | unique) as $passed
    | ["TestIntegrationSchemaAndReadiness","TestIntegrationEarthquakeListAndDetail","TestIntegrationNearbyAndRegions","TestIntegrationAnalytics"] as $required
    | if (($required - $passed) | length) == 0 and ([$t[] | select(.Action == "skip" or .Action == "fail")] | length) == 0
      then {integration_passed: $passed} else error("required integration suites did not all pass") end'
qa stop mongo
[[ "$(curl -sS --max-time 4 -o /dev/null -w '%{http_code}' "$base/api/v1/earthquakes/demo-a")" == 503 ]]
curl -fsS --max-time 3 "$base/health" | jq -e '.status == "ok"' >/dev/null
[[ "$(curl -sS --max-time 3 -o /dev/null -w '%{http_code}' "$base/ready")" == 503 ]]
printf '%s\n' 'Verified: explicit migration, repeatable seed, isolated runtime smoke, Mongo suites, outage behavior.'
