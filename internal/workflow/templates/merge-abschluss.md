---
description: Prüft beim Merge eines Pakets jedes offene Kriterium gegen die Änderung und schickt für den Rest einen Folgeauftrag
on: pr.merged
uses: ghosttree/package-close@v1
results:
  criterion_met: 40
  followup: 1
model: mittel
budget:
  run_usd: 0.30
  month_usd: 5
---
