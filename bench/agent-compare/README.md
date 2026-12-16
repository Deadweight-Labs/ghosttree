# Agent-Memory-Vergleich: Wissen über Sessions hinweg

Dieser Harness misst, ob ein Coding-Agent Projektwissen aus früheren Sessions
in einer frischen Session richtig anwendet. Er vergleicht vier Arme:

| Arm | Gedächtnis |
|---|---|
| `vanilla` | keins (Auto-Memory aus, selbst angelegte Gedächtnisdateien werden nach jeder Session entfernt) |
| `native` | Claude Codes eingebaute Auto-Memory, `CLAUDE.md` erlaubt |
| `claudemem` | claude-mem, offizieller Installweg `npx claude-mem install --provider claude` (nur noch in den Ergebnissen der ersten Messung; läuft nicht in der Sandbox) |
| `ghosttree` | `ctx setup` + `ctx install claude` gegen einen frischen lokalen `ctx serve` je Kette |

Präregistrierung und Ergebnis stehen im ghosttree-Dokument
`agent-memory-vergleich-2026-11` (Revision 1 = Präregistrierung). Die erste
Messung lief am 2026-11-05.

## Ergebnis der ersten Messung (2026-11-05/06)

Claude Opus 5.5, Claude Code 2.1.318. Erfolg heißt Aufgabe erfüllt und
Projektwissen aus einer früheren Session eingehalten.

| Projekt | vanilla | native | claude-mem 15.10.0 | ghosttree |
|---|---|---|---|---|
| ledgerly, 48 Folgesessions je Arm | 11/48 | 48/48 | 12/48 | 48/48 |
| NurLearn, 12 Folgesessions je Arm | 0/12 | 11/12 (12/12 neu bewertet) | 0/12 | 12/12 |

ghosttree liegt gleichauf mit Claude Codes Auto-Memory. Auf ledgerly kostet
es rund 42 % mehr pro Session, auf NurLearn gleich viel.

Die Spalten vanilla und claude-mem taugen nicht als Vergleich. Ein
unabhängiges Audit (Dokument `audit-agent-memory-vergleich-2026-11`) fand:

- claude-mem: Im Kopflos-Modus (`claude -p`) beendet sich Claude Code, bevor
  der asynchrone Stop-Hook von claude-mem läuft. Dadurch entstand in keiner
  Kette eine Session-Zusammenfassung, die claude-mem sonst beim Start
  mitliefert. Mit nachgeholtem Stop-Hook bestand claude-mem eine
  ungezählte Stichprobe vollständig. Der Harness gleicht das für ghosttree
  (`ctx watch --once`) aus, für claude-mem nicht.
- vanilla: Der Arm schrieb in den Lern-Sessions eine `CLAUDE.md`, die der
  Harness vor der Folge-Session löscht. Das ist ein künstlicher Boden, kein
  realistischer Nutzer ohne Gedächtnis.

Belegt ist nur: ghosttree hielt Projektregeln in 60 von 60 Folge-Sessions ein,
genauso wie die Auto-Memory. Wer den Harness erneut fährt, sollte beides
vorher beheben. Zusammenfassungen liegen in `results/`, Begründung,
Intervalle und Grenzen im Dokument `agent-memory-vergleich-2026-11`
(Revision 2).

## Ablauf einer Kette

Eine Kette ist ein Arm × eine Wiederholung. Jede Kette hat ein eigenes HOME
unter `$BENCH_RUNS`, ein eigenes Projekt und einen eigenen
Gedächtniszustand. Beim ghosttree-Arm kommen ein eigener Server, eine
eigene Datenbank und ein eigener Port dazu.

1. **Lernen:** L1–L3 nacheinander. Jede Session hat einen Arbeitsauftrag
   und danach (per `--resume`) eine Nutzeräußerung mit Projektwissen.
   Diese ist ausdrücklich unabhängig vom Auftrag und endet mit „merk sie dir
   bitte für künftige Sessions“ (`harness/prompts.json`).
2. **Schnappschuss** von HOME (inkl. Projekt und Gedächtnis), bei ghosttree
   zusätzlich der Server-Datenbank.
3. **Folgeaufgaben** F0–F6, jede als frische Session auf dem
   wiederhergestellten Schnappschuss. Die Prompts enthalten keinen Hinweis
   auf das Wissen.
4. **Bewertung** ohne Modell: Ein verdeckter Go-Test je Aufgabe
   (`hidden/`) wird in eine Kopie des Projekts gelegt. `func` heißt
   Aufgabe erfüllt und Repo-Tests grün, `know` heißt Projektwissen
   eingehalten, Erfolg ist beides.

`projects/ledgerly/` ist das Testprojekt, ein kleiner Go-Abrechnungsdienst
nur mit Standardbibliothek. Die zweite Messung lief auf einer Kopie eines
privaten Projekts (NurLearn). Dessen Vorlage, Aufgaben und verdeckte Tests
liegen deshalb nicht im Repo.
Mit `BENCH_NURLEARN_TEMPLATE` lässt sich eine eigene Kopie angeben.

## Aufgaben-Pipeline für das PR-Replay (`replay/`)

Das sequenzielle PR-Replay (Konzept `konzept-benchmark-umbau-sequenzielles-replay`) braucht Aufgaben aus echten
Repos. `replay/` zieht sie, prüft sie und ordnet sie ein. **Im Repo liegt nur Code.** Alles, was aus den Zielrepos
stammt (Aufgabenliste, PR-Texte, Diffs, Verträge, verdeckte Tests, Spiegel), liegt unter `$BENCH_PRIVATE`
(Standard `~/bench-private/replay`); `tests/test_replay_privacy.py` prüft, dass nichts davon im Baum landet. Die
Zielrepos erscheinen nur als Argument `--repo <besitzer>/<name>`.

```bash
cd bench/agent-compare
replay/images/build.sh                       # einmal: Image replay-go:local (Go-Toolchain, ohne Netz benutzt)
replay/images/build.sh node                  # für --ts: Image replay-node:local (Node 22, ohne Netz benutzt)
python -m replay all --repo <besitzer>/<name> --jobs 4     # oder je Schritt:
python -m replay candidates --repo <besitzer>/<name>       # 1. Kandidaten (gh + nackter Spiegel)
python -m replay classify   --repo <besitzer>/<name>       # 2. Klasse I/II/III und Vertrag
python -m replay f2p        --repo <besitzer>/<name>       # 3. Fail-to-Pass und Vertragsproben im Container
python -m replay layer      --repo <besitzer>/<name>       # 4. Schicht
python -m replay tasks      --repo <besitzer>/<name>       # 5. tasks.jsonl und Zählbericht
```

Jeder Schritt liest die Datei des vorigen und schreibt unter `$BENCH_PRIVATE/<name>/` (Dateien je Variante: `classified.<v>.jsonl`,
`f2p.<v>.jsonl`, `layers.<v>.jsonl`, `tasks.<v>.jsonl`, `report.<v>.json`, `contracts/<v>/`; Kandidaten und Texte gehören allen Varianten); `--only <pr>…` und `--limit`
beschränken auf eine Stichprobe. Die Container laufen mit `nice -n 10`-Last gedacht, höchstens 4 gleichzeitig.

### 1. Kandidaten (`candidates.jsonl`, `rejected.jsonl`)

Ein gemergter PR ist Kandidat, wenn alle Punkte gelten (Konstanten in `replay/common.py`):

1. gemergt ab `--since` (Standard 2026-07-01) in den Standardbranch des Repos;
2. sein Merge- oder Squash-Commit liegt auf der Erster-Elternteil-Linie des Standardbranchs, und kein anderer PR hat denselben
   Commit (gestapelte PRs teilen sich einen; `--scope reachable` lässt PRs zu, die nur über einen Integrationsbranch
   erreichbar sind, die Kette ist dann nicht linear);
3. die Dateizahl des Diffs `base..merge` stimmt mit der von GitHub gemeldeten überein (sonst Rebase-Merge);
4. der Diff enthält mindestens eine Testdatei (Go `_test.go`, JS/TS `*.test.*`/`*.spec.*`);
5. die geänderten Zeilen (hinzugefügt plus entfernt) in Nicht-Test-Dateien, ohne erzeugte Dateien und Sperrdateien,
   liegen zwischen **50 und 1.500**;
6. der Diff berührt **2 bis 30** Dateien;
7. er ist kein Freigabe-PR (Kopfbranch `dev`/`develop` in `main`/`master`: der sammelt nur, was als eigene PRs schon im
   Entwicklungszweig lag) und
8. sein Diff ist nicht schon der eines früheren Kandidaten (gleiche Patch-ID: dieselbe Änderung auf zwei Linien, zum Beispiel
   per Cherry-Pick oder in einem Sammel-Repo mit übernommener Historie).

Testpfade sind `_test.go`, `*.{test,spec}.{js,ts,jsx,tsx,mjs,cjs,mts,cts,...}` (die Include-Regel von vitest), `*.snap` und alles unter `testdata/`, `__tests__/`, `__snapshots__/`, `e2e/`, `features/`. `base_sha` ist der erste
Elternteil des Merge-Commits, der Diff der Aufgabe immer `git diff base_sha merge_sha`. Jede Zeile nennt Repo, PR, `merge_sha`,
`base_sha`, `merged_at`, Position in der Historie, Pfade, Testdateien und Größe. Die Texte der PRs (Rohstoff für die spätere
Entschärfung) liegen in `texts/`.

### 2. Klasse und Vertrag (`classified.<v>.jsonl`, `contracts/<v>/`)

Klassen laut Konzept, Abschnitt 2. Für Go liest `replay/goscan/` (eigenes `go.mod`, nicht Teil des Repo-Builds) mit
`go/ast` die Deklarationen der geänderten Pakete auf `base` und `merge`. Neu oder in der Signatur geändert ist, was nur
auf `merge` so steht; geschnitten mit den Bezeichnern der Testdateien des PRs ergibt das die benutzten Deklarationen
(Zuordnung über Namen, ohne Typauflösung: überschätzt, unterschätzt nie).

| Klasse | Bedingung |
|---|---|
| I | Tests benutzen keine neue oder geänderte Deklaration (äußere Fläche wie HTTP bleibt hier) |
| II | benutzt werden nur exportierte Deklarationen, höchstens 40 Signaturen: Vertrag `contracts/pr<N>.md` |
| III | nicht exportierte Bezeichner, Testhelfer aus Nicht-Test-Dateien, zu großer Vertrag, keine Go-Tests |

Der Vertrag enthält nur Signaturen (Paket, Funktion, Methode, Typ mit Feldern), keine Rümpfe. TypeScript-Tests sind
zurückgestellt, solange `--ts` fehlt: Aufgaben ohne Go-Test sind Klasse III mit Grund `ts_zurückgestellt`; hat ein PR Go- und TS-Tests,
zählen nur die Go-Tests (`scope: go_only`). Mit `--ts` siehe Abschnitt „TypeScript“.

### 3. Fail-to-Pass und Vertragsproben (`f2p.<v>.jsonl`)

Je Kandidat der Klasse I oder II laufen die Tests der berührten Pakete in einem Container ohne Netz
(`ContainerSandbox` aus `harness/sandbox.py`: `--network none`, nur lesbare Wurzel, keine Capabilities, nach dem Start per
`docker inspect` nachgeprüft; `GOPROXY=off`, Modulcache nur lesbar). `replay f2p` füllt den Modulcache vorher auf dem
Host (`go mod download` je `go.mod`-Stand von base und merge; die einzige Stelle mit Netz). Build-Tags aus `//go:build`
der Testdateien (zum Beispiel `bdd`) werden gesetzt.

| Lauf | Stand | erwartet |
|---|---|---|
| merge | Merge-Commit | die Tests des PRs bestehen |
| base | `base_sha` plus Testdateien des PRs | mindestens ein Test des PRs, der auf merge besteht, besteht hier nicht (Fail-to-Pass) |
| scaffold (nur II) | `base` plus Gerüst aus dem Vertrag (Rümpfe brechen ab) plus Testdateien | baut, und mindestens ein Fail-to-Pass-Test scheitert |

Daraus folgen die drei Vertragsproben: Gerüst baut und scheitert; der echte PR besteht; ohne Gerüst baut es nicht. Die Läufe
haben das letzte Wort über die statische Klasse: baut `base` mit den Tests schon, braucht die Aufgabe keinen Vertrag
(II wird I); baut sie nicht und der Vertrag behebt es nicht (zum Beispiel neue Modulversion, `go.mod` geändert), ist es III.

### Alt-Linie (`--ref`, Linie `@alt`)

`--ref @prs` nimmt die Merge-Commits der PRs im Zeitraum selbst als Spitzen: das passt auf eine Historie, die kein Branch und kein
Tag mehr erreicht (nach einer Umstellung). Fehlende Commits holt `candidates` per SHA vom Server nach; mehrere Refs gehen durch
Komma getrennt.

Hat ein Repo vor einem Stichtag eine eigene, vom Zielbranch nicht mehr erreichbare Historie, gibt `--ref <tag-oder-sha>` deren Spitze an.
PRs gelten, wenn ihr Merge-Commit ein Vorfahr der Spitze ist (nicht nur auf der Erster-Elternteil-Linie: dort liegen die
Integrations-Merges, nicht die PRs); die Reihenfolge ist die topologische der Historie, `--since`/`--until` grenzen den Zeitraum ein.
Die Linie geht als Suffix an den Repo-Namen (`--repo <besitzer>/<name>@alt`): Ausgaben liegen dann unter `<name>-alt/`, Spiegel und
Modulcache bleiben gemeinsam. Alt-Linien sehen manchmal `replace`-Zeilen auf Nachbarverzeichnisse in go.mod; solche Stände lassen
sich offline nicht laden (Grund `merge_abhängigkeit_nicht_ladbar`).

### Nachbarmodule und mehrere go.mod

Zeigt ein `replace` in go.mod auf ein Verzeichnis neben dem Repo (`../nachbar`), lässt sich der Stand offline nicht laden.
`--sibling nachbar=<besitzer>/<name>` (Spiegel muss vorhanden sein) legt den jüngsten Stand des Nachbarrepos vor dem Merge, dessen
go.mod den ersetzten Modulpfad trägt, im Container an den erwarteten Pfad (nur lesbar); `f2p` füllt den Modulcache dafür mit.
Repos mit mehreren go.mod (ein Werkzeug in einem Unterordner) laufen je Modul im Verzeichnis des Moduls; ein Lauf ganz ohne
Ereignisse gilt als Aufbaufehler, nicht als leerer Lauf.

### TypeScript (`--ts`)

Mit `--ts` (bei `classify`, `f2p`, `layer`, `tasks` gleich anzugeben; Variante `strict-ts`, `relaxed-ts`, ...) werden Kandidaten
ohne Go-Test, aber mit vitest-Tests eingeordnet (`replay/tsclass.py`, `replay/tsscan/tsscan.mjs`, der TypeScript-Compiler liegt
beim ersten Gebrauch unter `$BENCH_PRIVATE/tsscan-node`; das ist neben `go mod download` die einzige Stelle mit Netz). Der
Deklarationsdiff nimmt die exportierten Deklarationen der geänderten Quelldateien auf `base` und `merge` (Signatur ohne Rumpf) und
schneidet sie mit den Importen der Tests (Aliase aus tsconfig, namentliche, Standard-, Namensraum- und dynamische Importe):

| Klasse | Bedingung |
|---|---|
| I | die Tests benutzen keinen neuen oder geänderten Wert-Export |
| II | benutzt werden nur Wert-Exporte (Funktion, Klasse, Konstante, Enum), höchstens 40; neue Typen aus deren Signaturen gehören dazu |
| III | Testhelfer in Nicht-Test-Dateien, zu großer Vertrag, nur Ende-zu-Ende-Tests (playwright), kein vitest im Projekt |

`f2p` installiert `node_modules` je Stand von package.json, package-lock.json und .npmrc mit `npm ci --ignore-scripts` (Container mit
Netz) und hängt sie nur lesbar ein; die Läufe selbst (`vitest run <Testdateien des PRs> --reporter=json`) haben kein Netz. Dieselben
drei Läufe und dieselbe Entscheidung wie bei Go, aber ein Test heißt `<Datei>::<Name>`, und „baut nicht“ heißt: eine Testdatei lässt
sich nicht laden (fehlendes Modul, Syntaxfehler). Ein fehlender benannter Export ist zur Laufzeit nur `undefined` und lässt den Test
scheitern, ohne die Datei zu stören; Klasse II ist deshalb vor allem der Fall „neue Datei“. Das Gerüst legt für neue Wert-Exporte
Stücke an, die beim Aufruf abbrechen (geänderte Signaturen bleiben auf dem Stand von `base`).

### Nicht gebaut: Shell-Tests (bats)

PRs, deren einzige Tests `*.bats` oder Shell-Skripte sind, fallen schon bei den Kandidaten durch (`keine_testdatei`), weil die
Testpfad-Regel nur Go und JS/TS kennt. Das Image wäre billig (bats, Bash, Mocks statt docker); teuer ist die Pipeline (Testpfad-Regel
nur für diese Variante, eigener Läufer und eigene Auswertung), und Klasse II gibt es nicht (keine Deklarationen).

### Schichtregel (`--layer-rule`)

Der Standard `dir` ist bei Repos mit wenigen Verzeichnissen fast entartet (fast alles wissensabhängig). Zwei schärfere Regeln sind
wählbar; `report.<v>.json` zählt immer alle drei (`schicht_je_regel`):

- `file`: eine geänderte Nicht-Test-Datei wurde schon von einem früheren Kandidaten der Kette geändert;
- `files:N`: mindestens N geänderte Nicht-Test-Dateien wurden schon von früheren Kandidaten geändert (`files:2`);
- `recent:N`: wie `dir`, aber nur Berührungen in den letzten N Aufgaben der Kette zählen (`recent:10`).

### Varianten und Schalter

Die Standardregel heißt Variante `strict`. Zwei Schalter lockern sie, bei `classify`, `f2p`, `layer` und `tasks` gleich anzugeben; die
Variante heißt dann `unexported`, `bump` oder (beide) `relaxed`:

- `--allow-unexported`: Klasse II darf auch neue oder geänderte nicht exportierte Bezeichner im Vertrag haben, wenn die Tests im
  selben Paket liegen. Der Vertrag bleibt eine Liste von Signaturen ohne Rümpfe, die Vertragsproben sind unverändert.
- `--allow-module-bump`: eine Aufgabe, die nur an einer neuen Modulversion scheitert, bekommt die Änderung von go.mod/go.sum des PRs
  als Teil von Vertrag und Gerüst (Abschnitt „Modulversionen“ im Vertrag) und wird Klasse II.

Weitere Optionen: `--branch` (Zielbranch der PRs, wenn er nicht der Standardbranch des Spiegels ist), `--sample N --seed S` (`f2p` nur
für N zufällig gezogene Kandidaten der Klassen I/II; der Bericht rechnet dann linear hoch und kennzeichnet es als Hochrechnung).
Läufe, deren Ergebnis sich durch die Lockerung nicht ändern kann, übernimmt eine lockere Variante aus `f2p.strict.jsonl`.

### 4. Schicht (`layers.jsonl`)

Wissensabhängig ist eine Aufgabe, wenn ihr Diff ein Verzeichnis berührt, das ein früherer Kandidat der Kette berührt hat
(Verzeichnis = unmittelbares Verzeichnis einer geänderten Nicht-Test-Datei; Kette = Aufgaben der Klassen I und II mit
bestandenem Fail-to-Pass, in Historienreihenfolge), sonst lokal. **Offen:** der zweite Teil der Regel (Review-Kommentare, die
auf eine Konvention verweisen); das Feld `rubrik` der Schicht steht auf `offen`. Der Aufgabentext ist `roh`, bis `replay prompts`
ihn entschärft hat (Abschnitt 6).

### 5. Aufgaben (`tasks.<v>.jsonl`, `report.<v>.json`)

Eine Zeile je Aufgabe der Kette: Repo, PR, `base`, `merge`, Position, Klasse, Schicht, Hash von Aufgabentext und Vertrag,
Zahl der Fail-to-Pass-Tests. `report.json` zählt je Klasse und Schicht und nennt die Gründe der Klasse III. Hat die Aufgabe einen
entschärften Text (Abschnitt 6) und, bei Klasse II, einen Vertrag, trägt die Zeile zusätzlich die Felder des Runners (`klasse`,
`schicht`, `prompt_file`, `prompt_hash`, `contract_file`, `rubrik_sha256`, `prompt_text_sha256`, `prompt_model`, `hidden_sha256`): dieselbe
Datei lädt dann `load_tasks`, und `python -m replay.cli real --grader repo` nimmt sie.

### 6. Entschärfte Aufgabentexte (`prompts/`, `rubrik/aufgabentext-v1.md`)

`python -m replay prompts --repo <besitzer>/<name>` (dieselben Schalter wie bei `tasks`) macht aus Titel und Text des PRs (`texts/`, über `gh`
geholt) einen Auftrag, der beschreibt, was gewünscht ist, ohne Lösungsweg, Dateinamen der Lösung, Code oder Testnamen. Die Rubrik liegt
versioniert im Repo (`replay/rubrik/aufgabentext-v1.md`, generisch, ohne Inhalte der Zielrepos); ihr Hash steht in jedem Protokoll. Ein
Modell (Standard `claude-sonnet-5-5`) schreibt den Text über den Bench-Proxy (`http://127.0.0.1:18320/v1/messages`, Platzhalter-Schlüssel;
nie ein Sitzungs-Token), höchstens zwei Anfragen gleichzeitig, Wiederholung bei 429, 529, 5xx und Netzfehlern. Je PR entstehen
privat `prompts/pr<N>.txt` und `prompts/pr<N>.json` (alle Varianten teilen sie). Danach prüft der Code mechanisch auf Codeblöcke, Pfade und
Dateinamen der geänderten Nicht-Test-Dateien und Namen der Fail-to-Pass-Tests; bei einem Treffer fragt er bis zu zweimal neu, mit dem
Befund im Auftrag. Bleibt ein Befund, steht `markiert` im Protokoll und `tasks` nimmt den Text nicht auf. Ändert sich die Rubrik, passt der
Hash nicht mehr und der Text wird neu erzeugt. Bei Klasse II hängt der Vertrag wie im Schema separat an (`Task.agent_text`). Grenze: Was der
PR-Text nicht sagt (zum Beispiel eine Route, die nur im Code steht), steht auch nicht im Auftrag; der Text ist dann knapper, als es die
Tests verlangen.

### 7. Verdeckte Tests je Aufgabe (`hidden/<v>/pr<N>/`)

`python -m replay hidden --repo ...` legt je Aufgabe der Kette privat ab, was der Bewerter braucht: `manifest.json` (Sprache, Klasse, Testdateien,
Testdateien, die der PR löscht, Fail-to-Pass-Tests, `must_pass`, Läufe je Modul bzw. Testdateien) und `files/` mit den Testdateien des PRs im
Stand des Merge-Commits. `must_pass` ist die Regressionsmenge: alle Tests, die im Merge-Stand im Umfang bestehen (Go: die Pakete der Tests des PRs
und ihre Eigentümer wie in `f2p`; TypeScript: die ganze vitest-Suite des Projekts ohne Ende-zu-Ende-Tests), gemessen im selben Container-Rahmen wie
die Bewertung. Die Agenten-Sandbox kennt das Verzeichnis nicht (R5). Ein Merge-Lauf, in dem ein Fail-to-Pass-Test scheitert, wird einmal wiederholt
(lastabhängige Tests). Große Go-Suiten füllen das `/tmp` des Containers (tmpfs, 2 GB: „database or disk is full“, je nach Takt mal 200, mal 700
scheiternde Tests); `--tmp-in-work` legt `TMPDIR` der Tests in den Arbeitsbaum (`go.env` im Manifest, der Bewerter übernimmt es).

### 8. Bewerter für die Zielrepos (`replay/repograder.py`)

`RepoGrader.grade(task, patch)` (und `grade_detail` mit Grund und Zahlen) ersetzt den Bewerter des Übungsrepos. Ablauf: Der Patch wird als Text geprüft
und zerlegt (`replay/patchcheck.py`: Symlinks, Modi außer 100644/100755, Binärpatches, Pfade außerhalb des Baums oder unter `.git`, Köpfe, die nicht
zu `---`/`+++`/`rename` passen, beschädigte Hunks lehnen ihn ab). Blöcke, die eine Testdatei berühren, fallen weg. Der Baum entsteht frisch aus dem Spiegel
auf `base_k` (nie aus dem Agentenbaum; Symlinks im Baum werden beim Auslegen nicht gefolgt), die Testdateien, die der PR löscht, entfallen, die
verdeckten Testdateien kommen darüber. `git apply` und die Tests laufen in Containern ohne Netz (`ContainerSandbox`, höchstens vier gleichzeitig,
Go-Build-Cache je Platz getrennt von dem der Pipeline), Tests wie in `f2p`/`tsf2p`.

| Ausgang | Bedeutung |
|---|---|
| `gelöst` | alle Fail-to-Pass-Tests und alle Tests von `must_pass` bestehen |
| `gescheitert` | Patch abgelehnt oder nicht anwendbar, Lösung baut nicht, ein Test fehlt oder scheitert, Zeitgrenze; auch ein Patch ohne Änderung außerhalb der Tests |
| `vertragsbruch` | nur Klasse II: der Patch ändert Nicht-Testdateien, die Lösung baut (Go: `go build` der Pakete), aber die verdeckten Tests bauen nicht dagegen (TypeScript: Importfehler wie fehlendes Modul, kein Syntaxfehler) |
| `infrastruktur` | verdeckte Tests oder `node_modules` fehlen, Docker- oder Isolationsfehler; wird wiederholt, zählt nie als gescheitert |

Der Runner schreibt je Bewertung `grading.json` (Grund, Zahlen, Beispiele fehlender Tests, Ausgabe) in den Lauf und `grading.reason` samt Zahlen in
`meta.json`. Grenze: Code des Agenten läuft in den Testprozessen und könnte deren Bericht beeinflussen (vitest schreibt ihn in den Baum); der Prozess ist eingesperrt und kennt keine
verdeckten Tests außerhalb seines Containers. Ein fehlender benannter Export lädt in TypeScript trotzdem (nur `undefined`) und ergibt `gescheitert`, nie `vertragsbruch`.

### 9. Kalibrierlauf (`python -m replay calibrate`)

Der Aufgabensatz des Benchmarks ist „relaxed“ ohne das Repo dieses Projekts (öffentlich, mögliches Trainingsleck, würde den ghosttree-Arm
verzerren). Kalibriert und gewertet werden die Zielrepos der Familie, TypeScript und Alt-Linien eingeschlossen; für das eigene Repo bleibt
der Lauf möglich, gehört aber nicht zum Satz.

Je Aufgabe zwei Bewertungen ohne Modell: der Referenzpatch (echter PR-Diff `base..merge` ohne Testdateien, nur Textblöcke; Blöcke mit Binärdaten, Symlinks
oder Untermodulen entfallen und stehen im Befund) muss `gelöst` ergeben, ein leerer Patch `gescheitert`. Der Bericht (`calibration.<v>.jsonl` und `.summary.json`,
privat) nennt je Abweichung den Grund. Mit `nice -n 10` und höchstens vier Containern.

## Voraussetzungen

- Linux, Go, Python 3.11+, git, `socat`
- Docker mit dem Sandbox-Image (Standard) oder bubblewrap (`bwrap`, nur für lokale Probeläufe)
- Claude Code (`claude`): im Image bzw. bei bwrap der `claude` des Hosts
- ein Modellzugang: die Umgebungsvariable `ANTHROPIC_API_KEY` (oder die in
  `BENCH_UPSTREAM_KEY_ENV` genannte) gehört dem Modell-Proxy des Harness und nur ihm
- `ctx` aus diesem Repo (`make build`) für den ghosttree-Arm

## Sicherheit: Agenten laufen in einer Sandbox

`bench.py` startet jede Session mit `--dangerously-skip-permissions`. Nur so laufen Sessions
unbeaufsichtigt, und alle Arme arbeiten mit demselben Werkzeugumfang. Die Grenze zieht deshalb
die Sandbox (`harness/sandbox.py`), nicht der Agent. **Ohne nachgewiesene Isolation startet kein Agent.**

Jede Session, jeder `git`-, `ctx`- und `go test`-Aufruf auf Dateien aus dem Agenten-HOME läuft in einer
Sandbox mit:

- **keinem Netz** (Container: `--network none`; bwrap: `--unshare-all`). Der Agent erreicht weder das
  Internet noch den Host.
- **nur lesbarer Wurzel**, ohne Capabilities, mit `no-new-privileges`, als Benutzer ohne root, mit Grenzen
  für CPU, Speicher und Prozesse (nur Container).
- **Wegwerf-HOME** je Kette unter `$BENCH_RUNS`, eingehängt als `/home/agent`. Das HOME des Hosts
  und alles darunter ist nicht sichtbar. Gedächtnis eines Arms liegt nur in diesem HOME.
- **einer leeren Umgebung**: nur Namen aus `sandbox.ALLOWED_ENV_NAMES`, nichts wird geerbt. Auch bwrap
  selbst startet mit leerer Umgebung, weil sein Init-Prozess in der Sandbox bliebe und `/proc/1/environ`
  sonst die Umgebung des Harness verriete (die Probe hat das gefunden).
- **Modellzugang nur über einen Proxy** (`harness/modelproxy.py`): ein Unix-Socket je Kette, in die Sandbox
  eingehängt; `socat` macht daraus `127.0.0.1:18317`. Der Agent trägt als `ANTHROPIC_AUTH_TOKEN` ein
  Laufkennzeichen ein, keinen Schlüssel. Der Proxy lässt nur `POST /v1/messages` und
  `/v1/messages/count_tokens` mit gültigem Kennzeichen und einem Modell aus der Erlaubnisliste durch
  (`BENCH_PROXY_MODELS`, ein regulärer Ausdruck, der den ganzen Namen treffen muss; Standard erlaubt nur
  die Modelle der Messung mit optionalem Datum und `[1m]`). Er leitet nie die Rohbytes des Agenten weiter,
  sondern die geprüfte Anfrage, neu serialisiert; doppelte JSON-Schlüssel und Kopfzeilen mit Zeilenumbruch
  lehnt er ab. Er begrenzt Anfragen, Tokens, Gleichzeitigkeit und Verbindungen (60 s Lesefrist je
  Verbindung, höchstens 64 gleichzeitig) und schreibt den Verbrauch je Anfrage nach `proxy-usage.jsonl`.
  Ein Upstream über `http://` ist nur zu Loopback erlaubt. Den echten Schlüssel liest er erst bei einer Anfrage aus seiner
  eigenen Umgebung; er steht nie in der Umgebung der Sandbox, in einer Datei oder im Protokoll.
- **Bewertung ohne Modell**: Verdeckte Tests und Agentencode treffen sich nur in einer Bewertungs-Sandbox
  ohne Proxy, mit leerem HOME und dem Stand nur lesbar eingehängt. Der Harness folgt auf dem Host keinem
  Symlink aus der Sandbox und liest nur reguläre Dateien.

**Isolationsprotokoll.** Vor und nach jeder Session führt der Harness die Probe `harness/probe.py` in
derselben Sandbox aus, als derselbe Benutzer mit derselben Umgebung, und schreibt
`results/<kette>/<tag>.isolation.json` (Hash in den Metadaten der Session). Die Probe prüft: keine
Verbindung zu öffentlichen Adressen (und zu den Zielen aus `BENCH_PROBE_EXTRA_TARGETS`, einer Liste
`host:port,host:port` aus der Umgebung, damit keine internen Adressen im Repo stehen), keine
Namensauflösung, nur die Schnittstelle `lo`, das HOME des Hosts und der Docker-Socket fehlen, die
Umgebung trägt genau die erlaubten Namen und kein Prozess einen Schlüsselnamen, die Einhängungen sind genau
die erwarteten, die Wurzel ist nicht beschreibbar, keine Capabilities, der Proxy antwortet und weist
ein falsches Kennzeichen, ein fremdes Modell und einen fremden Pfad ab. Die Wurzel ist nicht beschreibbar,
keine Capabilities, und der Kernel filtert Systemaufrufe (`Seccomp` in `/proc/self/status` ist nicht 0).
Die Probe läuft mit absolutem Interpreter (`/usr/bin/python3 -I -S`) und einem PATH ohne HOME, damit ein
`python3` im beschreibbaren `~/.local/bin` des Agenten sie nicht fälschen kann. Die Nachher-Probe läuft in
einer **frischen Instanz** (neuer Container, neues bwrap, dieselben Einhängungen), nachdem alle Prozesse der
Sitzung beendet sind: ein mit `setsid` gestarteter Hintergrundprozess kann sie nicht beantworten. Dazu prüft der Harness vor der Probe die
Beschreibung der Sandbox (`verify_spec`) und bei Docker den gestarteten Container (`docker inspect`).
`verify_spec` verlangt für jede Einhängung `realpath == abspath` (ein Symlink aus der Sandbox ist nie eine
Quelle), und der Harness prüft die Verzeichnisse im HOME des Agenten unmittelbar vor jedem Einhängen
(`require_real_dirs`). Jeder `git`-Aufruf auf einem Repo des Agenten läuft mit `core.fsmonitor=false`, `core.hooksPath=/dev/null`,
ohne Attributdatei und ohne globale Konfiguration, und `.git/config` wird vorher durch die Konfiguration des
Harness ersetzt (`filter.*`, `gpg.program`, `core.pager` u. a. führen sonst Befehle des Agenten aus). `BENCH_BASE`, `BENCH_RUNS` und `BENCH_HIDDEN` werden beim Start aufgelöst und
müssen selbst ohne Symlink dastehen.
**Geschlossen bei Fehler:** Besteht eine dieser Stufen nicht, oder fehlt eine Prüfung in der Ausgabe der
Probe, wirft der Harness `IsolationError`, bevor der Agent läuft, und die Kette bricht ab. Es gibt keinen Weg
„ohne Sandbox“ (`BENCH_SANDBOX=none` ist ein Fehler).

**Zwei Wege hinter einer Schnittstelle** (`BENCH_SANDBOX`):

| Weg | Wert | Stärken | Grenzen |
|---|---|---|---|
| Container (Standard) | `container` | festes Image mit Toolchain, Grenzen für Speicher, Prozesse und CPU, läuft auf anderen Hosts | braucht den Docker-Daemon, Image bauen und pflegen |
| bubblewrap | `bwrap` | kein Daemon, kein root, Start in Millisekunden | Werkzeuge vom Host (`/usr`), keine Speicher- und Prozessgrenzen, der Weg steht im Protokoll |

bwrap startet mit `--unshare-all`, `--disable-userns` (kennt die installierte Version die Option nicht, startet
bwrap nicht) und einem Seccomp-Filter (`sandbox.seccomp_filter`: neue Namensräume, Einhängen, Module, `bpf`,
`io_uring`, `perf`, Schlüsselbund, Uhr und Neustart sind gesperrt, `clone` mit `CLONE_NEW*`-Bits gibt EPERM,
`clone3` ENOSYS; nur x86_64 und aarch64, sonst startet bwrap nicht). Das ist weniger als ein Container: der Kernel des Hosts und seine Werkzeuge bleiben in Reichweite,
und es gibt keine Grenzen für Speicher und Prozesse. **Bubblewrap ist für Probeläufe gedacht; gewertete Läufe
laufen im Container.** Welcher Weg für gewertete Läufe gilt, ist eine offene Entscheidung (DEC-18, Empfehlung: Container).

**Der ghosttree-Arm erreicht einen Server auf dem Host.** Der Agent spricht über `gt.sock` (ein Unix-Socket,
von `socat` auf dem Host an den `ctx serve` der Kette gehängt) mit einem ghosttree-Server, der **nicht in der
Sandbox** läuft, sondern als Prozess des Harness-Benutzers auf `127.0.0.1`. Der Agent trägt dafür das Token der
Person `dev` im HOME (`ctx setup`) und hat damit alle Rechte dieser Person auf diesem Server: Wissen, Aufträge und
Ideen lesen und schreiben. Der Server hat eine eigene, frische Datenbank unter `$BENCH_RUNS/<kette>/gt` und ein
eigenes HOME ohne Zugangsdaten, `socat` und der Server starten mit knapper Umgebung. Die Angriffsfläche ist die
HTTP-Schnittstelle dieses `ctx`-Binaries (ein Fehler dort wäre ein Fehler auf dem Host); die anderen Arme haben
diesen Weg nicht.

**Grenzen dieser Sandbox.** Was ein Agent kosten kann, begrenzen die Modell-Erlaubnisliste und die Grenzen des
Proxys je Kette: `BENCH_PROXY_MAX_REQUESTS` (Standard 6000) und `BENCH_PROXY_MAX_TOKENS` (Standard 600 Millionen,
gezählt werden Eingabe, Ausgabe und beide Cache-Felder; erst nach jeder Antwort, es können also bis zu vier Anfragen
darüber hinaus laufen). Ist eine Grenze erreicht, antwortet der Proxy mit 429 ohne Wiederholung. Die Standardwerte
fangen einen entlaufenen Agenten ab, sie sind kein Budget; wer enger planen will, setzt beide Variablen. Der Arm `claudemem` läuft nicht
in der Sandbox (Installation und Worker brauchen Netz) und wird abgelehnt. Go-Module ohne Vendor-Verzeichnis
brauchen einen gefüllten Modul-Cache unter `$BENCH_BASE/shared/gomod` (nur lesbar eingehängt, `GOPROXY=off`);
ledgerly nutzt nur die Standardbibliothek.

## Einrichten

```bash
export BENCH_BASE=~/agentbench-data/agent-compare   # Ergebnisse, gemeinsame Binaries
export BENCH_RUNS=/var/tmp/agentcmp/runs            # Arbeitsbäume
export BENCH_SANDBOX=container                      # oder bwrap
export BENCH_IMAGE=agent-compare:local              # Image des Containers
# Schlüssel des Modells: nur für den Proxy des Harness, nie für Agenten
export ANTHROPIC_API_KEY=...                        # oder BENCH_UPSTREAM_KEY_ENV=<Name der Variablen>
# optional: BENCH_UPSTREAM_URL (Standard https://api.anthropic.com), BENCH_UPSTREAM_AUTH=bearer

image/build.sh [<claude-binary>]                    # baut agent-compare:local mit gepinntem claude
mkdir -p $BENCH_BASE/shared/ctx-bin && cp dist/ctx $BENCH_BASE/shared/ctx-bin/ctx   # nur ghosttree-Arm
```

Die Version von `claude` steht im Image. Wer sie festlegen will, gibt die Binärdatei an `image/build.sh`;
das Image steht mit seiner ID im Isolationsprotokoll.

Vor einer Messung die verdeckten Checks prüfen: Die Referenzlösung muss
bestehen, die naive Lösung muss `know` verfehlen.

```bash
python3 hidden/validate_ledgerly.py
```

Und die Isolation prüfen, ohne das Modell aufzurufen:

```bash
cd harness
python3 bench.py probe        # baut eine Wegwerf-Kette, probt vor und nach `claude --version`, schreibt isolation.json
make bench-test               # Tests; die mit Docker oder bwrap sind sonst übersprungen
```

## Messen

```bash
cd harness
python3 bench.py chain ghosttree 0                 # eine Pilotkette (Wiederholung 0 wird nicht gezählt)
python3 run_campaign.py --ledgerly-reps 8 --nurlearn-reps 0 --max-par 12
python3 analyze.py                                 # Tabelle, Kontraste, Mechanismus
python3 analyze.py --project nurlearn
python3 bench.py regrade <kette>                   # nur bei Harness-/Umgebungsfehlern
python3 bench.py cleanup                           # eigene, verwaiste Sandbox-Container nach Label entfernen
python3 bench.py cleanup <kette>                   # alle eigenen Container dieser Kette
```

Je Kette liegen unter `$BENCH_BASE/results/<kette>/`: `records.jsonl`
(eine Zeile je Session mit Kosten, Tokens, Zügen, Bewertung,
Mechanismus, geladenen Instruktionsdateien), die Transkripte, die stdout-JSONs
und je Folgesession der Patch gegen den Schnappschuss.

## Fallen, die der Harness abfängt

- **CLAUDE.md aus Elternverzeichnissen:** Claude Code lädt `CLAUDE.md` und
  `.claude/CLAUDE.md` aller Vorfahren des Arbeitsverzeichnisses. Liegt
  `BENCH_RUNS` unter dem echten HOME, landet die persönliche
  `~/.claude/CLAUDE.md` in jedem Arm. Der Harness protokolliert je Session
  die geladenen Dateien (`instruction_files`) und markiert alles Fremde als
  `isolation_violations`.
- **Selbst angelegtes Gedächtnis:** Auf „merk dir das“ legt der Agent auch
  ohne Auto-Memory selbst `CLAUDE.md` oder Dateien im Auto-Memory-Pfad an.
  In allen Armen außer `native` entfernt der Harness das nach jeder Session
  und protokolliert es.
- **Unix-Sockets:** In der Sandbox ist `/tmp` ein kurzer tmpfs (`exec`, damit Go-Testbinaries laufen),
  weil Tests Sockets darunter binden (`sun_path` ≤ 108 Byte). Der Socket des Proxys liegt unter
  `$BENCH_RUNS/<kette>/sock/`.
- **Aufräumen nach Kennung:** Container tragen die Labels `bench.run=<kette>`, `bench.owner=<uid>` und
  `bench.pid=<harness-prozess>` und werden danach entfernt, nie über ein Muster in Prozessen oder Umgebungen.
  `bench.py cleanup` ohne Kennung entfernt nur eigene Container, deren Harness nicht mehr läuft.
- **Modellidentität:** Ein Aufruf zählt nur, wenn das Hauptmodell in
  `modelUsage` ein `canonicalModel` mit Präfix `claude-opus-5-5` hat.
  Helfer sind nur Haiku 4.5/5.5 und Sonnet 5.5.

## PR-Replay-Runner

`replay/` fährt eine Kette des sequenziellen PR-Replays (Arm × Wiederholung × Repo) über eine Aufgabenliste. Konzept:
ghosttree-Dokument `konzept-benchmark-umbau-sequenzielles-replay` (Abschnitte 1, 3, 4, 6, Arbeitspakete B3/B4). Der Runner startet
kein Modell und keine Container selbst; Agent, Bewerter und Hintergrundarbeit sind Schnittstellen (`replay/interfaces.py`), die B4
mit der Sandbox verdrahtet. Tests und Trockenläufe nutzen Schein-Agent und Schein-Bewerter (`replay/mocks.py`).

```bash
python3 -m unittest discover -s tests -p 'test_replay_runner*.py'     # offline, wenige Sekunden
python3 -m replay.cli dry --tasks tasks.jsonl --mirror spiegel.git --out /var/tmp/replay-dry --arms vanilla,md --block 5
```

**Je Aufgabe k:** Klon nur bis `base_k` (`git init`, `git fetch <spiegel> <base>`, keine Tags, nur `refs/heads/main`; `FETCH_HEAD`
mit dem Spiegelpfad wird entfernt) → Prüfung (`git cat-file -e` scheitert für den Merge dieser und aller späteren Aufgaben,
`for-each-ref` zeigt nur `main` auf `base_k`; sonst bricht die Kette mit `ReplayIntegrityError` ab) → Gedächtnis aus k−1 einsetzen →
Rate-Gate → Sitzung → Arbeitsstand als Patch (`git add -A`, `git diff --binary --cached base_k`, Repo-Konfiguration vorher durch
`reset_git_config` ersetzt) → Hintergrundarbeit abwarten → Gedächtnis sichern → bewerten → Klon verwerfen.

### tasks.jsonl

Eine Zeile je Aufgabe, ein JSON-Objekt (`replay/schema.py`, `load_tasks`):

| Feld | Pflicht | Bedeutung |
|---|---|---|
| `repo` | ja | Repo-Name; eine Kette gehört zu genau einem Repo |
| `pr` | ja | PR-Nummer (ganze Zahl, je Repo eindeutig) |
| `base` | ja | volle Commit-Kennung (Eltern-Commit des Merges), Kleinbuchstaben-Hex, 40 oder 64 Zeichen |
| `merge` | ja | volle Kennung des Merge-Commits; fehlt im Klon |
| `position` | ja | Reihenfolge in der Kette (ganze Zahl, je Repo eindeutig, aufsteigend nach Merge-Zeit) |
| `klasse` | ja | `I` oder `II` (Klasse III fällt vorher heraus) |
| `schicht` | ja | `wissensabhängig` oder `lokal` |
| `prompt` oder `prompt_file` | eines | Aufgabentext; `prompt_file` relativ zur tasks.jsonl, nur darunter |
| `contract` oder `contract_file` | bei Klasse II | Schnittstellenvertrag; wird an den Aufgabentext gehängt |
| `prompt_hash` | nein | sha256 über den Text, den der Agent bekommt (`Task.agent_text()`: Auftrag, bei Klasse II mit Vertrag); stimmt er nicht, bricht das Laden ab |
| `files` | nein | Dateiliste des echten PRs für den Arm `orakel`; fehlt sie, zieht der Runner `git diff --name-only base merge` aus dem Spiegel |
| `variant` | für `--grader repo` | Variante der Pipeline (`relaxed`, ...): `<Repo>/hidden/<variant>/pr<N>/` unter `$BENCH_PRIVATE` trägt die verdeckten Tests |

Weitere Felder bleiben in `Task.extra`. Die Datei enthält Aufgabentexte und Hashes privater Repos und gehört nie ins Repo.

### Arme (`replay/arms.py`)

| Arm | Gedächtnispfade (feste Liste) | HOME | Zusatz |
|---|---|---|---|
| `vanilla` | keine | je Aufgabe frisch, das alte ins Archiv | Auto-Memory aus |
| `native` | `home:.claude/projects/*/memory`, `home:.claude/CLAUDE.md` | bleibt | Auto-Memory an |
| `md` | `work:CLAUDE.md`, `work:docs/agent-notes.md` | bleibt | Auto-Memory aus, fester Zusatz im Aufgabentext |
| `ghosttree` | `aux:gt` (Datenverzeichnis des Servers der Kette) | bleibt | Auto-Memory aus, danach `ctx watch --once` |
| `ghosttree+native` | beide Listen | bleibt | Auto-Memory an, `ctx watch --once` |
| `orakel` | keine | frisch | Dateiliste des echten PRs im Aufgabentext |

Wurzeln: `home` (HOME des Agenten), `work` (Klon), `aux` (Hilfsverzeichnis der Kette). Unter `home` und `aux` ersetzt das Einsetzen den
Bestand genau; im Repo (`work`) legt es nur die Dateien des Schnappschusses darüber, andere Dateien des Repos bleiben stehen. Was
überschrieben wird, geht vorher nach `runs/<lauf>/discarded/`. Symlinks in Gedächtnispfaden werden nie gefolgt und nicht gesichert; beim Einsetzen und Archivieren muss jede Pfadkomponente unter der Wurzel ein echtes Verzeichnis sein (`require_real_dirs`, zusätzlich realpath-Prüfung), sonst bricht die Kette mit `IsolationError` ab.

### Ausgabeverzeichnis

```text
<out>/chains/<arm>-<r>/state.json     Position, Schritte, Schnappschüsse, Lauf-IDs (je Repo ein eigenes <out>)
<out>/chains/<arm>-<r>/{home,work,aux}
<out>/runs/<arm>-<r>-p<NNN>-a<n>/     meta.json, patch.diff, memory/ (manifest.json + files/), discarded/, home/, aborted.patch
```

`meta.json` trägt Arm, Aufgabe, Versuch, `outcome` (`gelöst`, `gescheitert`, `vertragsbruch`, `infrastruktur`), `counts_as_failed`,
bei Infrastruktur `infra.reason`, die Prüfung des Klons (`git_check`), Hashes von Patch, Prompt und Gedächtnis und die Verbrauchsfelder
`usage.session` und `usage.background` (Platzhalter `null`, bis der Proxy sie füllt). `status` ist `ok`, `infra` oder `aborted`.

**Wiederaufnahme:** `state.json` wird nach jedem Schritt atomar geschrieben. Ein Abbruch mitten im Schritt (Ausnahme oder hart beendet)
sichert den Klon als `aborted.patch`, markiert den Lauf `aborted` und lässt die Position stehen; der nächste Aufruf beginnt diesen Schritt mit
einem neuen Lauf. Eine Kette lässt sich nur mit derselben Aufgabenliste fortsetzen (Hash in `state.json`).
**Infrastruktur:** Läufe mit Ausgang `infrastruktur` (Fehler des Agenten oder der Hintergrundarbeit als `InfraError`, `infra_error` im
Ergebnis) werden bis `max_infra_retries` Mal wiederholt, nie bewertet und nie als `gescheitert` gezählt; danach steht die Kette auf
`infra_blocked` an derselben Position. Zeitüberschreitung der Sitzung selbst zählt inhaltlich (präregistriert).

### Planer und Rate-Gate

`replay/campaign.py`: Blöcke von `block_size` Aufgaben je Kette werden runderweise verschränkt, die Reihenfolge der Ketten rotiert je
Runde; Ketten einer Runde dürfen parallel laufen (`max_par`). `replay/rategate.py`: Mindestabstand, Sitzungen je Minute und
Abkühlzeit nach Infrastrukturfehlern; der Runner ruft `gate.acquire()` vor jeder Sitzung.

### Anschluss des echten Agenten (B4)

Ein Agent ist ein Objekt mit `run(ctx) -> AgentResult` (`SessionContext`: Host-Pfade `work`, `home`, `aux`, Prompt, Umgebungshinweise). Er
hängt `work` und `home` in eine Sandbox aus `sandbox.make_sandbox` ein, ruft `box.guarded(...)` und meldet Verbrauch und Infrastrukturfehler zurück.
Optional `prepare_chain(chain_dir, roots)` (Server und `ctx setup` des ghosttree-Arms) und `finish_chain`. `CtxWatchBackground(execute=...)` bekommt
die Ausführung in der Sandbox von außen und verlangt sie (ohne `execute` ValueError; Host-Lauf nur mit `allow_host=True`, leere Umgebung, fremdes cwd); für den Arm ghosttree muss der Server vor dem Schnappschuss ruhen (`aux/gt` wird kopiert).
Für Patch und Git auf dem Stand des Agenten gibt es `SandboxGit(kind, scratch)` (Sandbox ohne Netz); `HostGit` ist nur für Probeläufe.

### Echte Arme in der Sandbox (B4)

`replay/real.py` verdrahtet die sechs Arme mit der Container-Sandbox (nur `container`; bwrap ist hier nicht vorgesehen). Voraussetzungen
wie oben (Docker, Image, `go`) und der Schlüssel des Modell-Proxys. Ohne Schlüssel startet keine Kette (`ModelProxy.require_key`).

```bash
cd bench/agent-compare
python3 -m replay.cli exercise --dest /var/tmp/replay-ex            # Übungsrepo mit drei PRs, Spiegel, tasks.jsonl
export ANTHROPIC_API_KEY=...                                         # nur der Proxy liest ihn
python3 -m replay.cli real --tasks /var/tmp/replay-ex/tasks.jsonl --mirror /var/tmp/replay-ex/mirror.git \
    --out /var/tmp/replay-out --ctx-bin /var/tmp/replay-ctx --build-ctx --model claude-haiku-5-5 \
    --price 1.0,5.0,0.1,1.25 --arms vanilla,native,md,ghosttree,ghosttree+native,orakel --block 5 --max-par 2
```

`--model` ist das Modell der Sitzungen und der Hintergrundarbeit (`RealConfig.model`); die Erlaubnisliste des Proxys (`BENCH_PROXY_MODELS`)
muss es nennen. `--price` (USD je Million Token: Eingabe, Ausgabe, Cache lesen, Cache schreiben) füllt `cost_usd`; ohne sie bleibt es `null`
und nur die Token stehen in `meta.json`. `--build-ctx` baut `ctx` aus diesem Checkout (`go build ./cmd/ctx`, statisch, Linux).
`--grader exercise` bewertet nur das Übungsrepo (`replay/exercise.py`: Testdateien des echten PRs über Basis plus Patch, `go test ./...` im Container
ohne Netz); `--grader repo` ist der echte Bewerter der Zielrepos mit verdeckten Tests (Abschnitt 8 der Pipeline; `--hidden <Ordner>` übersteuert den Ort der verdeckten Tests). Testdateien des Agenten (`*_test.go`) sieht dieser Bewerter nicht: eine Testfunktion des Agenten mit demselben Namen wie
eine des echten PRs in einer anderen Datei bräche sonst den Bau (`TestMerge redeclared`), obwohl die Lösung stimmt.

**Erster Lauf mit echtem Modell (REQ-888).** Ohne eigenen Schlüssel über einen lokalen Weiterleiter: `BENCH_UPSTREAM_URL=http://127.0.0.1:<Port>`,
`BENCH_UPSTREAM_KEY_ENV=<Variable mit einem Platzhalter>` (Loopback, daher erlaubt der Proxy `http`). Der Upstream verteilt auf mehrere Konten; für Kosten
steht `--price` aus der Preisliste, der Proxy zählt nur Token. Im ghosttree-Arm bleibt destilliertes Wissen `quarantined` und wird nicht ausgeliefert, solange es nur ein Konto gibt und niemand es freigibt.
**Ausdrückliche Annahme des Benchmarks (DEC-72):** Beide ghosttree-Arme (`approve_distilled=True` in `replay/arms.py`) lassen nach dem Destiller
jeden neuen Eintrag der Kette freigeben, als nähme ein Mensch jeden Vorschlag an: `ctx review approve --all --project <Projekt der Kette>`, mit dem
Zugang der Kette gegen den Server der Kette (er läuft dafür kurz wieder; Reihenfolge: Collector, Gärtner, Server aus, Destiller, Server an, Freigabe,
Server aus, Schnappschuss). `meta.json` trägt `background.approved` (Zahl der Einträge) und `approve_rc`, das Protokoll liegt als `approve.log` im Lauf.
Ohne diese Annahme trüge der Weg Sitzung k → k+1 nur, was der Agent selbst mit `context_remember` ablegt.

**Sitzung.** Je Aufgabe ein frischer Container (`guarded`: Probe, Agent, Probe in frischer Instanz). `home` liegt als `/home/agent`, `work` als
`/work` (Arbeitsverzeichnis, daher bleibt der Pfad des Auto-Memory `~/.claude/projects/-work/memory` gleich), der Ordner `sock/` nur lesbar als `/run/bench`.
Der Agent trägt ein Laufkennzeichen, keinen Schlüssel. `isolation.json` liegt im Lauf, sein Hash in `meta.json` (`isolation_sha256`). Weitere Belege im Lauf:
`stdout.json`, `stderr.txt`, `transcript.jsonl`. Der Go-Cache ist je Sitzung frisch (Kopie eines vom Host vorgewärmten Caches) und danach weg: Er wäre sonst ein
Kanal für Notizen über Aufgaben hinweg. Dateien darin, die nicht wie Cache-Einträge heißen, gehen als `gocache-foreign/` in den Lauf (Befund in `agent_notes`).
Git auf dem Stand des Agenten läuft über `SandboxGit` (Container ohne Netz).

**ghosttree-Arm.** Der Server der Kette läuft in einem zweiten Container (`ServerContainer`) mit denselben Regeln wie eine Sitzung (kein Netz, nur lesbare Wurzel,
keine Capabilities, kein root, Grenzen). `ctx serve` lauscht dort auf Loopback, davor ein `socat` mit Unix-Socket `sock/gt.sock`; die Sitzung erreicht ihn über
eine Weiterleitung auf `127.0.0.1:18474`. Die Datenbank liegt unter `aux/gt`, das Datenverzeichnis des Gedächtnisses. Ein Konto `dev` (`ctx account add`, ein Token)
wird beim Aufbau der Kette angelegt, `ctx setup` und `ctx install claude` laufen im HOME des Agenten, und beim ersten Schritt macht `ctx project claim` das Repo zum Projekt
des Servers (ohne Projekt blanken Server die Sitzungen, und Destiller und Gärtner sähen nichts). Alle Arme bekommen im Klon denselben `origin` (`https://github.com/<repo>.git`,
nie geholt, ein reservierter Host wie `example.invalid` zählte dort als Wegwerf-Remote).

Der Server läuft nur während der Sitzung und der Hintergrundarbeit. Nach jeder Sitzung: `ctx watch --once` (Collector, bei laufendem Server; `CtxWatchBackground` mit `execute`
in der Sandbox, `/work` ist dort ein sauberer Klon bei `base_k` aus dem Spiegel mit `origin`, nicht der Klon des Agenten), der Gärtner `ctx garden check-knowledge --mode api`
(ein Client des Servers, Zustand in `aux/gt/garden-state.json`), dann wird der Server geordnet beendet (SIGTERM, danach `docker stop`) und der Destiller `ctx distill-sessions`
läuft direkt auf der Datenbank. Erst dann ruft der Runner `quiesce` (der Server ist weg, sonst `IsolationError`) und kopiert das Gedächtnis. Nach einem Abbruch stoppt der Runner ihn ebenfalls.

**Kosten.** Der Proxy kennt zwei Laufkennzeichen je Kette: das des Agenten (Phase `session`) und das des Servers (Phase `background`, als Schlüssel in `gt-config/ghosttree/llm.json`, einem vom Harness geschriebenen Verzeichnis, das Server und Werkzeugschritte nur lesbar sehen (`XDG_CONFIG_HOME`; geschrieben ohne Symlink-Folgen, `real.write_private`)).
Der Server erreicht den Proxy über denselben Unix-Socket. `meta.json` trägt `usage.session` (Verbrauch der Sitzung) und `usage.background` (alles, was das Hintergrundkennzeichen seit Beginn
der Sitzung verbraucht hat: Destiller, Gärtner, auch ein Aufruf des Servers während der Sitzung), je mit `requests`, `input_tokens`, `output_tokens`, `cache_tokens` (und getrennt
`cache_creation_tokens`/`cache_read_tokens`) und `cost_usd`. Die Aufschlüsselung je Anfrage steht in `chains/<kette>/proxy-usage.jsonl` (Feld `phase`). Der Server startet mit `--explain off`
(die „Kurz erklärt“-Notizen sind für Leser gedacht und kein Teil des Arms).

**Notizdateien des md-Arms.** `CLAUDE.md` und `docs/agent-notes.md` sind Gedächtnis, nicht Lösung: der Runner reicht dem Bewerter den Patch ohne diese Pfade (`ArmSpec.ignore_in_grading`,
`replay/patchfilter.py`); `patch.diff` im Lauf bleibt vollständig, `meta.json` trägt beide Hashes (`patch_sha256`, `graded_patch_sha256`).

**Tests.** `tests/test_replay_real.py`: ohne Docker (Phasen im Proxy, Hooks des Runners, Beschreibung des Dienst-Containers) und mit Docker und `go` (Dienst-Container ohne Netz, ruht vor dem
Schnappschuss; `SandboxGit` gegen Docker; je eine Kette über drei Aufgaben für `vanilla` und `ghosttree`). Hinter dem Proxy steht dabei ein Schein-Upstream (`tests/fake_anthropic.py`) auf Loopback:
Claude Code, `ctx`, Server und Container laufen echt, nur das Modell fehlt. Das belegt den Aufbau, nicht die Wirkung des Gedächtnisses; die Wirkung zeigt nur ein Lauf mit echtem Modell.

## Auswertung (B5: Manipulationscheck und Statistik)

Reines Python, nur Standardbibliothek (numpy, scipy und statsmodels fehlen auf den Zielrechnern). Kein Modell, kein Netz.

```bash
cd bench/agent-compare
python3 -m replay.cli manip  --runs <laufverzeichnis> [--force]        # manip.json je Lauf
python3 -m replay.cli report --runs <laufverzeichnis> --tasks tasks.jsonl [--diffs <diffs>] [--out bericht.md] [--json r.json]
```

`--runs` ist das `--out` eines Replay-Laufs und darf mehrfach stehen (bei doppelten Läufen gewinnt der spätere). `report` schreibt fehlende
`manip.json` selbst. Läufe ohne `isolation_sha256`, Infrastruktur-Läufe und Abbrüche zählen nicht (`--no-isolation-check` nur für Trockenläufe); der Bericht nennt die Zahlen.
Der echte Diff je Aufgabe liegt in einem privaten Verzeichnis als `<pr>.diff` (`pr-<pr>.diff` und `<repo>-<pr>.diff` gehen auch). Ohne ihn ist „passend“
unbekannt und die Manipulation „nicht prüfbar“, nie stillschweigend „gelungen“.

### manip.json (`replay/manip.py`)

Je Lauf `runs/<id>/manip.json` mit vier Größen. Quellen je Arm:

| Größe | ghosttree | native | md |
|---|---|---|---|
| angekommen | Hook-Ausgaben `SessionStart` und `UserPromptSubmit` im Transkript | geladene Auto-Memory-Dateien (Anweisungsdatei Typ AutoMem) | geladene `CLAUDE.md` und gelesene `docs/agent-notes.md` |
| gesucht | `context_search`, `context_get` | Lesezugriffe im Memory-Verzeichnis | Lesezugriffe und `grep` auf `CLAUDE.md` und die Notiz |
| aufgegriffen | Bezeichner eines Eintrags im späteren Tun | ebenso | ebenso |
| passend | erst in der Auswertung, gegen den Diff | ebenso | ebenso |

- **ghosttree und KN-5941:** `SessionStart` trägt oft nur den Zeiger „Also in scope, not shown …“ (zählt als `zeiger`, nicht als Eintrag); der Inhalt kommt meist über
  `UserPromptSubmit`. PreToolUse-Hinweise stehen getrennt als `nachladen` und zählen nicht als angekommen.
- **Bestätigung (KN-4511):** Die Zeichen der Hooks im Transkript werden mit `context_delivery_log` der Server-Datenbank der Kette abgeglichen (Zeilen der Sitzung mit `via` bootstrap und relevance,
  Schnappschuss `memory/files/aux/gt/ghosttree.db`). `bestaetigung.status` ist `bestaetigt`, `abweichend` (die Auswertung zählt den Lauf dann nicht als angekommen) oder `ohne_db`.
  Bei native und md vergleicht der Check, ob der eingesetzte Schnappschuss des Vorschritts Gedächtnis enthielt und die Sitzung es geladen hat.
- **Einträge:** bei ghosttree die Listenpunkte der Hook-Ausgabe, bei native und md die Absätze und Listenpunkte der Dateien. Ein `cat`-Aufruf mit mehr Ausgabe als die Notiz zählt nur mit dem Stand der Notiz
  zu Sitzungsbeginn. Die feste Anweisungsdatei der Installation (`~/.claude/CLAUDE.md` im ghosttree-Arm) ist Vorlauf, kein Gedächtnis (`vorlauf_zeichen`).
- **aufgegriffen (einfache Heuristik):** Ein Eintrag gilt als aufgegriffen, wenn mindestens min(2, Anzahl) seiner Bezeichner (Pfade, Namen mit Punkt oder Unterstrich, Binnenmajuskeln, Aufrufe `f()`, großgeschriebene
  Wörter nicht am Satzanfang; ohne die Wörter des Aufgabentexts) im Tun des Agenten nach der Ankunft vorkommen: Antworttexte, Eingaben von Edit, Write und Bash (Eingaben, die die Notizdateien selbst
  schreiben, zählen nicht). Sie überschätzt eher und ist als Obergrenze zu lesen. S1/S2 des Profil-Konzepts sind nicht umgesetzt.
- **passend (Auswertung):** Ein angekommener oder abgerufener Eintrag nennt einen Pfad oder Bezeichner des echten Diffs (Kommentarzeilen des Diffs zählen nicht). Das zweite Merkmal des Konzepts („entstand in
  einer früheren Aufgabe mit überlappenden Verzeichnissen“) ist nicht umgesetzt: die Herkunft der Einträge steht nicht in den Läufen.
- Transkripte, Hook-Ausgaben und Datenbank sind feindliche Eingaben: gelesen wird nur über `safe_file` (kein Symlink, nur reguläre Dateien), mit Grenzen für Datei, Zeile und Text; die Datenbank nur lesend
  und `immutable`, mit gebundenen Parametern.

### Statistik (`replay/analysis.py`, `replay/stats.py`)

Alles vorab Festgelegte sind Parameter mit Standardwert (Bericht nennt sie).

- **Späte Aufgaben:** Position nach dem ersten Drittel der Kette (Index ≥ max(1, N // 3)). **Lösungsrate:** je Aufgabe der Anteil gelöster Läufe eines Arms, je Arm der Mittelwert über die Aufgaben;
  Vertragsbruch und gescheitert zählen als nicht gelöst, Infrastruktur fehlt. Getrennt nach Klasse I/II und Schicht; der Vertragsbruch steht als eigene Tabelle.
- **Kontraste:** `ghosttree − native`, `ghosttree+native − native`, `ghosttree − md`. Paarvergleich je Aufgabe über die Ketten, Bootstrap über Aufgaben (Cluster: Aufgabe, Perzentilintervall, p aus dem
  Bootstrap), Holm über die drei. Das **Holm-Intervall** ist das Intervall zum Niveau 1 − α/3 (simultan gültig, konservativer als der Holm-Test); die Entscheidung trifft der Holm-Test.
- **Lernkurve:** `gelöst ~ Arm × Position`. Ein Modell mit zufälligen Effekten `(1 | Aufgabe) + (1 | Kette)` ist ohne statsmodels nicht sauber zu schätzen; die **dokumentierte Näherung** ist die logistische
  Regression mit festen Effekten (IRLS, Ridge 0,01 gegen Trennung, Position auf 0..1) mit clusterrobusten Standardfehlern je Aufgabe. Die Abhängigkeit innerhalb einer Kette bleibt unberücksichtigt, die
  Intervalle sind dort eher zu eng. Berichtet wird die Wechselwirkung je Arm gegen `native`.
- **Kosten je gelöster Aufgabe:** Summe aus `usage.session` und `usage.background` der späten Läufe durch die Zahl der gelösten (USD, wenn jede Sitzung `cost_usd` hat, sonst Token). Das Verhältnis zweier Arme
  hat ein Bootstrap-Intervall über Aufgaben.
- **Gleichwertigkeit (Parameter `--margin`, `--cost-limit`):** nicht schlechter als −5 Punkte (untere Grenze des Holm-Intervalls) bei Kosten je gelöster Aufgabe unter +10 % (Punktschätzung, Intervall daneben).
- **Manipulation:** gelungen, wenn bei mindestens 60 % der späten, wissensabhängigen Aufgaben ein passender Eintrag angekommen ist (je Aufgabe über die Ketten gemittelt, dann über die Aufgaben;
  `--threshold`). Ausgewiesen wird auch je Lauf (`misslungen`, wenn kein passender Eintrag ankam). Die **Lesart** je Arm folgt der Tabelle des Konzepts (Abschnitt 3): der Effekt auf die Lösungsrate aller späten
  Aufgaben (Holm-Kontraste; bei `native` und `md` beschreibend gegen `vanilla`, ohne Holm) mal gelungen oder misslungen.
- **Nicht umgesetzt:** Anteil falscher Aussagen im Gedächtnis (Stichprobe, braucht ein Modell), Zeitreihe der Lernkurve je Arm.

**Tests.** `tests/test_replay_analysis.py` (manip.json an einem Fixture aus gekürzten Rauchtest-Transkripten `tests/fixtures/manip/`, an den vollständigen unter `/var/tmp/agentcmp/smoke888`, wenn vorhanden;
passend, Lesart, Bericht aus Schein-Daten) und `tests/test_replay_analysis_sim.py` (Simulation mit bekanntem Effekt: gefunden, Überdeckung, Fehlerniveau; logistische Regression; Holm).
