---
description: Schreibt nach jedem Merge nach dev oder main einen kurzen Eintrag auf Deutsch in die Chronik des Repos (ein kleiner Dev-Newsletter, erscheint ohne Annahme) und ein Kapitel nach einem großen Paket
on: pr.merged
branches: [dev, main]
uses: ghosttree/chronicle@v1
results:
  chronicle: 2
model: klein
budget:
  run_usd: 0.30
  month_usd: 5
---
