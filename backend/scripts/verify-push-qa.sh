#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.."
root=$PWD
: "${AWG_PUSH_QA_PYTHON_IMAGE:?Set to the local project Airflow image containing boto3 and pymongo}"
seaweed=${AWG_PUSH_QA_SEAWEED_IMAGE:-chrislusf/seaweedfs:latest}
mongo=${AWG_PUSH_QA_MONGO_IMAGE:-mongo:7}
project="awg-push-qa-$(date +%s)-$$"
qa=$(mktemp -d "${TMPDIR:-/tmp}/$project.XXXXXX")
cleanup() {
  rc=$?
  docker stop -t 5 "$project-mongo" "$project-seaweed" >/dev/null 2>&1 || true
  if docker network inspect "$project" >/dev/null 2>&1; then docker network rm "$project" >/dev/null || rc=1; fi
  rm -f -- "$qa/pushqa.test" "$qa/mongoqa.test"
  rmdir -- "$qa" || rc=1
  if [[ -n $(docker ps -aq --filter "label=org.awg.qa=$project") ]]; then rc=1; fi
  exit "$rc"
}
trap cleanup EXIT

for image in "$AWG_PUSH_QA_PYTHON_IMAGE" "$seaweed" "$mongo" golang:1.27.4; do
  docker image inspect "$image" >/dev/null
done

docker run --rm --label "org.awg.qa=$project" -e GOTOOLCHAIN=local -e GOMAXPROCS=3 \
  --mount "type=bind,src=$root/backend,dst=/src,readonly" \
  --mount "type=bind,src=$qa,dst=/qa" -w /src golang:1.27.4 sh -ec '
    go test -mod=readonly -count=1 ./...
    go vet -mod=readonly ./...
    go test -mod=readonly -tags=pushqa -c -o /qa/pushqa.test .
    go test -mod=readonly -tags=integration -c -o /qa/mongoqa.test ./internal/mongostore
  '

docker network create --internal --label "org.awg.qa=$project" "$project" >/dev/null
docker run -d --rm --network "$project" --network-alias mongo --label "org.awg.qa=$project" \
  --name "$project-mongo" --tmpfs /data/db:size=400m,mode=1777 --tmpfs /data/configdb:size=32m,mode=1777 "$mongo" >/dev/null
docker run -d --rm --network "$project" --network-alias seaweed --label "org.awg.qa=$project" \
  --name "$project-seaweed" --tmpfs /data:size=160m,mode=1777 "$seaweed" \
  server -ip=seaweed -s3 -dir=/data -master.volumeSizeLimitMB=16 -volume.max=4 >/dev/null

docker run --rm --network "$project" --label "org.awg.qa=$project" --user 0:0 \
  -e PYTHONDONTWRITEBYTECODE=1 -e PYTHONPATH=/src/etl -e MONGO_URI=mongodb://mongo:27017 \
  -e SEAWEED_S3_URL=http://seaweed:8333 --mount "type=bind,src=$root,dst=/src,readonly" \
  --entrypoint sh "$AWG_PUSH_QA_PYTHON_IMAGE" -ec '
    cd /src
    python -m unittest discover -s etl/tests -p test_push_provenance.py
    python backend/testdata/push_fixture.py
  '
for suite in pushqa mongoqa; do
  docker run --rm --network "$project" --label "org.awg.qa=$project" \
    -e AWG_TEST_MONGO_URI=mongodb://mongo:27017 \
    --mount "type=bind,src=$qa,dst=/qa,readonly" --mount "type=bind,src=$root/backend,dst=/src,readonly" \
    -w /src --entrypoint "/qa/$suite.test" golang:1.27.4 -test.v -test.count=1
done
printf 'Push fixture passed. No real provider or external ingestion used.\n'
