package store

import "fmt"

// The inbox entries of workflows (REQ-847): the proposals of one run and the
// hints. Inbox in inbox.go collects them with the rest.

func proposalsEntry(g ProposalGroup) InboxEntry {
	return InboxEntry{Kind: InboxProposals, ID: g.RunID, Ref: fmt.Sprintf("run:%d", g.RunID), Project: g.Project, Title: g.Workflow, State: InboxOpen,
		CreatedAt: g.At, At: g.At, Count: len(g.Items), Items: g.Items, Source: g.Workflow}
}

func hintEntry(h InboxHint) InboxEntry {
	title := h.Title
	if title == "" {
		title = h.Code
	}
	return InboxEntry{Kind: InboxHintKind, ID: h.ID, Ref: fmt.Sprintf("hint:%d", h.ID), Project: h.Project, Title: oneLine(title, 200), Reason: h.Code, State: InboxOpen,
		CreatedAt: h.CreatedAt, At: h.CreatedAt, Source: h.Source}
}
