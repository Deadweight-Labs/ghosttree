package workflow

import (
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// ReviewExemptBranchPrefixes are the head branches whose pull requests need no
// request (KN-5766): a fix, a hotfix, and what bots and the release process open.
// A pull request from any other branch that names no request, and whose package
// holds none, is shown as action required. The list is a variable so that an
// operator or a test can extend it; a per-workflow setting would need a new key
// of the definition and its block view, which this change leaves out.
var ReviewExemptBranchPrefixes = []string{"fix/", "hotfix/", "dependabot/", "renovate/"}

// reviewExempt says whether a pull request needs no request: its branch starts
// with one of ReviewExemptBranchPrefixes, or GitHub lists its author as a bot.
func reviewExempt(pr *store.WorkflowPR) bool {
	if pr == nil {
		return false
	}
	if pr.AuthorBot {
		return true
	}
	head := strings.ToLower(strings.TrimSpace(pr.Head))
	for _, p := range ReviewExemptBranchPrefixes {
		if p != "" && strings.HasPrefix(head, strings.ToLower(p)) {
			return true
		}
	}
	return false
}

// ReleaseBranchPrefix starts the head branch of a release pull request. It is no exemption: the
// review reads the requests of the pull requests it brings from dev to main (reviewScope).
const ReleaseBranchPrefix = "release/"

func isReleaseBranch(head string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(head)), ReleaseBranchPrefix)
}
