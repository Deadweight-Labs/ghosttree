---
description: Prüft nach dem Merge jeden Eintrag, der nur auf dem gemergten Branch galt: archivieren, aufs Projekt oder auf den Zielbranch heben
on: pr.merged
branches: [dev, main]
uses: ghosttree/branch-knowledge@v1
results:
  knowledge_retire: 50
  knowledge_promote: 50
model: mittel
budget:
  run_usd: 0.30
  month_usd: 5
---
