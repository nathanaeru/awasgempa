import os
import sys
from datetime import datetime, timezone
import pandas as pd
import boto3
from pymongo import MongoClient, UpdateOne

MONGO_URI = os.getenv("MONGO_URI", "mongodb://admin:password123@localhost:27017")
SEAWEED_S3_URL = os.getenv("SEAWEED_S3_URL", "http://localhost:8333")
FILE_PATH = os.getenv("HISTORICAL_FILE_PATH", "katalog_gempa_v2.tsv")


def get_s3_client():
    return boto3.client(
        "s3",
        endpoint_url=SEAWEED_S3_URL,
        aws_access_key_id="any",
        aws_secret_access_key="any",
        region_name="us-east-1",
    )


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
    if not os.path.exists(FILE_PATH):
        print(f"Berkas {FILE_PATH} tidak ditemukan.")
        sys.exit(1)

    s3_client = get_s3_client()
    staged_key = upload_to_seaweedfs(s3_client, FILE_PATH)
    print(f"File historis berhasil di-stage ke SeaweedFS: {staged_key}")

    process_and_load(FILE_PATH)


if __name__ == "__main__":
    main()
