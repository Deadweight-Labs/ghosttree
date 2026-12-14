package web

// Texte des Reiters Insights (REQ-835): nur Beschriftungen der Zahlen, kein Erklärtext.

var messagesInsights = map[string]string{
	"repo.tab.insights":        "Insights",
	"insights.pulse":           "Last %d days",
	"insights.pulse_one":       "Last day",
	"insights.done":            "Done",
	"insights.new":             "New",
	"insights.dropped":         "Dropped",
	"insights.open":            "open",
	"insights.open_packages":   "Open packages",
	"insights.merged_prs":      "Merged PRs",
	"insights.agents":          "Active agents",
	"insights.bucket.week":     "Weeks",
	"insights.bucket.month":    "Months",
	"insights.chart.flow":      "New and done",
	"insights.chart.lead":      "Lead time, days",
	"insights.chart.open":      "Open issues",
	"insights.chart.cost":      "Workflow cost",
	"insights.chart.wishes":    "Wishes: captured / new",
	"insights.wishes.captured": "Captured, partly or done",
	"insights.wishes.new":      "New",
	"insights.days_median":     "days, median",
	"insights.median":          "median",
	"insights.runs":            "%d runs",
	"insights.runs_short":      "runs",
	"insights.failed":          "failed",
	"insights.budget":          "%d stopped by a cap",
	"insights.kind.request":    "Issues",
	"insights.kind.idea":       "Ideas",
	"insights.kind.pain":       "Pains",
	"insights.kind.knowledge":  "Knowledge",
	"insights.ghosts":          "Descriptions",
	"insights.cover.described": "Described",
	"insights.cover.stale":     "Out of date",
	"insights.cover.exempt":    "Exempt",
	"insights.cover.missing":   "Missing",
	"insights.cover.ended":     "Ended",
	"insights.cover.temporary": "Temporary",
}

var messagesInsightsDE = map[string]string{
	"repo.tab.insights":        "Insights",
	"insights.pulse":           "Letzte %d Tage",
	"insights.pulse_one":       "Letzter Tag",
	"insights.done":            "Erledigt",
	"insights.new":             "Neu",
	"insights.dropped":         "Verworfen",
	"insights.open":            "offen",
	"insights.open_packages":   "Offene Pakete",
	"insights.merged_prs":      "Gemergte PRs",
	"insights.agents":          "Aktive Agenten",
	"insights.bucket.week":     "Wochen",
	"insights.bucket.month":    "Monate",
	"insights.chart.flow":      "Neu und erledigt",
	"insights.chart.lead":      "Durchlaufzeit, Tage",
	"insights.chart.open":      "Offene Issues",
	"insights.chart.cost":      "Workflow-Kosten",
	"insights.chart.wishes":    "Wünsche: erfasst / neu",
	"insights.wishes.captured": "Erfasst, teilweise oder umgesetzt",
	"insights.wishes.new":      "Neu",
	"insights.days_median":     "Tage, Median",
	"insights.median":          "Median",
	"insights.runs":            "%d Läufe",
	"insights.runs_short":      "Läufe",
	"insights.failed":          "fehlgeschlagen",
	"insights.budget":          "%d vom Deckel gestoppt",
	"insights.kind.request":    "Issues",
	"insights.kind.idea":       "Ideen",
	"insights.kind.pain":       "Pains",
	"insights.kind.knowledge":  "Wissen",
	"insights.ghosts":          "Beschreibungen",
	"insights.cover.described": "Beschrieben",
	"insights.cover.stale":     "Veraltet",
	"insights.cover.exempt":    "Ausgenommen",
	"insights.cover.missing":   "Fehlt",
	"insights.cover.ended":     "Abgelaufen",
	"insights.cover.temporary": "Temporär",
}

func init() {
	for k, v := range messagesInsights {
		messages[k] = v
	}
	for k, v := range messagesInsightsDE {
		messagesDE[k] = v
	}
}
