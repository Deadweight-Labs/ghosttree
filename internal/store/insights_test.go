package store

import (
	"strings"
	"testing"
	"time"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
)

const insightsProject = "github.com/x/insights"

func insightsExec(t *testing.T, s *Store, q string, args ...any) {
	t.Helper()
	if _, err := s.DB().Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// insertReq legt einen Request mit festen Zeitpunkten an; die Zeiten stehen als
// RFC 3339, "" heißt nicht gesetzt.
func insertReq(t *testing.T, s *Store, id int64, state, created, done, dropped string) {
	t.Helper()
	updated := created
	for _, v := range []string{done, dropped} {
		if v != "" {
			updated = v
		}
	}
	insightsExec(t, s, `INSERT INTO requests(id,type,title,state,project,created_at,updated_at,done_at,dropped_at) VALUES(?, 'feature','r',?,?,?,?,?,?)`,
		id, state, insightsProject, created, updated, done, dropped)
}

func TestRequestClosureIsStampedByTheLifecycle(t *testing.T) {
	s := openTest(t)
	d, err := s.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: "a"}, Criteria: []string{"c1", "c2"}})
	if err != nil {
		t.Fatal(err)
	}
	proof := requestdomain.Evidence{Kind: "test", Ref: "go test", Person: "p"}
	if err := s.SetCriterionState(d.Criteria[0].ID, "met", proof); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCriterionState(d.Criteria[1].ID, "waived", proof); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteRequest(d.Request.ID, proof); err != nil {
		t.Fatal(err)
	}
	got, _ := s.RequestByID(d.Request.ID)
	if got.Request.DoneAt == "" || got.Request.DroppedAt != "" || got.Criteria[0].MetAt == "" || got.Criteria[1].WaivedAt == "" || got.Criteria[0].WaivedAt != "" {
		t.Fatalf("closure after completion = %+v", got)
	}
	if err := s.ReopenCriterion(d.Criteria[0].ID, "was wrong", "p", nil); err != nil {
		t.Fatal(err)
	}
	got, _ = s.RequestByID(d.Request.ID)
	if got.Request.State != "open" || got.Request.DoneAt != "" || got.Criteria[0].MetAt != "" || got.Criteria[1].WaivedAt == "" {
		t.Fatalf("closure after reopening = %+v", got)
	}
	e, err := s.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "bug", Title: "b"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DropRequest(e.Request.ID, "not wanted", "p"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.RequestByID(e.Request.ID)
	if got.Request.DroppedAt == "" || got.Request.DoneAt != "" || got.Request.ClosedAt() != got.Request.DroppedAt {
		t.Fatalf("closure after drop = %+v", got.Request)
	}
}

func TestRequestClosureBackfillReadsTheActivity(t *testing.T) {
	s := openTest(t)
	insertReq(t, s, 1, "done", "2026-10-01T08:00:00Z", "", "")
	insertReq(t, s, 2, "dropped", "2026-10-01T08:00:00Z", "", "")
	insertReq(t, s, 3, "done", "2026-10-01T08:00:00Z", "", "")
	insertReq(t, s, 4, "open", "2026-10-01T08:00:00Z", "", "")
	act := func(id int64, kind, data, at string) {
		insightsExec(t, s, `INSERT INTO request_activity(request_id,kind,data,created_at) VALUES(?,?,?,?)`, id, kind, data, at)
	}
	// Request 1 was done, reopened and done again: the later one counts.
	act(1, "request.done", "", "2026-10-02T09:00:00Z")
	act(1, "request.reopened", "", "2026-10-03T09:00:00Z")
	act(1, "request.done", "", "2026-10-04T09:00:00Z")
	act(2, "request.dropped", "no", "2026-10-05T09:00:00Z")
	// Request 3 has no activity (it came through the knowledge migration): updated_at stands in.
	insightsExec(t, s, `UPDATE requests SET updated_at='2026-10-06T06:00:00Z' WHERE id=3`)
	insightsExec(t, s, `INSERT INTO request_criteria(id,request_id,number,description,state,created_at,updated_at) VALUES(11,1,1,'a','met','2026-10-01T08:00:00Z','2026-10-07T00:00:00Z'),
		(12,1,2,'b','waived','2026-10-01T08:00:00Z','2026-10-08T00:00:00Z'),(13,1,3,'c','met','2026-10-01T08:00:00Z','2026-10-09T00:00:00Z')`)
	act(1, "criterion.met", "AC-11", "2026-10-02T08:00:00Z")
	act(1, "criterion.waived", "AC-12", "2026-10-02T08:30:00Z")
	if err := backfillRequestClosure(s.DB()); err != nil {
		t.Fatal(err)
	}
	var done1, dropped2, done3, done4 string
	for q, dst := range map[string]*string{
		`SELECT done_at FROM requests WHERE id=1`: &done1, `SELECT dropped_at FROM requests WHERE id=2`: &dropped2,
		`SELECT done_at FROM requests WHERE id=3`: &done3, `SELECT done_at FROM requests WHERE id=4`: &done4,
	} {
		if err := s.DB().QueryRow(q).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	if done1 != "2026-10-04T09:00:00Z" || dropped2 != "2026-10-05T09:00:00Z" || done3 != "2026-10-06T06:00:00Z" || done4 != "" {
		t.Fatalf("done1=%q dropped2=%q done3=%q done4=%q", done1, dropped2, done3, done4)
	}
	var met11, waived12, met13 string
	s.DB().QueryRow(`SELECT met_at FROM request_criteria WHERE id=11`).Scan(&met11)
	s.DB().QueryRow(`SELECT waived_at FROM request_criteria WHERE id=12`).Scan(&waived12)
	s.DB().QueryRow(`SELECT met_at FROM request_criteria WHERE id=13`).Scan(&met13)
	if met11 != "2026-10-02T08:00:00Z" || waived12 != "2026-10-02T08:30:00Z" || met13 != "2026-10-09T00:00:00Z" {
		t.Fatalf("criteria: %q %q %q", met11, waived12, met13)
	}
	// A second run changes nothing.
	if err := backfillRequestClosure(s.DB()); err != nil {
		t.Fatal(err)
	}
}

func insightsFixture(t *testing.T) *Store {
	s := openTest(t)
	// 2026-11-02 is a Monday.
	insertReq(t, s, 1, "done", "2026-11-02T10:00:00Z", "2026-11-03T10:00:00Z", "")
	insertReq(t, s, 2, "done", "2026-11-02T10:00:00Z", "2026-11-05T10:00:00Z", "")
	insertReq(t, s, 3, "dropped", "2026-11-04T10:00:00Z", "", "2026-11-12T10:00:00Z")
	insertReq(t, s, 4, "open", "2026-11-10T10:00:00Z", "", "")
	insertReq(t, s, 5, "done", "2026-11-10T10:00:00Z", "2026-11-11T10:00:00Z", "")
	insightsExec(t, s, `INSERT INTO request_criteria(id,request_id,number,description,state,created_at,updated_at,met_at) VALUES(1,1,1,'c','met','2026-11-02T10:00:00Z','2026-11-03T09:00:00Z','2026-11-03T09:00:00Z'),
		(2,5,1,'c','met','2026-11-10T10:00:00Z','2026-11-11T09:00:00Z','2026-11-11T09:00:00Z')`)
	insightsExec(t, s, `INSERT INTO ideas(id,project,title,state,reason,created_at,updated_at) VALUES(1,?,'i','accepted','','2026-11-03T10:00:00Z','2026-11-10T10:00:00Z'),(2,?,'j','open','','2026-11-03T10:00:00Z','2026-11-03T10:00:00Z')`, insightsProject, insightsProject)
	insightsExec(t, s, `INSERT INTO pains(id,project,title,state,created_at,updated_at) VALUES(1,?,'p','resolved','2026-11-03T10:00:00Z','2026-11-04T10:00:00Z')`, insightsProject)
	insightsExec(t, s, `INSERT INTO workflow_events(id,kind,project,origin_kind,dedupe_key,created_at) VALUES(1,'pr.merged',?,'system','k1','2026-11-03T00:00:00Z'),(2,'pr.merged',?,'system','k2','2026-11-10T00:00:00Z'),(3,'pr.merged',?,'system','k3','2026-11-10T00:00:00Z')`, insightsProject, insightsProject, insightsProject)
	insightsExec(t, s, `INSERT INTO workflow_runs(id,project,workflow,event_id,state,cost_usd,created_at) VALUES
		(1,?,'review',1,'done',0.25,'2026-11-03T10:00:00Z'),(2,?,'review',2,'budget',0.5,'2026-11-10T10:00:00Z'),(3,?,'garden',3,'done',1.0,'2026-11-10T11:00:00Z')`, insightsProject, insightsProject, insightsProject)
	return s
}

func TestInsightsSeries(t *testing.T) {
	s := insightsFixture(t)
	var linked []string
	in, err := s.insights(InsightsFilter{
		Project: insightsProject, From: time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC),
		Bucket: "week", Now: time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC),
		Link: func(kind, q string) string { linked = append(linked, q); return "/x/" + kind },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(in.Buckets) != 2 || in.Buckets[0].Start != "2026-11-02" || in.Buckets[0].End != "2026-11-08" || in.Buckets[1].Start != "2026-11-09" || in.Buckets[1].End != "2026-11-15" {
		t.Fatalf("buckets = %+v", in.Buckets)
	}
	w1, w2 := in.Buckets[0], in.Buckets[1]
	check := func(name string, got, want int) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %d, want %d", name, got, want)
		}
	}
	check("w1 created requests", w1.Created["request"].N, 3)
	check("w1 done requests", w1.Done["request"].N, 2)
	check("w1 dropped requests", w1.Dropped["request"].N, 0)
	check("w1 open", w1.Open.N, 1)
	check("w1 lead n", w1.LeadTime.N, 2)
	if w1.LeadTime.MedianHours != 48 || w1.LeadTime.P90Hours != 72 {
		t.Errorf("w1 lead = %+v", w1.LeadTime)
	}
	check("w1 created ideas", w1.Created["idea"].N, 2)
	check("w1 resolved pain", w1.Done["pain"].N, 1)
	check("w1 criteria met", w1.Criteria["met"].N, 1)
	check("w2 created requests", w2.Created["request"].N, 2)
	check("w2 done requests", w2.Done["request"].N, 1)
	check("w2 dropped requests", w2.Dropped["request"].N, 1)
	check("w2 open", w2.Open.N, 1)
	check("w2 accepted idea", w2.Done["idea"].N, 1)
	check("w2 runs", w2.Workflow.Runs.N, 2)
	if w2.Workflow.CostUSD != 1.5 || len(w2.Workflow.By) != 2 || w2.Workflow.By[1].Workflow != "review" || w2.Workflow.By[1].Failed != 1 || w2.Workflow.By[1].Budget != 1 || w2.Workflow.By[0].Budget != 0 {
		t.Errorf("w2 workflows = %+v", w2.Workflow)
	}
	check("total done requests", in.Total.Done["request"].N, 3)
	check("total runs", in.Total.Workflow.Runs.N, 3)
	if in.Total.Workflow.CostUSD != 1.75 {
		t.Errorf("total cost = %v", in.Total.Workflow.CostUSD)
	}
	if got := w2.Done["request"].Query; got != "is:request is:done closed:2026-11-09..2026-11-15" {
		t.Errorf("query = %q", got)
	}
	if got := w1.Open.Query; got != "is:request created:..2026-11-08 -closed:..2026-11-08" {
		t.Errorf("open query = %q", got)
	}
	if w2.Done["request"].Href != "/x/request" || len(linked) == 0 {
		t.Errorf("href = %q", w2.Done["request"].Href)
	}
	if len(in.Pulse) != 2 || in.Pulse[0].Days != 7 || in.Pulse[1].Days != 30 {
		t.Fatalf("pulse = %+v", in.Pulse)
	}
	// 7 days ending 2026-11-15 start on 2026-11-09: R5 done, R4 and R5 new.
	check("pulse7 done", in.Pulse[0].Done.N, 1)
	check("pulse7 new", in.Pulse[0].New.N, 2)
	check("pulse30 done", in.Pulse[1].Done.N, 3)
}

func TestInsightsFiltersAndErrors(t *testing.T) {
	s := insightsFixture(t)
	insightsExec(t, s, `INSERT INTO work_packages(id,project,branch,name,created_at,updated_at) VALUES(7,?,'feat/a','pkg','2026-11-01T00:00:00Z','2026-11-01T00:00:00Z')`, insightsProject)
	insightsExec(t, s, `INSERT INTO work_package_requests(package_id,request_id,added_at) VALUES(7,1,'2026-11-01T00:00:00Z'),(7,3,'2026-11-01T00:00:00Z')`)
	base := InsightsFilter{Project: insightsProject, From: time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC), Bucket: "month"}
	f := base
	f.Package = 7
	in, err := s.insights(f)
	if err != nil {
		t.Fatal(err)
	}
	if got := in.Total.Created["request"].N; got != 2 {
		t.Errorf("package filter: created = %d, want 2", got)
	}
	if got := in.Total.Done["request"].N; got != 1 {
		t.Errorf("package filter: done = %d, want 1", got)
	}
	if got := in.Total.Criteria["met"].N; got != 1 {
		t.Errorf("package filter: criteria = %d, want 1", got)
	}
	if q := in.Total.Done["request"].Query; !strings.HasSuffix(q, " package:7") {
		t.Errorf("filter missing in query %q", q)
	}
	f = base
	f.Branch = "feat/a"
	if in, err = s.insights(f); err != nil || in.Total.Created["request"].N != 2 {
		t.Errorf("branch filter: %v %+v", err, in.Total.Created["request"])
	}
	f = base
	f.Package = 99
	if in, err = s.insights(f); err != nil || in.Total.Created["request"].N != 0 || in.Total.Workflow.Runs.N != 3 {
		t.Errorf("unknown package: %v %+v runs %d", err, in.Total.Created["request"], in.Total.Workflow.Runs.N)
	}
	for _, bad := range []InsightsFilter{
		{Project: insightsProject, Bucket: "day"},
		{Project: insightsProject, From: base.To, To: base.From},
		{Project: insightsProject, From: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), To: base.To, Bucket: "week"},
	} {
		if _, err := s.insights(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		} else if _, ok := err.(*InsightsError); !ok {
			t.Errorf("error type %T", err)
		}
	}
}

func TestDomainMetricsCountWithoutProject(t *testing.T) {
	s := insightsFixture(t)
	m, err := s.DomainMetrics()
	if err != nil {
		t.Fatal(err)
	}
	if m.OpenRequests != 1 || m.OpenIdeas != 1 || len(m.Runs) != 3 || len(m.Cost) != 2 {
		t.Fatalf("metrics = %+v", m)
	}
}
