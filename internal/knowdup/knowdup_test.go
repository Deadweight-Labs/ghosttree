package knowdup

import (
	"reflect"
	"testing"
)

// The two entries REQ-88 started from: one defect, two sessions, two titles.
var (
	ssrf170 = Item{ID: 170, Title: "Redirect validation occurs after the SSRF request",
		Body: "httpx.Client(follow_redirects=True) follows the whole redirect chain before the target host is checked, so a redirect to an internal address is fetched."}
	ssrf180 = Item{ID: 180, Title: "Redirected fetches are not revalidated and permit SSRF",
		Body: "With follow_redirects=True in httpx the redirect chain is followed first and the destination host is validated afterwards; an internal address behind a redirect is reached."}
	tokens = Item{ID: 191, Title: "A committed session token stays valid after it is removed",
		Body: "Deleting the token file from the working tree does not revoke the session token; it has to be rotated."}
	robots = Item{ID: 158, Title: "Robots rules must not block feed rights",
		Body: "The robots.txt disallow for the feed path was read as a ban on fetching the feed."}
)

func TestTheTwoSSRFTitlesFormOneCluster(t *testing.T) {
	pairs := Pairs([]Item{ssrf170, ssrf180, tokens, robots})
	if len(pairs) != 1 || pairs[0].A != 170 || pairs[0].B != 180 {
		t.Fatalf("pairs = %+v, want exactly 170/180", pairs)
	}
	if got := Clusters(pairs); !reflect.DeepEqual(got, [][]int64{{170, 180}}) {
		t.Fatalf("clusters = %v", got)
	}
}

func TestUnrelatedEntriesAreNotPairs(t *testing.T) {
	if pairs := Pairs([]Item{tokens, robots}); len(pairs) != 0 {
		t.Fatalf("pairs = %+v, want none", pairs)
	}
}

// A shared topic is not a shared finding: one word in common is not enough.
func TestOneSharedWordIsATopicNotADuplicate(t *testing.T) {
	a := Item{ID: 1, Title: "SSRF check on avatars", Body: "Avatars are fetched through a proxy with a size limit."}
	b := Item{ID: 2, Title: "SSRF in webhooks", Body: "Webhook targets are resolved once and pinned to the address."}
	if pairs := Pairs([]Item{a, b}); len(pairs) != 0 {
		t.Fatalf("pairs = %+v, want none", pairs)
	}
}

func TestMeasureCountsRedundantEntries(t *testing.T) {
	third := Item{ID: 216, Title: "SSRF through a redirect before the host check",
		Body: "The redirect chain of httpx with follow_redirects=True is walked before the host is validated; internal addresses behind a redirect are reached."}
	r := Measure([]Item{ssrf170, ssrf180, third, tokens, robots})
	if r.Items != 5 || r.Clusters != 1 || r.Involved != 3 || r.Redundant != 2 || r.Largest != 3 {
		t.Fatalf("report = %+v", r)
	}
	if r.Share < 0.39 || r.Share > 0.41 {
		t.Fatalf("share = %v, want 2 of 5", r.Share)
	}
}

func TestMeasureOfNothingIsZero(t *testing.T) {
	if r := Measure(nil); r != (Report{}) {
		t.Fatalf("report = %+v", r)
	}
}

// Words that every entry uses say nothing; the index must not turn them into
// n squared pairs.
func TestAWordEveryEntryUsesIsNoEvidence(t *testing.T) {
	var items []Item
	for i := int64(1); i <= 120; i++ {
		items = append(items, Item{ID: i, Title: "unique" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + "zzq", Body: "common words everywhere including redirect validation"})
	}
	if pairs := Pairs(items); len(pairs) > 0 {
		t.Fatalf("%d pairs from a shared boilerplate", len(pairs))
	}
}
