from datetime import datetime, timedelta
import sys

from airflow import DAG
from airflow.operators.python import PythonOperator

# Tambahkan path etl ke sistem
sys.path.append("/opt/airflow/etl")


def execute_etl():
    from script import run_pipeline

    result = run_pipeline()
    print("ETL Execution Result:", result)


default_args = {
    "owner": "awasgempa",
    "depends_on_past": False,
    "start_date": datetime(2026, 1, 1),
    "retries": 2,
    "retry_delay": timedelta(minutes=1),
}

with DAG(
    "bmkg_earthquake_etl",
    default_args=default_args,
    description="Fetch data gempa BMKG, stage ke SeaweedFS, load ke MongoDB",
    schedule_interval="*/5 * * * *",  # Setiap 5 menit
    catchup=False,
) as dag:

    run_etl_task = PythonOperator(
        task_id="fetch_bmkg_and_load_mongo",
        python_callable=execute_etl,
    )
