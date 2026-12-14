package garden

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// A cut in the middle of a letter would put broken text in the prompt.
func TestThePartnerExcerptIsCutOnARuneBoundary(t *testing.T) {
	long := strings.Repeat("ä", suspectExcerpt+50)
	partner := suspectEntry(180, "Partner", long)
	text := suspectsText([]Entry{suspectA}, []Suspect{{Entry: 170, Partner: partner}})
	if !strings.Contains(text, "[gekürzt]") || !utf8.ValidString(text) {
		t.Fatalf("excerpt cut badly: valid=%v", utf8.ValidString(text))
	}
}

func suspectEntry(id int64, title, body string) Entry {
	return Entry{ID: id, Type: "pitfall", Title: title, Body: body}
}

var (
	suspectA = suspectEntry(170, "Redirect validation occurs after the SSRF request",
		"httpx.Client(follow_redirects=True) follows the whole redirect chain before the target host is checked, so a redirect to an internal address is fetched.")
	suspectB = suspectEntry(180, "Redirected fetches are not revalidated and permit SSRF",
		"With follow_redirects=True in httpx the redirect chain is followed first and the destination host is validated afterwards; an internal address behind a redirect is reached.")
	suspectC = suspectEntry(191, "A committed session token stays valid after it is removed",
		"Deleting the token file from the working tree does not revoke the session token; it has to be rotated.")
)

func knownOf(es ...Entry) map[int64]Entry {
	m := map[int64]Entry{}
	for _, e := range es {
		m[e.ID] = e
	}
	return m
}

// The partner may live in another package: the pair is still offered, once,
// and the partner's text travels with it so that a quote can be taken.
func TestAPairAcrossPackagesIsOfferedOnceWithThePartnersText(t *testing.T) {
	pkgs := []Package{{Name: "a", Entries: []Entry{suspectA, suspectC}}, {Name: "b", Entries: []Entry{suspectB}}}
	got := FindSuspects(pkgs, knownOf(suspectA, suspectB, suspectC))
	if len(got[0]) != 1 || got[0][0].Entry != 170 || got[0][0].Partner.ID != 180 || len(got[1]) != 0 {
		t.Fatalf("suspects = %+v", got)
	}
	pkgs[0].Suspects = got[0]
	prompt := PackagePrompt(pkgs[0], "p", 20)
	for _, want := range []string{"Duplikatverdacht", "KN-170 ~ KN-180", "=== PARTNER #180", "follow_redirects=True in httpx"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
}

func TestAPackageWithoutSuspectsGetsNoExtraText(t *testing.T) {
	pkgs := []Package{{Name: "a", Entries: []Entry{suspectA, suspectC}}}
	got := FindSuspects(pkgs, knownOf(suspectA, suspectC))
	if len(got[0]) != 0 {
		t.Fatalf("suspects = %+v", got)
	}
	if strings.Contains(PackagePrompt(pkgs[0], "p", 20), "Duplikatverdacht") {
		t.Error("a package without suspects pays for the paragraph")
	}
}

// A duplicate that the model confirms is a proposal with both quotes, staged
// and never merged: the relation path is the existing one.
func TestAConfirmedSuspectBecomesAStagedNoteWithBothQuotes(t *testing.T) {
	rel := Relation{Kind: Duplicate, IDs: []int64{170, 180}, Reason: "same defect",
		Quotes: map[int64]string{170: "follows the whole redirect chain", 180: "the redirect chain is followed first"}}
	k := RelationProposal("p", rel, map[int64]string{170: suspectA.Title, 180: suspectB.Title})
	if k.Confidence != "staged" || k.Harness != Harness {
		t.Fatalf("note = %+v", k)
	}
	for _, want := range []string{"follows the whole redirect chain", "the redirect chain is followed first", "Duplikat?"} {
		if !strings.Contains(k.Title+k.Body, want) {
			t.Errorf("note lacks %q", want)
		}
	}
}
