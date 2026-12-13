from datetime import datetime, timedelta
import sys

from airflow import DAG
from airflow.operators.python import PythonOperator

# Tambahkan path etl ke sistem
sys.path.append("/opt/airflow/etl")


def execute_etl(**context):
    from airflow.utils.types import DagRunType
    from script import run_pipeline, ScheduledRun

    # Only an actual scheduled DagRun yields scheduled provenance; manual,
    # backfill and triggered runs call the pipeline with no context.
    scheduled = None
    dag_run = context.get("dag_run")
    dag = context.get("dag")
    interval_end = context.get("data_interval_end")
    if (
        dag_run is not None
        and dag is not None
        and interval_end is not None
        and dag_run.run_type == DagRunType.SCHEDULED
    ):
        scheduled = ScheduledRun(
            dag_id=dag.dag_id,
            run_id=dag_run.run_id,
            run_type="scheduled",
            interval_end=interval_end,
        )

    result = run_pipeline(scheduled)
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
    max_active_runs=1,
) as dag:

    run_etl_task = PythonOperator(
        task_id="fetch_bmkg_and_load_mongo",
        python_callable=execute_etl,
    )
