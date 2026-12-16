package store

import (
	"regexp"
	"strings"
)

// Release promotions and back-merges (REQ-881, AC-881.6). The merge of a
// release branch into main and the merge of main back into dev carry nothing a
// workflow could learn from: every commit in them was reviewed and merged
// before. Letting all workflows run on them again costs money (the chronicle of
// PR #373 got 445,000 characters of commit text) and proposes the same things a
// second time. The dispatcher therefore starts only the chronicle for them and
// writes the other runs as skipped with SkipRelease, so that the run list shows
// "Übersprungen" with the reason instead of nothing.

// SkipRelease is the reason of a run the dispatcher did not start because the
// merge is a release promotion or a back-merge.
const SkipRelease = "release_promotion"

// chronicleBlock is the one block that still runs on such a merge: the chronicle
// writes the line about the release itself.
const chronicleBlock = "ghosttree/chronicle"

// backMergeHead matches the last part of a head branch that says what the pull
// request is, the whole of it: backmerge, backmerge-0.1.1, back-merge-v0.2,
// main-into-dev, merge-main-into-dev, main-to-dev, merge-main. A branch that
// only starts with back-merge (back-merge-handling) is a feature branch.
var backMergeHead = regexp.MustCompile(`^(back-?merge(-v?\d[\w.]*)?|(merge-)?main-(back-)?(in)?to-[\w.-]+|merge-main(-back)?)$`)

// backMergeTitle matches a title that opens, after an optional conventional
// prefix such as "chore: ", with "merge main" or "back-merge of main".
var backMergeTitle = regexp.MustCompile(`^(?:[a-z]+(?:\([^)]*\))?!?:\s*)?(?:merge\s+main\b|back-?merge\s+(?:of\s+|from\s+)?main\b)`)

// IsReleasePromotion says whether a merged pull request is a promotion of a
// release or a merge of the default branch back into dev, from what the merge
// event carries (head and base branch, title). The rule is by name, because the
// server holds no commit graph: a pull request counts when
//
//   - its head branch is release/…, or is main or master itself (the base is
//     then never that branch), or
//   - the last part of its head branch is a back-merge name (backmerge-0.1.1,
//     main-into-dev, merge-main, see backMergeHead), or
//   - its title starts with "chore(release):" or, after an optional prefix,
//     with "merge main" or "back-merge of main".
//
// A feature branch that is merely about a release has none of these names. A
// person can still start any workflow on such a merge by hand.
func IsReleasePromotion(head, base, title string) bool {
	head = strings.ToLower(strings.TrimSpace(head))
	base = strings.ToLower(strings.TrimSpace(base))
	title = strings.ToLower(strings.TrimSpace(title))
	switch {
	case strings.HasPrefix(head, "release/"):
		return true
	case (head == "main" || head == "master") && head != base:
		return true
	}
	last := head[strings.LastIndex(head, "/")+1:]
	return backMergeHead.MatchString(last) ||
		strings.HasPrefix(title, "chore(release):") ||
		backMergeTitle.MatchString(title)
}

// blockName is the block of a "uses" value or a trigger that names a block
// directly, without its version: "ghosttree/chronicle@v1" is "ghosttree/chronicle".
func blockName(uses string) string {
	name, _, _ := strings.Cut(strings.TrimSpace(uses), "@")
	return name
}

// releaseSkipFor is SkipRelease when the trigger's workflow must not start on
// this event: a merge that is a release promotion, for every workflow but the
// chronicle. "" for everything else.
func releaseSkipFor(uses string, ev WorkflowEvent) string {
	if ev.Kind != EventPRMerged || blockName(uses) == chronicleBlock {
		return ""
	}
	if IsReleasePromotion(ev.Data["head"], ev.Data["base"], ev.Data["title"]) {
		return SkipRelease
	}
	return ""
}
