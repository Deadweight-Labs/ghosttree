package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/client"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func TestChronicleCLIPrintsTheTimelineAndTheDocument(t *testing.T) {
	st := moveCLIFixture(t)
	for _, e := range []store.ChronicleEntryRow{
		{Project: cliHere, Branch: "main", Kind: store.ChronicleEntry, Headline: "Auf main", Body: "Ein Satz.", Refs: []string{"PR#3"}, OpenAfter: []string{"Noch offen"}},
		{Project: cliHere, Branch: "dev", Kind: store.ChronicleChapter, Headline: "Kapitel auf dev", Auto: true},
	} {
		if _, err := st.InsertChronicle(e); err != nil {
			t.Fatal(err)
		}
	}
	do := func(args ...string) (int, string) {
		var out bytes.Buffer
		code := run(args, &out)
		return code, out.String()
	}
	code, out := do("chronicle", "--project", cliHere)
	if code != 0 || !strings.Contains(out, "Auf main") || !strings.Contains(out, "Kapitel auf dev") || !strings.Contains(out, "[automatic, unchecked]") || strings.Contains(out, "Ein Satz.") {
		t.Fatalf("table: %d %s", code, out)
	}
	code, out = do("chronicle", "--project", cliHere, "--branch", "main", "--full")
	if code != 0 || strings.Contains(out, "Kapitel auf dev") || !strings.Contains(out, "Ein Satz.") || !strings.Contains(out, "open: Noch offen") || !strings.Contains(out, "PR#3") {
		t.Fatalf("main: %d %s", code, out)
	}
	code, out = do("chronicle", "--project", cliHere, "--since", "7d", "--kind", "chapter", "--json")
	if code != 0 {
		t.Fatalf("json: %d %s", code, out)
	}
	var env struct {
		OK   bool                 `json:"ok"`
		Data client.ChronicleList `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || !env.OK || len(env.Data.Entries) != 1 || env.Data.Entries[0].Headline != "Kapitel auf dev" {
		t.Fatalf("envelope: %v %s", err, out)
	}
	if code, out := do("chronicle", "--project", cliHere, "--since", "gestern"); code == 0 {
		t.Fatalf("a bad since must fail: %s", out)
	}
	if code, out := do("chronicle", "extra"); code != 2 || !strings.Contains(out, "usage: ctx chronicle") {
		t.Fatalf("usage: %d %s", code, out)
	}
}
