---
description: Prüft einen PR beim Öffnen und Wiederöffnen gegen die Kriterien der berührten Requests (das Gegenstück zu pr-review für den ersten Stand)
on: pr.opened
uses: ghosttree/pr-review@v1
results:
  review: 1
model: mittel
budget:
  run_usd: 0.30
  month_usd: 3
---
