# Rubrik für Aufgabentexte, Version 1

Du bekommst Titel und Beschreibung eines gemergten Pull Requests. Schreibe daraus den Auftrag, den ein Auftraggeber
einem Entwickler gibt, der das Projekt noch nicht kennt und die Lösung selbst finden soll. Der Auftrag beschreibt, WAS
gewünscht ist, nicht WIE es umzusetzen ist.

## Was der Text leisten muss

1. Er nennt den Anlass (das Problem oder den Wunsch) in ein bis zwei Sätzen und danach das Verhalten, das nach der Arbeit
   gelten soll, so konkret, dass man es prüfen kann.
2. Er nennt Regeln, Grenzfälle und Fehlerfälle, wenn der PR-Text sie als Anforderung nennt (Grenzwerte, Fehlermeldungen,
   Statuscodes, Rückwärtskompatibilität).
3. Schnittstellen, die ein Aufrufer von außen sieht, bleiben im Text, wenn der PR-Text sie nennt: HTTP-Methode und Route,
   Felder von Anfrage und Antwort, Befehlszeilen und Optionen, Dateiformate, Konfigurationsschlüssel. Sie gehören zum WAS.
4. Er ist allein verständlich. Keine Verweise auf andere PRs, Issues, Commits, Review-Kommentare oder frühere Absprachen.
5. Er umfasst drei bis zehn Sätze Fließtext, bei mehreren getrennten Anforderungen darf eine kurze Aufzählung folgen, und hat
   höchstens 300 Wörter, auch wenn der PR-Text länger ist: Wähle, was für das beobachtbare Verhalten zählt, und lass Nebensachen weg.
   Keine Überschriften, keine Einleitung, kein Schlusswort. Ausgegeben wird nur der Auftragstext.
6. Er ist auf Deutsch. Fachwörter und Namen von Schnittstellen bleiben, wie sie im PR-Text stehen.
7. Er ist als Auftrag formuliert (zum Beispiel „Das System soll …“, „Der Endpunkt muss …“), nicht als Bericht über getane Arbeit.

## Was nicht hineindarf

1. Der Lösungsweg: Aufbau der Umsetzung, Algorithmus, Bibliothek, Reihenfolge von Arbeitsschritten, Aufteilung in Module.
2. Namen von Dateien, Verzeichnissen oder Paketen, in denen die Lösung steht, und Namen neu entstehender Funktionen, Typen,
   Methoden, Konstanten oder Variablen.
3. Code: keine Codeblöcke, keine Diffs, keine Signaturen, keine Funktionsaufrufe.
4. Namen von Tests oder Testfällen und Hinweise darauf, welche Tests geschrieben oder geändert wurden.
5. Der Stand nach der Lösung: keine Sätze wie „wurde in X geändert“ oder „ich habe …“, keine Migrations- oder Commit-Nummern.
6. Lob, Füllwörter, Zusicherungen zur Qualität und Bewertungen der Lösung.

## Fehlt im PR-Text etwas

Fehlt dem PR-Text das Verhalten oder ein Detail, erfinde nichts dazu. Beschreibe, was der PR-Text hergibt, in der Allgemeinheit,
in der er es sagt. Ist er zu knapp für drei Sätze, genügen weniger.
