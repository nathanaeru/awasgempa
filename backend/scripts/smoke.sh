#!/usr/bin/env bash
set -euo pipefail
base="${1:?usage: bash backend/scripts/smoke.sh http://127.0.0.1:PORT}"
[[ "$base" =~ ^http://127[.]0[.]0[.]1:[0-9]+$ ]] || { printf '%s\n' 'Only an isolated loopback QA target is supported.' >&2; exit 64; }
scratch=$(mktemp -d "${TMPDIR:-$HOME}/awg-smoke.XXXXXXXX")
trap 'rm -f -- "$scratch/body" "$scratch/headers"; rmdir -- "$scratch"' EXIT
from=2025-12-31T17:00:00Z
to=2026-01-03T00:00:00Z
p="$base/api/v1"
window=(--data-urlencode "from=$from" --data-urlencode "to=$to")
get() { curl -fsS --max-time 5 "$@"; }
status() {
  local expected="$1" code="$2" actual
  shift 2
  actual=$(curl -sS --max-time 5 -D "$scratch/headers" -o "$scratch/body" -w '%{http_code}' "$@")
  [[ "$actual" == "$expected" ]] || { printf 'want HTTP %s, got %s\n' "$expected" "$actual" >&2; return 1; }
  jq -e --arg code "$code" '(.error.code == $code) and (.request_id | type == "string" and length > 0)' "$scratch/body" >/dev/null
}
get "$base/health" | jq -e '.status == "ok"' >/dev/null
get "$base/ready" | jq -e '.status == "ready"' >/dev/null
get "$p/capabilities" | jq -e '(.data.region_filter == true and .data.location_notifications == false and .data.analytics_timezone == "Asia/Jakarta")' >/dev/null
get "$p/regions" | jq -e '([.data[].id] == ["demo-province"]) and (.meta.available == true) and (.meta.version == "fixture-v1")' >/dev/null
first=$(get -G "$p/earthquakes" "${window[@]}" --data-urlencode limit=2)
jq -e '([.data[].event_id] == ["demo-c","demo-b"]) and (.meta.next_cursor|type == "string")' <<<"$first" >/dev/null
cursor=$(jq -er .meta.next_cursor <<<"$first")
get -G "$p/earthquakes" --data-urlencode limit=2 --data-urlencode "cursor=$cursor" | jq -e '([.data[].event_id] == ["demo-a"]) and .meta.next_cursor == null' >/dev/null
get "$p/earthquakes/demo-a" | jq -e '.data.location.coordinates == [106.82,-6.18] and .data.source_note == null and .data.datetime == "2025-12-31T17:00:00.000Z"' >/dev/null
get -G "$p/earthquakes/nearby" "${window[@]}" --data-urlencode lat=-6.18 --data-urlencode lon=106.82 --data-urlencode radius_km=5 | jq -e '([.data[].event_id] == ["demo-a","demo-b"]) and .data[0].distance_m == 0 and (.data[1].distance_m > 3000 and .data[1].distance_m < 3600)' >/dev/null
get -G "$p/analytics/summary" "${window[@]}" | jq -e '[.data.count,.data.average_magnitude,.data.max_magnitude] == [3,5,6]' >/dev/null
get -G "$p/analytics/trends" "${window[@]}" --data-urlencode bucket=day | jq -e '[.data[] | [.bucket_start,.count,.average_magnitude,.max_magnitude]] == [["2026-01-01T00:00:00+07:00",2,4.5,5],["2026-01-02T00:00:00+07:00",1,6,6],["2026-01-03T00:00:00+07:00",0,null,null]]' >/dev/null
get -G "$p/earthquakes" "${window[@]}" --data-urlencode region_id=demo-province --data-urlencode bbox=106,-7,107,-6 | jq -e '[.data[].event_id] == ["demo-b","demo-a"]' >/dev/null
get -G "$p/earthquakes" "${window[@]}" --data-urlencode min_magnitude=9 | jq -e '.data == [] and .meta.next_cursor == null' >/dev/null
status 400 invalid_query -G "$p/earthquakes" --data-urlencode "from=$from"
get -G "$p/earthquakes" --data-urlencode from=2026-01-01T00:00:00+07:00 --data-urlencode "to=$to" | jq -e '.meta.from == "2025-12-31T17:00:00.000Z" and ([.data[].event_id] == ["demo-c","demo-b","demo-a"])' >/dev/null
status 400 invalid_query -G "$p/earthquakes" --data-urlencode from=2026-01-02T00:00:00+24:00 --data-urlencode "to=$to"
status 400 invalid_query -G "$p/earthquakes" --data-urlencode "from=$from" --data-urlencode to=2026-01-02T00:00:00-07:60
status 400 invalid_query -G "$p/earthquakes" --data-urlencode limit=1 --data-urlencode limit=2
status 400 invalid_cursor -G "$p/earthquakes" --data-urlencode "cursor=$cursor" --data-urlencode min_magnitude=1
status 400 unknown_region -G "$p/earthquakes" --data-urlencode region_id=not-found
status 404 not_found "$p/earthquakes/nonexistent"
status 405 method_not_allowed -X POST "$p/earthquakes"
grep -Eiq '^allow:.*GET' "$scratch/headers"
status 503 notifications_disabled -X PUT "$p/me/devices/41db6a32-8036-4444-81f6-bbeb806a8d6c"
get -D "$scratch/headers" -H 'Origin: http://localhost:5173' "$p/capabilities" >/dev/null
grep -Eiq '^access-control-allow-origin: http://localhost:5173' "$scratch/headers"
grep -Eiq '^cache-control: no-store' "$scratch/headers"
grep -Eiq '^x-request-id: .+' "$scratch/headers"
get -D "$scratch/headers" -H 'Origin: https://other.example' "$p/capabilities" >/dev/null
if grep -Eiq '^access-control-allow-origin:' "$scratch/headers"; then printf '%s\n' 'unexpected CORS approval' >&2; exit 1; fi
printf '%s\n' 'HTTP smoke: paging, detail, spatial, analytics, errors, feature gates and CORS passed.'
