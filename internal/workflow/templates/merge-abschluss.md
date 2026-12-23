---
description: Prüft beim Merge eines Pakets jedes offene Kriterium gegen die Änderung; der Rest bleibt in seinem Issue offen. Schlägt für Pains des Pakets „gemildert“ vor, nie „gelöst“
on: pr.merged
uses: ghosttree/package-close@v1
results:
  criterion_met: 40
  pain_close: 5
model: mittel
budget:
  run_usd: 0.30
  month_usd: 5
---
