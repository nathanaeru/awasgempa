import gzip
import os
import shutil
import tempfile
from datetime import datetime, timezone
from pathlib import Path

import pandas as pd
import boto3
import requests
from pymongo import MongoClient, UpdateOne

MONGO_URI = os.getenv("MONGO_URI", "mongodb://admin:password123@localhost:27017")
SEAWEED_S3_URL = os.getenv("SEAWEED_S3_URL", "http://localhost:8333")
HISTORICAL_FILE_URL = "https://gempa.kekavigi.xyz/katalog_gempa_v2.tsv.gz"


def get_s3_client():
    return boto3.client(
        "s3",
        endpoint_url=SEAWEED_S3_URL,
        aws_access_key_id="any",
        aws_secret_access_key="any",
        region_name="us-east-1",
    )


def download_and_extract(output_dir):
    compressed_path = Path(output_dir) / "katalog_gempa_v2.tsv.gz"
    tsv_path = Path(output_dir) / "katalog_gempa_v2.tsv"

    with requests.get(
        HISTORICAL_FILE_URL, stream=True, timeout=(10, 300)
    ) as response:
        response.raise_for_status()
        response.raw.decode_content = False
        with compressed_path.open("wb") as compressed_file:
            shutil.copyfileobj(response.raw, compressed_file)

    with gzip.open(compressed_path, "rb") as compressed_file:
        with tsv_path.open("wb") as tsv_file:
            shutil.copyfileobj(compressed_file, tsv_file)

    return tsv_path


def upload_to_seaweedfs(s3_client, file_path):
    bucket_name = "raw-earthquakes"
    try:
        s3_client.create_bucket(Bucket=bucket_name)
    except Exception:
        pass

    object_key = "historical/katalog_gempa_v2.tsv"
    s3_client.upload_file(file_path, bucket_name, object_key)
    return object_key


def process_and_load(file_path):
    client = MongoClient(MONGO_URI)
    db = client["earthquake_db"]
    collection = db["earthquakes"]

    df = pd.read_csv(file_path, sep="\t")

    batch_size = 5000
    operations = []
    total_processed = 0

    for row in df.itertuples():
        doc = {
            "event_id": str(row.eventID),
            "datetime": datetime.fromisoformat(str(row.datetime)),
            "magnitude": round(float(row.magnitude), 2),
            "depth_km": float(row.depth),
            "region": str(row.location),
            "potential": "Data Historis BMKG",
            "location": {
                "type": "Point",
                "coordinates": [float(row.longitude), float(row.latitude)],
            },
            "created_at": datetime.now(timezone.utc),
        }

        operations.append(
            UpdateOne({"event_id": doc["event_id"]}, {"$setOnInsert": doc}, upsert=True)
        )

        if len(operations) >= batch_size:
            result = collection.bulk_write(operations, ordered=False)
            total_processed += len(operations)
            print(f"Progress: {total_processed} / {len(df)} dokumen diproses...")
            operations = []

    if operations:
        collection.bulk_write(operations, ordered=False)
        total_processed += len(operations)

    print(
        f"Selesai! Total {total_processed} dokumen historis berhasil di-upsert ke MongoDB."
    )


def main():
    with tempfile.TemporaryDirectory(prefix="historical-earthquakes-") as temp_dir:
        file_path = download_and_extract(temp_dir)
        s3_client = get_s3_client()
        staged_key = upload_to_seaweedfs(s3_client, file_path)
        print(f"File historis berhasil di-stage ke SeaweedFS: {staged_key}")

        process_and_load(file_path)


if __name__ == "__main__":
    main()
