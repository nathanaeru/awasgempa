import os
import requests
import json
import boto3
from datetime import datetime, timezone
from pymongo import MongoClient, UpdateOne

MONGO_URI = os.getenv("MONGO_URI", "mongodb://admin:password123@mongodb:27017")
SEAWEED_S3_URL = os.getenv("SEAWEED_S3_URL", "http://seaweedfs:8333")
BMKG_API_URLS = [
    "https://data.bmkg.go.id/DataMKG/TEWS/gempaterkini.json",
    "https://data.bmkg.go.id/DataMKG/TEWS/gempadirasakan.json",
]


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


def transform_and_load(raw_data):
    client = MongoClient(MONGO_URI)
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

        operations[event_id] = UpdateOne(
            {"event_id": event_id}, {"$setOnInsert": document}, upsert=True
        )

    if operations:
        collection.bulk_write(list(operations.values()), ordered=False)


def run_pipeline():
    s3_client = get_s3_client()
    raw_data = extract_from_bmkg()
    object_key = stage_to_seaweedfs(s3_client, raw_data)
    transform_and_load(raw_data)
    return {"status": "success", "staged_object": object_key}


if __name__ == "__main__":
    run_pipeline()
