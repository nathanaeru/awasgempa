import os
import re
import hashlib
import requests
import json
import boto3
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
from pymongo import MongoClient, UpdateOne
from pymongo.errors import DuplicateKeyError

MONGO_URI = os.getenv("MONGO_URI", "mongodb://admin:password123@mongodb:27017")
SEAWEED_S3_URL = os.getenv("SEAWEED_S3_URL", "http://seaweedfs:8333")
BMKG_API_URLS = [
    "https://data.bmkg.go.id/DataMKG/TEWS/gempaterkini.json",
    "https://data.bmkg.go.id/DataMKG/TEWS/gempadirasakan.json",
]

PUSH_DAG_ID = "bmkg_earthquake_etl"
CONTROL_ID = "web_push"
RAW_BUCKET = "raw-earthquakes"
INTERVAL_WINDOW = timedelta(minutes=15)
ELIGIBILITY_WINDOW = timedelta(minutes=30)
_STRICT_TIME = re.compile(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:Z|[+-]\d{2}:\d{2})")


class PushProvenanceError(Exception):
    """Enabled push provenance is ambiguous or invalid: fail closed."""


@dataclass(frozen=True)
class ScheduledRun:
    dag_id: str
    run_id: str
    run_type: str
    interval_end: datetime


@dataclass(frozen=True)
class PushPlan:
    generation: str
    run_key: str
    cutoff: datetime
    fetched_at: datetime
    candidates: bool


@dataclass(frozen=True)
class _Stage:
    generation: str
    fetched_at: datetime
    raw: dict
    digest: str


def _utcnow():
    return datetime.now(timezone.utc)


def _to_utc(dt):
    if dt.tzinfo is None or dt.utcoffset() is None:
        return dt.replace(tzinfo=timezone.utc)
    return dt.astimezone(timezone.utc)


def _ms(dt):
    """UTC, truncated to BSON millisecond precision."""
    u = _to_utc(dt)
    return u.replace(microsecond=u.microsecond // 1000 * 1000)


def _iso(dt):
    u = _ms(dt)
    return u.strftime("%Y-%m-%dT%H:%M:%S") + ".%03dZ" % (u.microsecond // 1000)


def _parse_iso(value):
    if not isinstance(value, str):
        raise PushProvenanceError("bad timestamp in stage")
    try:
        return datetime.strptime(value, "%Y-%m-%dT%H:%M:%S.%fZ").replace(
            tzinfo=timezone.utc
        )
    except ValueError as exc:
        raise PushProvenanceError("bad timestamp in stage") from exc


def parse_strict_bmkg_time(value):
    """Offset-aware ISO-8601 (seconds precision) -> aware UTC datetime, else None."""
    if not isinstance(value, str) or not _STRICT_TIME.fullmatch(value):
        return None
    try:
        parsed = datetime.fromisoformat(value[:-1] + "+00:00" if value.endswith("Z") else value)
    except ValueError:
        return None
    if parsed.tzinfo is None or parsed.utcoffset() is None:
        return None
    return parsed.astimezone(timezone.utc)


def compute_run_key(dag_id, run_id):
    return hashlib.sha256(f"{dag_id}\n{run_id}".encode("utf-8")).hexdigest()


def _is_simulation(item):
    flags = {"simulasi", "simulation", "simulated", "is_simulation", "test", "is_test"}
    for k, v in item.items():
        if str(k).lower() in flags and v not in (False, None, "", 0, "0", "false", "False"):
            return True
    text = " ".join(str(item.get(k, "")) for k in ("Wilayah", "Potensi", "Dirasakan")).lower()
    return any(w in text for w in ("simulasi", "simulation", "latihan"))


def build_push_candidate(item, plan):
    """Candidacy only; independent from regular catalogue storage."""
    try:
        if plan is None or not plan.candidates or _is_simulation(item):
            return None
        occurred = parse_strict_bmkg_time(item.get("DateTime"))
        if occurred is None:
            return None
        if not (plan.cutoff < occurred <= plan.fetched_at):
            return None
        if plan.fetched_at - occurred > ELIGIBILITY_WINDOW:
            return None
        return {
            "version": 1,
            "generation": plan.generation,
            "run_key": plan.run_key,
            "occurred_at": occurred,
            "expires_at": occurred + ELIGIBILITY_WINDOW,
        }
    except Exception:
        return None


def get_s3_client():
    return boto3.client(
        "s3",
        endpoint_url=SEAWEED_S3_URL,
        aws_access_key_id="any",
        aws_secret_access_key="any",
        region_name="us-east-1",
    )


def generate_event_id(datetime_str, coordinates_str):
    clean_dt = (
        datetime_str.replace("-", "")
        .replace(":", "")
        .replace("T", "")
        .replace("+00:00", "")
        .replace("Z", "")
    )
    clean_coords = coordinates_str.replace(",", "_")
    return f"{clean_dt}_{clean_coords}"


def extract_from_bmkg():
    gempa_all = []
    for url in BMKG_API_URLS:
        response = requests.get(
            url,
            headers={
                "User-Agent": "Mozilla/5.0 (compatible; AwasGempa/1.0)",
                "Accept": "application/json",
            },
            timeout=10,
        )
        response.raise_for_status()
        gempa_all.extend(response.json().get("Infogempa", {}).get("gempa", []))
    return {"Infogempa": {"gempa": gempa_all}}


def stage_to_seaweedfs(s3_client, raw_data):
    bucket_name = "raw-earthquakes"
    try:
        s3_client.create_bucket(Bucket=bucket_name)
    except Exception:
        pass

    timestamp = datetime.now(timezone.utc).strftime("%Y%m%d_%H%M%S")
    object_key = f"raw_bmkg_{timestamp}.json"

    s3_client.put_object(
        Bucket=bucket_name,
        Key=object_key,
        Body=json.dumps(raw_data),
        ContentType="application/json",
    )
    return object_key


def transform_and_load(raw_data, client=None, db=None, push=None):
    if db is None:
        client = client or MongoClient(MONGO_URI)
        db = client["earthquake_db"]
    collection = db["earthquakes"]

    gempa_list = raw_data.get("Infogempa", {}).get("gempa", [])
    operations = {}

    for item in gempa_list:
        coordinates_raw = item.get("Coordinates", "0,0").split(",")
        lat = float(coordinates_raw[0])
        lng = float(coordinates_raw[1])

        dt_str = item.get("DateTime", "")
        coords_str = item.get("Coordinates", "0,0")
        event_id = generate_event_id(dt_str, coords_str)

        # Duplikat (antar sumber / dalam satu sumber): ambil yang pertama
        if event_id in operations:
            continue

        try:
            dt_obj = datetime.fromisoformat(dt_str)
        except Exception:
            dt_obj = datetime.now(timezone.utc)

        # Ambil Potensi atau fallback ke Dirasakan
        potential_val = item.get("Potensi", item.get("Dirasakan", "Data BMKG"))

        document = {
            "event_id": event_id,
            "datetime": dt_obj,
            "magnitude": float(item.get("Magnitude", 0)),
            "depth_km": float(item.get("Kedalaman", "0").replace(" km", "").strip()),
            "region": item.get("Wilayah", ""),
            "potential": potential_val,
            "location": {"type": "Point", "coordinates": [lng, lat]},
            "created_at": datetime.now(timezone.utc),
        }

        if push is not None:
            candidate = build_push_candidate(item, push)
            if candidate is not None:
                document["push_candidate"] = candidate

        operations[event_id] = UpdateOne(
            {"event_id": event_id}, {"$setOnInsert": document}, upsert=True
        )

    if operations:
        collection.bulk_write(list(operations.values()), ordered=False)


def _valid_context(ctx):
    return (
        isinstance(ctx, ScheduledRun)
        and ctx.dag_id == PUSH_DAG_ID
        and ctx.run_type == "scheduled"
        and isinstance(ctx.run_id, str)
        and ctx.run_id.startswith("scheduled__")
        and isinstance(ctx.interval_end, datetime)
        and ctx.interval_end.tzinfo is not None
        and ctx.interval_end.utcoffset() is not None
    )


def _open_gate(scheduled, env, mongo_client):
    """Return (client, db, control) only when every opt-in condition holds."""
    if env.get("AWG_PUSH_INGEST") != "on" or not _valid_context(scheduled):
        return None
    client = mongo_client
    if client is None:
        uri = env.get("MONGO_URI")  # explicit operator credentials only
        if not uri:
            raise PushProvenanceError("scheduled Web Push ingestion requires MONGO_URI")
        client = MongoClient(uri)
    # Both current importers use earthquake_db; don't create a second catalogue.
    if env.get("MONGO_DB", "earthquake_db") != "earthquake_db":
        raise PushProvenanceError("Web Push ingestion must use the existing earthquake_db catalogue")
    db = client.get_database("earthquake_db")
    control = db["push_control"].find_one({"_id": CONTROL_ID})
    if not control or control.get("enabled") is not True:
        return None
    return client, db, control


def _valid_control(control):
    gen = control.get("generation")
    cutoff = control.get("cutoff_at")
    if not isinstance(gen, str) or not gen or not isinstance(cutoff, datetime):
        raise PushProvenanceError("push_control malformed")
    return gen, _to_utc(cutoff)


def _push_s3_client(env):
    url = env.get("SEAWEED_S3_URL")
    key = env.get("AWS_ACCESS_KEY_ID")
    secret = env.get("AWS_SECRET_ACCESS_KEY")
    if not (url and key and secret):
        raise PushProvenanceError("scheduled Web Push ingestion requires explicit storage configuration")
    return boto3.client(
        "s3",
        endpoint_url=url,
        aws_access_key_id=key,
        aws_secret_access_key=secret,
        region_name=env.get("AWS_DEFAULT_REGION", "us-east-1"),
    )


def _interval_current(end, ref, cutoff):
    end = _ms(end)
    return cutoff < end <= ref and ref - end <= INTERVAL_WINDOW


def _resolve_role(db, gen, cutoff, run_key, end, ref):
    """'baseline', 'candidate' or None (ingest normally, no markers)."""
    if not _interval_current(end, ref, cutoff):
        return None
    ctl = db["push_control"]
    base = {"_id": CONTROL_ID, "generation": gen, "enabled": True}
    for _ in range(2):
        c = ctl.find_one({"_id": CONTROL_ID})
        if not c or c.get("enabled") is not True or c.get("generation") != gen:
            return None
        brk = c.get("baseline_run_key")
        bend = c.get("baseline_interval_end")
        if brk is None:
            res = ctl.update_one(
                {**base, "baseline_run_key": {"$exists": False}},
                {"$set": {"baseline_run_key": run_key, "baseline_claim_interval_end": end}},
            )
            if res.matched_count == 1:
                return "baseline"
            continue  # lost the race: re-read once
        if brk == run_key:
            return "baseline"  # retry of the baseline never gets markers
        if bend is not None:
            return "candidate" if end > _ms(bend) else None
        claimed = c.get("baseline_claim_interval_end")
        if not isinstance(claimed, datetime):
            return None
        if not (_ms(claimed) + INTERVAL_WINDOW < ref and end > _ms(claimed)):
            return None
        res = ctl.update_one(
            {
                **base,
                "baseline_run_key": brk,
                "baseline_interval_end": {"$exists": False},
                "baseline_claim_interval_end": claimed,
            },
            {"$set": {"baseline_run_key": run_key, "baseline_claim_interval_end": end}},
        )
        return "baseline" if res.matched_count == 1 else None
    return None


def _err_code(exc):
    resp = getattr(exc, "response", None)
    if isinstance(resp, dict):
        return str(resp.get("Error", {}).get("Code", ""))
    return ""


def _read_stage(s3, key):
    try:
        resp = s3.get_object(Bucket=RAW_BUCKET, Key=key)
    except Exception as exc:
        if _err_code(exc) in ("NoSuchKey", "NoSuchBucket", "404", "NotFound"):
            return None
        raise PushProvenanceError("stage read failed") from exc
    try:
        body = resp["Body"].read()
        meta = {str(k).lower(): v for k, v in (resp.get("Metadata") or {}).items()}
    except Exception as exc:
        raise PushProvenanceError("stage read failed") from exc
    if not isinstance(body, bytes):
        raise PushProvenanceError("stage body invalid")
    return body, meta


def _canonical(envelope):
    return json.dumps(
        envelope, sort_keys=True, separators=(",", ":"), ensure_ascii=True
    ).encode("utf-8")


def _parse_stage(body, meta, run_key, end):
    try:
        env = json.loads(body.decode("utf-8"))
    except Exception as exc:
        raise PushProvenanceError("stage envelope unparsable") from exc
    if (
        not isinstance(env, dict)
        or env.get("version") != 1
        or env.get("run_key") != run_key
        or env.get("scheduled_interval_end") != _iso(end)
        or not isinstance(env.get("generation"), str)
        or not env.get("generation")
        or not isinstance(env.get("data"), dict)
        or _canonical(env) != body
    ):
        raise PushProvenanceError("stage envelope invalid")
    fetched_at = _parse_iso(env.get("fetched_at"))
    expected = {
        "generation": env["generation"],
        "run-key": run_key,
        "interval-end": env["scheduled_interval_end"],
        "fetched-at": env["fetched_at"],
    }
    if any(meta.get(k) != v for k, v in expected.items()):
        raise PushProvenanceError("stage metadata mismatch")
    return _Stage(env["generation"], fetched_at, env["data"], hashlib.sha256(body).hexdigest())


def _supports_if_none_match(s3):
    try:
        members = s3.meta.service_model.operation_model("PutObject").input_shape.members
        return "IfNoneMatch" in members
    except Exception:
        return False


def _conditional_put(s3, key, body, metadata):
    kwargs = dict(
        Bucket=RAW_BUCKET,
        Key=key,
        Body=body,
        ContentType="application/json",
        Metadata=metadata,
    )
    if _supports_if_none_match(s3):
        s3.put_object(IfNoneMatch="*", **kwargs)
        return
    events = getattr(getattr(s3, "meta", None), "events", None)
    if events is None or not hasattr(events, "register") or not hasattr(events, "unregister"):
        raise PushProvenanceError("conditional put unsupported; refusing to overwrite")
    applied = []
    uid = "awg-if-none-match-" + key

    def inject(params, **_):
        # Narrow: only this PutObject for this key; set before signing.
        if not (params.get("url_path", "").endswith(key) or key in params.get("url", "")):
            raise PushProvenanceError("could not bind conditional header to stage key")
        params["headers"]["If-None-Match"] = "*"
        applied.append(True)

    events.register("before-call.s3.PutObject", inject, unique_id=uid)
    try:
        s3.put_object(**kwargs)
    finally:
        events.unregister("before-call.s3.PutObject", inject, unique_id=uid)
    if not applied:
        raise PushProvenanceError("could not apply conditional header")


def _stage_new(s3, key, run_key, gen, end, fetched_at, raw):
    envelope = {
        "version": 1,
        "generation": gen,
        "run_key": run_key,
        "scheduled_interval_end": _iso(end),
        "fetched_at": _iso(fetched_at),
        "data": raw,
    }
    body = _canonical(envelope)
    meta = {
        "generation": gen,
        "run-key": run_key,
        "interval-end": envelope["scheduled_interval_end"],
        "fetched-at": envelope["fetched_at"],
    }
    try:
        s3.create_bucket(Bucket=RAW_BUCKET)
    except Exception:
        pass
    acknowledged = False
    try:
        _conditional_put(s3, key, body, meta)
        acknowledged = True
    except PushProvenanceError:
        raise
    except Exception:
        pass  # precondition failed or ambiguous: settle by exact readback
    got = _read_stage(s3, key)
    if got is None:
        raise PushProvenanceError("object absent after ambiguous write")
    if acknowledged and got[0] != body:
        raise PushProvenanceError("object differs after acknowledged conditional write")
    return got


def _ensure_receipt(db, run_key, key, stage, end):
    runs = db["push_live_runs"]
    fields = {
        "generation": stage.generation,
        "scheduled_interval_end": end,
        "fetched_at": stage.fetched_at,
        "object_key": key,
        "sha256": stage.digest,
        "state": "staged",
    }
    try:
        runs.update_one({"_id": run_key}, {"$setOnInsert": fields}, upsert=True)
    except DuplicateKeyError:
        pass
    rec = runs.find_one({"_id": run_key})
    if (
        not rec
        or rec.get("generation") != stage.generation
        or not isinstance(rec.get("scheduled_interval_end"), datetime)
        or _ms(rec["scheduled_interval_end"]) != end
        or not isinstance(rec.get("fetched_at"), datetime)
        or _ms(rec["fetched_at"]) != stage.fetched_at
        or rec.get("object_key") != key
        or rec.get("sha256") != stage.digest
        or rec.get("state") not in ("staged", "succeeded")
    ):
        raise PushProvenanceError("run receipt does not match staged bytes")


def _complete_run(db, run_key, stage, end, now):
    runs = db["push_live_runs"]
    runs.update_one(
        {
            "_id": run_key,
            "generation": stage.generation,
            "sha256": stage.digest,
            "scheduled_interval_end": end,
            "state": "staged",
        },
        {"$set": {"state": "succeeded", "completed_at": now}},
    )
    rec = runs.find_one({"_id": run_key})
    if (
        not rec
        or rec.get("state") != "succeeded"
        or rec.get("generation") != stage.generation
        or rec.get("sha256") != stage.digest
    ):
        raise PushProvenanceError("run completion not verified")


def _complete_baseline(db, gen, run_key, end):
    ctl = db["push_control"]
    ctl.update_one(
        {
            "_id": CONTROL_ID,
            "generation": gen,
            "enabled": True,
            "baseline_run_key": run_key,
            "baseline_interval_end": {"$exists": False},
        },
        {"$set": {"baseline_interval_end": end}},
    )
    c = ctl.find_one({"_id": CONTROL_ID})
    if (
        not c
        or c.get("generation") != gen
        or c.get("baseline_run_key") != run_key
        or not isinstance(c.get("baseline_interval_end"), datetime)
        or _ms(c["baseline_interval_end"]) != end
    ):
        raise PushProvenanceError("baseline completion not verified")


def _run_legacy(client, db, s3_client, fetcher):
    s3 = s3_client or get_s3_client()
    raw_data = fetcher()
    object_key = stage_to_seaweedfs(s3, raw_data)
    transform_and_load(raw_data, client=client, db=db)
    return {"status": "success", "staged_object": object_key}


def _run_push(gate, ctx, env, s3_client, clock, fetcher):
    client, db, control = gate
    gen, cutoff = _valid_control(control)
    s3 = s3_client or _push_s3_client(env)

    run_key = compute_run_key(ctx.dag_id, ctx.run_id)
    key = f"bmkg/live/{run_key}.json"
    end = _ms(ctx.interval_end)
    now = _ms(clock())

    existing = _read_stage(s3, key)
    stage = None
    if existing is not None:
        stage = _parse_stage(existing[0], existing[1], run_key, end)
        if stage.generation != gen:
            # Wrong generation: keep the catalogue, arm nothing, touch no run state.
            transform_and_load(stage.raw, db=db)
            return {"status": "success", "staged_object": key, "push": "stale_generation"}
        ref = stage.fetched_at
    else:
        ref = now

    role = _resolve_role(db, gen, cutoff, run_key, end, ref)
    if role is None:
        if stage is not None:
            transform_and_load(stage.raw, db=db)
            return {"status": "success", "staged_object": key, "push": "none"}
        return _run_legacy(client, db, s3_client or s3, fetcher)

    if stage is None:
        raw = fetcher()
        fetched_at = _ms(clock())
        got = _stage_new(s3, key, run_key, gen, end, fetched_at, raw)
        stage = _parse_stage(got[0], got[1], run_key, end)
        if stage.generation != gen:
            raise PushProvenanceError("staged winner has another generation")

    if not _interval_current(end, stage.fetched_at, cutoff):
        transform_and_load(stage.raw, db=db)
        return {"status": "success", "staged_object": key, "push": "none"}

    _ensure_receipt(db, run_key, key, stage, end)
    if not db["push_control"].find_one({"_id": CONTROL_ID, "generation": gen, "enabled": True}):
        transform_and_load(stage.raw, db=db)
        return {"status": "success", "staged_object": key, "push": "stale_generation"}
    plan = PushPlan(gen, run_key, cutoff, stage.fetched_at, role == "candidate")
    transform_and_load(stage.raw, db=db, push=plan)
    if not db["push_control"].find_one({"_id": CONTROL_ID, "generation": gen, "enabled": True}):
        return {"status": "success", "staged_object": key, "push": "stale_generation"}
    _complete_run(db, run_key, stage, end, _ms(clock()))
    if role == "baseline":
        _complete_baseline(db, gen, run_key, end)
    return {"status": "success", "staged_object": key, "push": role}


def run_pipeline(
    scheduled=None, *, mongo_client=None, s3_client=None, clock=None, fetcher=None, env=None
):
    env = os.environ if env is None else env
    clock = clock or _utcnow
    fetcher = fetcher or extract_from_bmkg
    gate = _open_gate(scheduled, env, mongo_client)
    if gate is None:
        return _run_legacy(mongo_client, None, s3_client, fetcher)
    return _run_push(gate, scheduled, env, s3_client, clock, fetcher)


if __name__ == "__main__":
    run_pipeline()
