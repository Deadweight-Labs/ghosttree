package web

import "regexp"

// The glossary (REQ-844 AC-4, REQ-715): the one table that fixes, for each object of
// ghosttree, how the interface calls it in German and in English. The catalogs
// (messages*.go) follow it; TestGlossary... (glossary_test.go) reads the catalogs against it.
//
// Which German words stay English, and why. A word stays English when the people who work
// with it say it that way and a German word would be a translation nobody uses: Issue, Pull
// Request, Feature, Workflow, Runbook, Session, Pain, Owner (and Lead, Admin), Branch, Commit, Token, Agent. This is how
// GitHub's own German interface does it (Issues, Pull Requests, Branches, Commits, Workflows).
// A word is German when it is an everyday word with an exact meaning: Wissen, Idee, Paket,
// Raum, Aufgabe, Gärtner, Prüfung. A loan word is written one way (Pull Request with two
// capitals, never Pullrequest or Pull-Request), in the plural with s (Issues), and in compounds
// with a hyphen (Pull-Request-Text).
//
// One concept, one word: "Arbeitspaket" and "Paket", "Review" and "Prüfung", "Request" and
// "Issue" were each used for the same thing; the first of each pair is gone from the catalogs.
// "Sitzung" is the one German word left over: it names the sign-in of a browser (a login
// session), which is not a Session of an agent, and the sign-in texts keep it.

// glossaryTerm is one concept. DE and EN are the names in the two languages, with their plural.
type glossaryTerm struct {
	Key string
	// EN and DE are the written forms (singular, plural) a catalog text may carry; Spelling
	// finds every form of the word in a text, and each one it finds must be one of these.
	EN, DE []string
	// Spelling finds all spellings of the word, in both languages.
	Spelling *regexp.Regexp
	// NotDE and NotEN are the words that mean the same thing and are not used in that language.
	NotDE, NotEN *regexp.Regexp
	// Loan: the German name is the English one.
	Loan bool
	// Why is the reason for the choice.
	Why string
}

func re(s string) *regexp.Regexp { return regexp.MustCompile(s) }

var glossary = []glossaryTerm{
	{Key: "issue", EN: []string{"Issue", "Issues", "issue", "issues"}, DE: []string{"Issue", "Issues"}, Loan: true,
		Spelling: re(`(?i)\bissues?\b`), NotDE: re(`\b(Requests?|Tickets?|Vorgänge?)\b`), NotEN: re(`(?i)\btickets?\b`),
		Why: "as GitHub: Issue; Request was the internal name of the same object"},
	{Key: "pull_request", EN: []string{"Pull request", "Pull requests", "pull request", "pull requests"}, DE: []string{"Pull Request", "Pull Requests"}, Loan: true,
		Spelling: re(`(?i)\bpull[- ]?requests?\b`), NotDE: re(`\bMerge[- ]Requests?\b`), NotEN: re(`(?i)\bmerge requests?\b`),
		Why: "as GitHub"},
	{Key: "knowledge", EN: []string{"Knowledge", "knowledge"}, DE: []string{"Wissen"}, Spelling: re(`(?i)\bknowledge\b|\bwissen\b`),
		NotDE: re(`\b(Knowledge|Lessons?|Erkenntnis\w*)\b`), NotEN: re(`(?i)\blessons? learned\b|\bwissen\b`),
		Why: "an everyday word with an exact meaning"},
	{Key: "idea", EN: []string{"Idea", "Ideas", "idea", "ideas"}, DE: []string{"Idee", "Ideen"},
		Spelling: re(`(?i)\bideas?\b|\bideen?\b`), NotDE: re(`\bIdeas?\b`), NotEN: re(`(?i)\bideen?\b`), Why: "an everyday word"},
	{Key: "pain", EN: []string{"Pain", "Pains", "pain", "pains"}, DE: []string{"Pain", "Pains"}, Loan: true,
		Spelling: re(`(?i)\bpains?\b`), NotDE: re(`\bSchmerz\w*\b`), NotEN: re(`(?i)\bschmerz\w*\b`),
		Why: "the name of the object; Schmerz would read as a feeling"},
	{Key: "package", EN: []string{"Package", "Packages", "package", "packages"}, DE: []string{"Paket", "Pakete", "Pakets", "Paketen"},
		Spelling: re(`(?i)\bpackages?\b|\bpakete?[ns]?\b|\barbeitspakete?[ns]?\b`), NotDE: re(`\b(Arbeitspaket\w*|Packages?)\b`), NotEN: re(`(?i)\bwork packages?\b|\barbeitspaket\w*\b`),
		Why: "the tab and the side panel say Package; Work package was the second name of the same thing"},
	{Key: "feature", EN: []string{"Feature", "Features", "feature", "features"}, DE: []string{"Feature", "Features"}, Loan: true,
		Spelling: re(`(?i)\bfeatures?\b`), NotDE: re(`\bFunktionsbeschreibung\w*\b`), NotEN: re(`(?i)\bfunktion\w*\b`),
		Why: "developers say Feature; Funktion would also mean any function"},
	{Key: "session", EN: []string{"Session", "Sessions", "session", "sessions"}, DE: []string{"Session", "Sessions"}, Loan: true,
		Spelling: re(`(?i)\bsessions?\b`), NotDE: re(`\bSitzung\w*\b`), NotEN: re(`(?i)\bsitzung\w*\b`),
		Why: "the recorded work of an agent; Sitzung stays only for the login of a browser"},
	{Key: "room", EN: []string{"Room", "Rooms", "room", "rooms"}, DE: []string{"Raum", "Räume", "Raums", "Räumen"},
		Spelling: re(`(?i)\brooms?\b|\braums?\b|\bräume[n]?\b`), NotDE: re(`\bRooms?\b`), NotEN: re(`(?i)\braum\b|\bräume\b`), Why: "an everyday word"},
	{Key: "runbook", EN: []string{"Runbook", "Runbooks", "runbook", "runbooks"}, DE: []string{"Runbook", "Runbooks"}, Loan: true,
		Spelling: re(`(?i)\brunbooks?\b`), NotDE: re(`\b(Laufbuch\w*|Handbuch\w*)\b`), NotEN: re(`(?i)\blaufbuch\w*\b`), Why: "the word of the trade"},
	{Key: "workflow", EN: []string{"Workflow", "Workflows", "workflow", "workflows"}, DE: []string{"Workflow", "Workflows"}, Loan: true,
		Spelling: re(`(?i)\bworkflows?\b`), NotDE: re(`\bArbeitsablauf\w*\b`), NotEN: re(`(?i)\barbeitsablauf\w*\b`), Why: "as GitHub (Actions workflows)"},
	{Key: "gardener", EN: []string{"Gardener", "gardener"}, DE: []string{"Gärtner"},
		Spelling: re(`(?i)\bgardener\b|\bgärtner\b`), NotDE: re(`\bGardener\w*\b`), NotEN: re(`(?i)\bgärtner\w*\b`), Why: "the name of the helper, in both languages its own"},
	{Key: "task", EN: []string{"Task", "Tasks", "task", "tasks"}, DE: []string{"Aufgabe", "Aufgaben"},
		Spelling: re(`(?i)\btasks?\b|\baufgabe[n]?\b`), NotDE: re(`\bTasks?\b`), NotEN: re(`(?i)\baufgabe[n]?\b`), Why: "an everyday word"},
	{Key: "owner", EN: []string{"Owner", "Owners", "owner", "owners"}, DE: []string{"Owner", "Owners"}, Loan: true,
		Spelling: re(`(?i)\bowners?\b`), NotDE: re(`\b(Besitzer\w*|Eigentümer\w*)\b`), NotEN: re(`(?i)\b(besitzer|eigentümer)\w*\b`),
		Why: "the role is Owner in both languages (Lead and Admin too); Besitzer was a second name for it"},
	{Key: "review", EN: []string{"Review", "review", "Reviews", "reviews", "Reviewer", "reviewer", "Reviewers", "reviewers"}, DE: []string{"Prüfung", "Prüfen", "Prüfer"},
		Spelling: re(`(?i)\breviews?\b|\breviewers?\b`), NotDE: re(`\b(Reviews?|Reviewer\w*)\b`), NotEN: re(`(?i)\bprüf\w*\b`),
		Why: "Review is the work (Prüfung, as a verb or tab Prüfen); who does it is the Prüfer"},
}
