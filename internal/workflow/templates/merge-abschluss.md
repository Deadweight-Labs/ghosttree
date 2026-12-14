---
description: Prüft beim Merge eines Pakets jedes offene Kriterium gegen die Änderung, schickt für den Rest einen Folgeauftrag und schlägt für Pains des Pakets „gemildert“ vor, nie „gelöst“
on: pr.merged
uses: ghosttree/package-close@v1
results:
  criterion_met: 40
  followup: 1
  pain_close: 5
model: mittel
budget:
  run_usd: 0.30
  month_usd: 5
---
