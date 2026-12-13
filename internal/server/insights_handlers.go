package server

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// Kennzahlen eines Projekts (REQ-835). Wer die Requests des Projekts lesen darf,
// bekommt die Zeitreihen, gezählt über genau die Objekte, die er lesen darf
// (ProjectAccess.Insights); Quellen ohne Leserecht (Workflow-Läufe, Pakete, PRs,
// Agenten) fehlen in der Antwort.
var insightsRoutes = map[string]routeClass{
	"GET /api/projects/{p}/insights": classProject,
}

func init() {
	for pattern, class := range insightsRoutes {
		accessRoutes[pattern] = class
	}
}

// WithRepoHref sagt dem Server, unter welcher Adresse die Weboberfläche ein
// Projekt zeigt; damit tragen die Zahlen der Kennzahlen einen Verweis auf die
// Liste dahinter. Ohne die Angabe gilt die Form /ui/<Remote>.
func WithRepoHref(fn func(remote string) string) Option {
	return func(a *api) { a.repoHref = fn }
}

func (a *api) registerInsightsRoutes(mux *http.ServeMux) {
	a.routeFunc(mux, "GET /api/projects/{p}/insights", a.projectInsights)
}

// insightsProject löst {p} auf: die Nummer des Projekts oder seine Remote
// (mit %2F für die Schrägstriche).
func (a *api) insightsProject(r *http.Request) (store.Project, bool) {
	raw := r.PathValue("p")
	if id, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return a.st.ProjectByID(id)
	}
	return a.st.ProjectByRemote(raw)
}

func parseInsightDay(v string) (time.Time, error) {
	if t, err := time.Parse("2006-01-02", v); err == nil {
		return t, nil
	}
	t, err := time.Parse(time.RFC3339, v)
	return t.UTC(), err
}

func (a *api) projectInsights(w http.ResponseWriter, r *http.Request) {
	p, ok := a.insightsProject(r)
	if !ok {
		a.access(r).Filtered()
		denyAccess(w, store.ErrAccessNotFound)
		return
	}
	if !a.listGate(w, r, p.Remote, store.ResRequest) {
		return
	}
	q := r.URL.Query()
	f := store.InsightsFilter{Project: p.Remote, Bucket: q.Get("bucket"), Branch: q.Get("branch"), Label: q.Get("label")}
	// Branch and package names are not for a guest: a filter on them would tell which exist.
	if !a.access(r).SeesAllBranches(p.Remote) && (f.Branch != "" || q.Get("package") != "") {
		writeCoded(w, http.StatusBadRequest, "invalid_input", "branch and package filters are only for viewers who see all branches of the project")
		return
	}
	var err error
	for _, d := range []struct {
		name string
		to   *time.Time
	}{{"from", &f.From}, {"to", &f.To}} {
		if v := q.Get(d.name); v != "" {
			if *d.to, err = parseInsightDay(v); err != nil {
				writeCoded(w, http.StatusBadRequest, "invalid_input", d.name+" is a day (2026-11-01) or an RFC 3339 time")
				return
			}
		}
	}
	for _, n := range []struct {
		name string
		to   *int64
	}{{"package", &f.Package}, {"feature", &f.Feature}} {
		if v := q.Get(n.name); v != "" {
			*n.to, err = strconv.ParseInt(strings.TrimPrefix(strings.ToUpper(v), "PKG-"), 10, 64)
			if err != nil || *n.to <= 0 {
				writeCoded(w, http.StatusBadRequest, "invalid_input", n.name+" is a number")
				return
			}
		}
	}
	f.Link = a.insightLink(p.Remote)
	res, err := a.access(r).Insights(f)
	var bad *store.InsightsError
	switch {
	case denyAccess(w, err):
	case errors.As(err, &bad):
		writeCoded(w, http.StatusBadRequest, "invalid_input", bad.Msg)
	case err != nil:
		writeStoreError(w, http.StatusInternalServerError, err)
	default:
		writeJSON(w, http.StatusOK, res)
	}
}

// insightLink macht aus einer Zahl den Verweis auf die Liste dahinter.
func (a *api) insightLink(remote string) func(kind, query string) string {
	base := a.repoHref
	if base == nil {
		base = func(remote string) string {
			rest := strings.TrimPrefix(scope.NormalizeRemote(remote), "github.com/")
			parts := strings.Split(rest, "/")
			for i, s := range parts {
				parts[i] = url.PathEscape(s)
			}
			return "/ui/" + strings.Join(parts, "/")
		}
	}
	return store.InsightLinker(base(remote), remote)
}
