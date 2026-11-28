---
bump: major
---

the Laya decision provider is gone: `decision.ProviderLaya` and `decision.WithDeployment` are removed (no decision provider is routed by deployment any more), the decision fake serves a self-hosted model by default, and the deployment and backpressure docs describe the two workers (retriever for chunker, embedding and rerank; cruncher for vectorops and chef)
