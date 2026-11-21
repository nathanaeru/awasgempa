FROM apache/airflow:2.9.0-python3.10
USER airflow
COPY etl/requirements.txt /requirements.txt
RUN pip install --no-cache-dir -r /requirements.txt