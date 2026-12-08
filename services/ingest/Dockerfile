# Patronus ingest service. Runs the pipeline in a stable Python regardless of the
# host (the host is on Python 3.14 where LanceDB wheels lag). See docker-compose.yml.
FROM python:3.12-slim

WORKDIR /app
RUN pip install --no-cache-dir "lancedb>=0.15" "pyarrow>=15"

COPY src ./src

ENV PYTHONPATH=/app/src \
    LANCE_DB=/data/patronus.lance \
    OLLAMA_URL=http://host.docker.internal:11434 \
    EMBED_MODEL=bge-m3 \
    EMBED_BACKEND=ollama

ENTRYPOINT ["python", "-m", "patronus_ingest"]
CMD ["--help"]
