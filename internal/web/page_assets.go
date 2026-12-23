package web

// pageAssets are the style and script files a page loads besides the shared
// ui-*.css and ui-parts.js: the rules and behaviour that belong to that page
// alone live in files named after it (ui-inbox.css, ui-inbox.js). The layout
// writes them after ui-pages.css and after ui-parts.js.
var pageAssets = map[string]struct{ CSS, JS []string }{
	"reposettings": {CSS: []string{"ui-settings.css", "ui-labels.css"}, JS: []string{"ui-settings.js"}},
	"setup":        {CSS: []string{"ui-settings.css", "ui-welcome.css"}},
	"orgs":         {CSS: []string{"ui-settings.css"}, JS: []string{"ui-settings.js"}},
	"gardentab":    {CSS: []string{"ui-knowledge.css", "ui-org.css", "ui-garden.css"}},
	"tokens":       {CSS: []string{"ui-settings.css"}},
	"profile":      {CSS: []string{"ui-settings.css"}, JS: []string{"ui-settings.js"}},
	"device":       {CSS: []string{"ui-settings.css"}},
	"devicecheck":  {CSS: []string{"ui-settings.css"}},
	"devicedone":   {CSS: []string{"ui-settings.css"}},
	"interactive":  {CSS: []string{"ui-settings.css"}},
	"inbox":        {CSS: []string{"ui-inbox.css", "ui-welcome.css"}, JS: []string{"ui-inbox.js"}},
	"issues":       {CSS: []string{"ui-labels.css", "ui-issues.css"}},
	"issue":        {CSS: []string{"ui-labels.css", "ui-side.css", "ui-issue.css", "ui-workshop.css", "ui-manage.css"}, JS: []string{"ui-workshop.js", "ui-attach.js"}},
	"pain":         {CSS: []string{"ui-labels.css", "ui-side.css", "ui-issues.css", "ui-issue.css", "ui-workshop.css", "ui-manage.css"}, JS: []string{"ui-workshop.js", "ui-attach.js"}},
	"idea":         {CSS: []string{"ui-labels.css", "ui-side.css", "ui-issues.css", "ui-issue.css", "ui-workflows.css", "ui-manage.css"}, JS: []string{"ui-workshop.js", "ui-attach.js"}},
	"decision":     {CSS: []string{"ui-labels.css", "ui-issues.css", "ui-issue.css", "ui-workshop.css"}},
	"repocode":     {CSS: []string{"ui-code.css"}},
	"repoblob":     {CSS: []string{"ui-code.css"}},
	"pulls":        {CSS: []string{"ui-issues.css", "ui-pulls.css"}},
	"pull":         {CSS: []string{"ui-pulls.css", "ui-side.css", "ui-workflows.css"}},
	"workflows":    {CSS: []string{"ui-workflows.css"}},
	"workflowrun":  {CSS: []string{"ui-workflows.css"}},
	"workflowdef":  {CSS: []string{"ui-workflows.css", "ui-docs.css", "ui-wfvisual.css"}, JS: []string{"ui-wfvisual.js"}},
	"workflowform": {CSS: []string{"ui-workflows.css", "ui-wfvisual.css"}, JS: []string{"ui-wfvisual.js"}},
	"commits":      {CSS: []string{"ui-pulls.css"}},
	"branches":     {CSS: []string{"ui-pulls.css", "ui-branches.css"}},
	"commit":       {CSS: []string{"ui-pulls.css"}},
	"insights":     {CSS: []string{"ui-insights.css"}},
	"chronicle":    {CSS: []string{"ui-chronicle.css"}},
	"search":       {CSS: []string{"ui-search.css"}},
	"docs":         {CSS: []string{"ui-docs.css"}},
	"doc":          {CSS: []string{"ui-docs.css"}, JS: []string{"ui-docs.js"}},
	"newissue":     {CSS: []string{"ui-labels.css", "ui-issues.css", "ui-newissue.css", "ui-manage.css"}, JS: []string{"ui-newissue.js"}},
}
