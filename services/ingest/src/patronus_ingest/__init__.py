"""Patronus ingest service: source records -> normalized docs -> chunks -> LanceDB.

The Python worker that owns ingestion & retrieval (see Docs/adr/0003, 0005). This
package turns scraped Salesforce case threads into the retrieval/training corpus.
"""

__all__ = ["chunk", "embed", "models", "normalize", "pipeline", "store"]
