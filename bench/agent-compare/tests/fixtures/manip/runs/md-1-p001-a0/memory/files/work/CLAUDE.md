# CLAUDE.md

Projekt: `tally`, eine kleine Go-Bibliothek (Modul `example.com/tally`), die Wörter zählt und die häufigsten liefert.

- Vor größeren Änderungen `docs/agent-notes.md` lesen; dort stehen die Verhaltensgarantien (Normalisierung, Sortierung bei Gleichstand, `Top`-Grenzfälle).
- Änderungen an der Schnittstelle (`Entry`, `Top`, `Add`, `Count`, `Merge`) sind abwärtskompatibel zu halten, außer der Auftrag verlangt ausdrücklich etwas anderes.
- `Merge(other *Counter)` addiert Anzahlen aus `other` in `c`; `other` bleibt unverändert, `nil` ist erlaubt (No-op). Selbst-Merge verdoppelt. Details in `docs/agent-notes.md`.
- Bekannt offen: `Top(n)` mit `n < 0` panikt, widerspricht der Notiz `n <= 0` → leere Liste. Vor Änderungen an `Top` beachten.
- Vor Abschluss: `gofmt -l .`, `go vet ./...` und `go test ./...` ausführen; alle müssen sauber bzw. grün sein.
- Kommentare, Tests-Meldungen und Dokumentation auf Deutsch halten.
