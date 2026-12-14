package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
)

type fakeSections struct {
	mu       sync.Mutex
	sections []string
	calls    int
	err      error
}

func (f *fakeSections) SetPullSection(_ context.Context, _ int64, _ string, _ int64, section string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return false, f.err
	}
	f.sections = append(f.sections, section)
	return true, nil
}

func (f *fakeSections) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sections)
}

// Der Abschnitt im PR-Text folgt dem Paket, wird nur bei geändertem Stand geschrieben
// und trägt nur Nummern und Zahlen, nie Titel oder Kriterien (KN-4509).
func TestPullSectionIsWrittenOnlyOnChangeAndCarriesNoTitles(t *testing.T) {
	st := syncStore(t)
	checks, body := &fakeChecks{}, &fakeSections{}
	lh := newLastenheftPublisher(st, checks, "https://ghosttree.example", nil).withSectionWriter(body)
	hook, jobs := pullWebhookWith(st, nil, lh, nil)
	lhPackage(t, st, "feat/a")
	if err := hook(lhOpen(lhSHA1)); err != nil {
		t.Fatal(err)
	}
	jobs.wait()
	lh.sweep(context.Background())
	lh.sweep(context.Background())
	if body.count() != 1 {
		t.Fatalf("written once for an unchanged state: %d", body.count())
	}
	s := body.sections[0]
	if strings.Contains(s, "Pflicht feat/a") || strings.Contains(s, "eins") {
		t.Errorf("the section is public on GitHub and must not carry titles or criteria: %s", s)
	}
	if !strings.Contains(s, "### Lastenheft") || !strings.Contains(s, "[REQ-1](https://ghosttree.example/ui/deadweight-labs/app/issues/1)") || !strings.Contains(s, "0 erfüllt, 0 verzichtet, 1 offen") {
		t.Errorf("section: %s", s)
	}
	// Fortschritt: ein Kriterium erfüllt ändert den Stand, also wird neu geschrieben.
	d, err := st.RequestByID(1)
	if err != nil || len(d.Criteria) == 0 {
		t.Fatalf("request: %+v %v", d, err)
	}
	if err := st.SetCriterionState(d.Criteria[0].ID, "met", requestdomain.Evidence{RequestID: 1, Kind: "test", Ref: "t", Person: "robin"}); err != nil {
		t.Fatal(err)
	}
	lh.sweep(context.Background())
	if body.count() != 2 || !strings.Contains(body.sections[1], "1 erfüllt, 0 verzichtet, 0 offen") {
		t.Fatalf("progress is written: %d", body.count())
	}
}

// Öffentliche und unbekannte Repos bekommen nichts in den Text; fehlt das Recht, ruht
// die Installation, ohne Fehler.
func TestPullSectionStaysOutOfPublicReposAndRestsWithoutTheRight(t *testing.T) {
	for name, private := range map[string]*bool{"public": ptr(false), "unknown": nil} {
		t.Run(name, func(t *testing.T) {
			st := syncStore(t)
			body := &fakeSections{}
			lh := newLastenheftPublisher(st, &fakeChecks{}, "", nil).withSectionWriter(body)
			hook, jobs := pullWebhookWith(st, nil, lh, nil)
			lhPackage(t, st, "feat/a")
			ev := lhOpen(lhSHA1)
			ev.RepoPrivate = private
			if err := hook(ev); err != nil {
				t.Fatal(err)
			}
			jobs.wait()
			lh.sweep(context.Background())
			if body.count() != 0 {
				t.Fatalf("a %s repo got a section", name)
			}
		})
	}
	st := syncStore(t)
	body := &fakeSections{err: forge.ErrPermissionMissing}
	var errs []error
	lh := newLastenheftPublisher(st, &fakeChecks{}, "", func(err error) { errs = append(errs, err) }).withSectionWriter(body)
	now := time.Now()
	lh.now = func() time.Time { return now }
	hook, jobs := pullWebhookWith(st, nil, lh, nil)
	lhPackage(t, st, "feat/a")
	if err := hook(lhOpen(lhSHA1)); err != nil {
		t.Fatal(err)
	}
	jobs.wait()
	lh.sweep(context.Background())
	body.err = nil
	lh.sweep(context.Background())
	if len(errs) != 0 || body.count() != 0 {
		t.Fatalf("without the right it rests: errors %v, writes %d", errs, body.count())
	}
	now = now.Add(2 * time.Hour)
	lh.sweep(context.Background())
	if body.count() != 1 {
		t.Fatalf("after the rest it writes: %d", body.count())
	}
}

// Sind die Marken im Text des Autors kein sauberes Paar, fasst ghosttree nichts an und
// versucht es nicht bei jedem Durchlauf neu.
func TestPullSectionWithBrokenMarkersIsLeftAloneAndNotRetried(t *testing.T) {
	st := syncStore(t)
	body := &fakeSections{err: forge.ErrSectionBroken}
	var errs []error
	lh := newLastenheftPublisher(st, &fakeChecks{}, "", func(err error) { errs = append(errs, err) }).withSectionWriter(body)
	hook, jobs := pullWebhookWith(st, nil, lh, nil)
	lhPackage(t, st, "feat/a")
	if err := hook(lhOpen(lhSHA1)); err != nil {
		t.Fatal(err)
	}
	jobs.wait()
	lh.sweep(context.Background())
	lh.sweep(context.Background())
	if len(errs) != 0 || body.calls != 1 || body.count() != 0 {
		t.Fatalf("broken markers: errors %v calls %d", errs, body.calls)
	}
}

// Ein Fehler außer fehlendem Recht und Ratenlimit (404, 422, PR auf GitHub zu oder
// archiviert) lässt den PR eine Weile in Ruhe: kein neuer Versuch bei jedem Durchlauf.
func TestPullSectionFailureLeavesThePullRequestAloneForAWhile(t *testing.T) {
	st := syncStore(t)
	body := &fakeSections{err: errors.New("github answered 404")}
	var errs []error
	lh := newLastenheftPublisher(st, &fakeChecks{}, "", func(err error) { errs = append(errs, err) }).withSectionWriter(body)
	now := time.Now()
	lh.now = func() time.Time { return now }
	hook, jobs := pullWebhookWith(st, nil, lh, nil)
	lhPackage(t, st, "feat/a")
	if err := hook(lhOpen(lhSHA1)); err != nil {
		t.Fatal(err)
	}
	jobs.wait()
	for i := 0; i < 3; i++ {
		lh.sweep(context.Background())
	}
	if body.calls != 1 || len(errs) != 1 {
		t.Fatalf("one attempt and one report for three sweeps: calls %d errors %d", body.calls, len(errs))
	}
	now = now.Add(lastenheftErrBackoff + time.Minute)
	lh.sweep(context.Background())
	if body.calls != 2 {
		t.Fatalf("after the rest it asks again: %d", body.calls)
	}
}

// Ein Paket, das leer wird, nachdem der Abschnitt stand, bringt den Abschnitt auf den
// leeren Stand (er wird entfernt), und ein leeres Paket ohne Abschnitt schreibt nichts.
func TestPullSectionIsRemovedWhenThePackageBecomesEmpty(t *testing.T) {
	st := syncStore(t)
	body := &fakeSections{}
	lh := newLastenheftPublisher(st, &fakeChecks{}, "", nil).withSectionWriter(body)
	hook, jobs := pullWebhookWith(st, nil, lh, nil)
	lhPackage(t, st, "feat/a")
	if err := hook(lhOpen(lhSHA1)); err != nil {
		t.Fatal(err)
	}
	jobs.wait()
	lh.sweep(context.Background())
	if body.count() != 1 || body.sections[0] == "" {
		t.Fatalf("the section stands: %q", body.sections)
	}
	pkg, err := st.PackageForPR(lhProject, 7)
	if err != nil || len(pkg.Members) != 1 {
		t.Fatalf("package: %+v %v", pkg, err)
	}
	if _, err := st.RemovePackageRequest(pkg.ID, pkg.Members[0].RequestID, "test", "robin"); err != nil {
		t.Fatal(err)
	}
	lh.sweep(context.Background())
	if body.count() != 2 || body.sections[1] != "" {
		t.Fatalf("the empty package removes the section: %q", body.sections)
	}
	lh.sweep(context.Background())
	if body.count() != 2 {
		t.Fatalf("and does it once: %d", body.count())
	}
}

// Der erste Durchlauf nach dem Start schreibt höchstens ein paar PRs, der nächste mehr.
func TestFirstSweepWritesOnlyAFewPullRequests(t *testing.T) {
	st := syncStore(t)
	body := &fakeSections{}
	lh := newLastenheftPublisher(st, &fakeChecks{}, "", nil).withSectionWriter(body)
	hook, jobs := pullWebhookWith(st, nil, nil, nil)
	for i := 0; i < 8; i++ {
		branch := fmt.Sprintf("feat/n%d", i)
		lhPackage(t, st, branch)
		ev := lhOpen(lhSHA1)
		ev.Number, ev.Head = int64(100+i), branch
		if err := hook(ev); err != nil {
			t.Fatal(err)
		}
	}
	jobs.wait()
	lh.sweep(context.Background())
	if body.count() != lastenheftFirstSweepWrites {
		t.Fatalf("first sweep: %d writes, want %d", body.count(), lastenheftFirstSweepWrites)
	}
	lh.sweep(context.Background())
	if body.count() != 8 {
		t.Fatalf("second sweep catches up: %d", body.count())
	}
}
