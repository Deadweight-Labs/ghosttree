---
description: Prüft jeden neuen Stand eines offenen PRs gegen die Kriterien der berührten Requests und zeigt das Ergebnis als Check-Run "ghosttree Review"
on: pr.pushed
uses: ghosttree/pr-review@v1
results:
  review: 1
model: mittel
budget:
  run_usd: 0.30
  month_usd: 10
---
