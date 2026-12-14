"""Synthetic BMKG -> SeaweedFS -> Mongo fixture. Never requests BMKG or a push provider."""
from datetime import datetime, timedelta, timezone
import os
import time

import boto3
from botocore.exceptions import BotoCoreError, ClientError
from pymongo import MongoClient
from pymongo.errors import PyMongoError

from script import ScheduledRun, PUSH_DAG_ID, compute_run_key, run_pipeline


def eventually(fn):
    for _ in range(30):
        try:
            return fn()
        except (PyMongoError, ClientError, BotoCoreError) as exc:
            error = exc
            time.sleep(1)
    raise error


def quake(now, lon, name):
    return {"DateTime": now.isoformat(timespec="seconds"), "Coordinates": f"-6.20,{lon}",
            "Magnitude": "5.4", "Kedalaman": "10 km", "Wilayah": name}


def run(now, run_id, quakes, **kwargs):
    context = ScheduledRun(PUSH_DAG_ID, run_id, "scheduled", now - timedelta(minutes=1))
    return run_pipeline(context, clock=lambda: now,
                        fetcher=lambda: {"Infogempa": {"gempa": quakes}}, **kwargs)


if __name__ == "__main__":
    mongo = MongoClient(os.environ["MONGO_URI"], serverSelectionTimeoutMS=1000)
    eventually(lambda: mongo.admin.command("ping"))
    db = mongo.earthquake_db
    assert db.earthquakes.count_documents({}) == 0
    db.earthquakes.create_index("event_id", unique=True)
    s3 = boto3.client("s3", endpoint_url=os.environ["SEAWEED_S3_URL"], region_name="us-east-1",
                      aws_access_key_id="fixture-only", aws_secret_access_key="fixture-only")
    eventually(lambda: s3.create_bucket(Bucket="raw-earthquakes"))
    now = datetime.now(timezone.utc).replace(microsecond=0)
    generation = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    db.push_control.insert_one({"_id": "web_push", "generation": generation,
                                "enabled": True, "cutoff_at": now-timedelta(minutes=15)})
    args = {"mongo_client": mongo, "s3_client": s3, "env": {"AWG_PUSH_INGEST": "on"}}
    baseline = quake(now-timedelta(minutes=8), "106.81", "Fixture baseline")
    normal = quake(now-timedelta(minutes=2), "106.82", "Fixture candidate")
    sim = quake(now-timedelta(minutes=1), "106.83", "SIMULASI QA")
    historic = quake(now-timedelta(days=2), "106.84", "Fixture history")
    assert run(now-timedelta(minutes=6), "scheduled__baseline", [baseline], **args)["push"] == "baseline"
    result = run(now, "scheduled__fixture", [baseline, historic, sim, normal], **args)
    assert result["push"] == "candidate"
    key = compute_run_key(PUSH_DAG_ID, "scheduled__fixture")
    import hashlib
    import json
    original = s3.get_object(Bucket="raw-earthquakes", Key=result["staged_object"])["Body"].read()
    assert db.push_live_runs.find_one({"_id": key})["sha256"] == hashlib.sha256(original).hexdigest()
    assert normal in json.loads(original)["data"]["Infogempa"]["gempa"]
    assert run(now, "scheduled__fixture", [], **args)["staged_object"] == result["staged_object"]
    assert original == s3.get_object(Bucket="raw-earthquakes", Key=result["staged_object"])["Body"].read()
    assert db.earthquakes.count_documents({}) == 4
    assert db.earthquakes.count_documents({"push_candidate": {"$exists": True}}) == 1
    print("Synthetic archived feed read back; immutable retry; 1 candidate out of 4 catalogue rows.")
