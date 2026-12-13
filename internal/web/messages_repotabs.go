package web

// Names of the pages in the sidebar of a repository tab (REQ-841). The seven tabs keep their own names
// (repo.tab.*); these are the pages that moved into a sidebar.

var messagesRepoTabs = map[string]string{
	"repo.side":         "Pages of this tab",
	"repo.tab.ideas":    "Ideas",
	"repo.tab.pains":    "Pains",
	"repo.tab.branches": "Branches",
	"repo.tab.review":   "Review",
	"repo.tab.context":  "Agent context",
}

var messagesRepoTabsDE = map[string]string{
	"repo.side":         "Seiten dieses Reiters",
	"repo.tab.ideas":    "Ideen",
	"repo.tab.pains":    "Pains",
	"repo.tab.branches": "Branches",
	"repo.tab.review":   "Prüfen",
	"repo.tab.context":  "Agentenkontext",
}

func init() {
	for k, v := range messagesRepoTabs {
		messages[k] = v
	}
	for k, v := range messagesRepoTabsDE {
		messagesDE[k] = v
	}
}
