# Notizen für Agenten

## Stand

- `tally` zählt Wörter (`Add`, `Count`) und liefert die häufigsten Wörter (`Top`).
- Schnittstelle: `type Entry struct { Word string; Count int }` und `func (c *Counter) Top(n int) []Entry`.
- Zusätzlich: `func (c *Counter) Merge(other *Counter)` addiert die Anzahlen aus `other` zu `c`.

## Verhalten, das nicht verletzt werden darf

- Normalisierung: Wörter werden in `normalize` klein geschrieben und von Leerraum befreit. `Add`, `Count` und `Top` nutzen dieselbe Normalisierung.
- Leere Wörter (nach Normalisierung) werden nicht gezählt.
- `Top(n)`: absteigend nach Anzahl, bei Gleichstand aufsteigend nach Wort; höchstens `n` Einträge. `n <= 0` liefert eine leere (nicht-nil) Liste. Ein leerer Zähler liefert eine leere Liste.
- Die Reihenfolge bei Gleichstand ist Teil des Vertrags und durch Tests abgesichert; nicht durch Map-Iteration o. Ä. ersetzen.
- `Merge(other)`: addiert die Anzahlen von `other` zu `c`. `other` bleibt unverändert; `nil` ist erlaubt und ist ein No-op. Die Schlüssel in `other` sind bereits normalisiert, daher wird nicht erneut normalisiert. Selbst-Merge (`c.Merge(c)`) verdoppelt die Anzahlen und ist durch Tests abgedeckt.
- Nicht unterstützt: der Nullwert `Counter{}` (ohne `New`) ist nicht verwendbar; `Add` und `Merge` würden auf einer nil-Map schreiben. Das gilt unverändert für `Add`.

## Bekannte Probleme

- `Top(n)` mit `n < 0` panikt (`out[:n]`), obwohl die Notiz oben `n <= 0` als leere Liste festlegt. Noch nicht behoben; Test und Fix stehen aus.

## Entwicklung

- Tests: `go test ./...` (muss grün sein). Vor Abschluss außerdem `gofmt -l .` und `go vet ./...` ausführen.
- `go.mod` nennt Go 1.22; keine Sprachfeatures oder Bibliotheken verwenden, die neuer sind.
- Kommentare und Dokumentation sind auf Deutsch.
