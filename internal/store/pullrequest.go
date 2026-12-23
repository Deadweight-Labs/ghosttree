package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Deadweight-Labs/ghosttree/internal/gitanchor"
	"github.com/Deadweight-Labs/ghosttree/internal/knref"
	"github.com/Deadweight-Labs/ghosttree/internal/redact"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

func scopeNormalize(s string) string { return scope.NormalizeRemote(s) }

// pullRequestSchema (REQ-597, Kriterien 3 und 4): was GitHub über die PRs eines
// Projekts gemeldet hat. Eine Zeile je (Projekt, PR-Nummer). Sie ist die
// Zuordnung Branch zu PR, aus der die Anker ihre PR-Nummer bekommen, und der
// Merge-Stand, aus dem die Übernahme der Branch-Beschreibungen läuft. Titel und
// Branch-Namen sind Fremddaten und stehen nur bereinigt hier (cleanRef,
// cleanLine).
const pullRequestSchema = `
CREATE TABLE IF NOT EXISTS git_pull_requests(
  project TEXT NOT NULL,
  number INTEGER NOT NULL CHECK(number > 0),
  title TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL CHECK(state IN ('open','closed','merged')),
  head_ref TEXT NOT NULL,
  base_ref TEXT NOT NULL DEFAULT '',
  default_branch TEXT NOT NULL DEFAULT '',
  merge_sha TEXT NOT NULL DEFAULT '',
  opened_at TEXT NOT NULL, updated_at TEXT NOT NULL, merged_at TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(project, number));
CREATE INDEX IF NOT EXISTS git_pull_requests_head ON git_pull_requests(project, head_ref);
`

func ensurePullRequests(db *sql.DB) error {
	if _, err := db.Exec(pullRequestSchema); err != nil {
		return err
	}
	// author: der Login, mit dem GitHub den PR gemeldet hat (additiv; Altzeilen
	// bleiben leer, bis das nächste Ereignis oder das Nachholen ihn füllt).
	if err := ensureColumn(db, "git_pull_requests", "author", `TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("git_pull_requests.author: %w", err)
	}
	// author_bot: GitHub führt den Autor als Bot (user.type "Bot"). Der Prüfer
	// verlangt von Bot-PRs keinen REQ-Bezug. Altzeilen: 0.
	if err := ensureColumn(db, "git_pull_requests", "author_bot", `INTEGER NOT NULL DEFAULT 0`); err != nil {
		return fmt.Errorf("git_pull_requests.author_bot: %w", err)
	}
	// head_sha: der neueste Commit des Head-Branches laut Webhook; an ihn hängt der
	// Check-Run (lastenheft.go). Altzeilen bleiben leer, bis ein Ereignis ihn bringt.
	if err := ensureColumn(db, "git_pull_requests", "head_sha", `TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("git_pull_requests.head_sha: %w", err)
	}
	// head_at: Zeitstempel des Ereignisses, das head_sha gebracht hat (updated_at des
	// PRs laut GitHub). Webhooks kommen nicht in Reihenfolge an; ein älteres
	// Ereignis darf den neueren Head-Commit nicht überschreiben.
	if err := ensureColumn(db, "git_pull_requests", "head_at", `TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("git_pull_requests.head_at: %w", err)
	}
	// body: der Text des PRs (REQ-601 AC-13), bereinigt und begrenzt (cleanPullBody);
	// body_at ist die Zeit des Ereignisses, das ihn gebracht hat, damit ein verspätetes
	// älteres Ereignis einen neueren Text nicht überschreibt. Altzeilen bleiben leer.
	if err := ensureColumn(db, "git_pull_requests", "body", `TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("git_pull_requests.body: %w", err)
	}
	if err := ensureColumn(db, "git_pull_requests", "body_at", `TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("git_pull_requests.body_at: %w", err)
	}
	// forge_merged_at: when GitHub merged the pull request. merged_at is when this
	// server heard of it, which for a merge caught up on is much later; the rule that
	// closes requests needs the real time. Empty while unknown.
	if err := ensureColumn(db, "git_pull_requests", "forge_merged_at", `TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("git_pull_requests.forge_merged_at: %w", err)
	}
	if _, err := db.Exec(lastenheftSchema); err != nil {
		return err
	}
	if err := ensureColumn(db, "github_check_runs", "check_run_id", `INTEGER NOT NULL DEFAULT 0`); err != nil {
		return fmt.Errorf("github_check_runs.check_run_id: %w", err)
	}
	if _, err := db.Exec(pullCommitSchema); err != nil {
		return err
	}
	if _, err := db.Exec(commitMetaSchema); err != nil {
		return err
	}
	return ensurePullCommitKeys(db)
}

// PullRequestChange ist ein PR-Ereignis von GitHub (Webhook oder Nachholen
// über die API), in der Form, die der Store braucht. Alles darin ist
// Fremddaten und wird geprüft.
type PullRequestChange struct {
	InstallationID int64
	// Remote ist das Repo, in dem der PR liegt (Base), HeadRemote das des Heads.
	// Ein PR aus einem Fork trägt nichts bei: sein Head-Branch heißt zufällig
	// wie ein Branch hier, ist aber ein fremder.
	Remote, HeadRemote string
	Number             int64
	// Action ist die GitHub-Aktion (opened, reopened, synchronize, edited,
	// closed) oder "sync" beim Nachholen.
	Action        string
	Title         string
	Head, Base    string
	DefaultBranch string
	MergeSHA      string
	// HeadSHA ist der neueste Commit des Head-Branches (Fremddaten, nur eine volle
	// Hex-SHA gilt); an ihn hängt der Check-Run (lastenheft.go).
	HeadSHA string
	// HeadAt ist die Zeit des Ereignisses laut GitHub (updated_at des PRs, RFC 3339).
	// Ein Ereignis, das älter ist als der gespeicherte Stand, ändert head_sha nicht.
	HeadAt string
	// MergedAt is when GitHub merged the pull request (RFC 3339), empty when the
	// event does not say.
	MergedAt string
	// RepoPrivate sagt, ob GitHub das Repo als privat meldet (nil: das Ereignis
	// sagt es nicht). Davon hängt ab, ob der Check-Run geschrieben wird.
	RepoPrivate *bool
	// Author ist der Login des PR-Autors (Fremddaten, wird geprüft), AuthorBot sagt,
	// ob GitHub das Konto als Bot führt (user.type "Bot").
	Author    string
	AuthorBot bool
	// State: open, closed oder merged.
	State string
	// Body ist der Text des PRs (Fremddaten, wird bereinigt und gekürzt). nil: das
	// Ereignis sagt ihn nicht, der gespeicherte bleibt; ein leerer Text löscht ihn.
	Body *string
}

// maxPullBody begrenzt den gespeicherten PR-Text in Zeichen.
const maxPullBody = 20000

// cleanPullBody macht aus dem Text eines PRs, was die Seite zeigen darf: gültiges
// UTF-8, Zeilenenden als \n, ohne Steuer- und Formatzeichen (außer Tab, Zeilenumbruch
// und dem Zeichenverbinder der Emoji), Geheimnisse geschwärzt, gekürzt.
func cleanPullBody(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r == '‍':
			b.WriteRune(r)
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == utf8.RuneError:
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(redact.Redact(b.String()))
	if r := []rune(out); len(r) > maxPullBody {
		out = string(r[:maxPullBody])
	}
	return out
}

// PullRequestResult sagt, was ein Ereignis bewirkt hat.
type PullRequestResult struct {
	Project string
	// Applied: das Ereignis war gültig und gehört zu einem Projekt dieser
	// Installation. Unbekannt, fremd und ungültig sehen gleich aus (false).
	Applied       bool
	AnchorsTagged int
	PackageBound  bool
	// PackageCreated: der PR war offen und sein Branch hatte kein Paket; der Server
	// hat eines angelegt (package_auto.go). PackageMembers sind die Requests, die sich
	// eindeutig herleiten ließen; 0 heißt, das Paket ist leer.
	PackageCreated bool
	PackageMembers int
	Merged         bool
	// Knowledge sind die Einträge, deren Anker nach dem Merge diesen PR tragen.
	Knowledge        []int64
	GhostsPromoted   int
	GhostsKeptNewer  int
	RequestsNotified int
}

// insertAnchorWithPRTx legt einen Anker an, der die PR-Nummer schon trägt
// (Übernahme beim Merge). Sonst wie insertAnchorTx.
func insertAnchorWithPRTx(tx txExec, a *gitanchor.Anchor) (any, error) {
	dirty := 0
	if a.Dirty {
		dirty = 1
	}
	var pr any
	if a.PR != nil {
		pr = *a.PR
	}
	res, err := tx.Exec(`INSERT INTO git_anchors(commit_sha,branch,merge_base,dirty,pr,captured_at) VALUES(?,?,?,?,?,?)`,
		a.Commit, a.Branch, a.MergeBase, dirty, pr, now())
	if err != nil {
		return nil, err
	}
	return res.LastInsertId()
}

// projectAnchorIDs ist die Teilabfrage der Anker eines Projekts. Ein Anker
// trägt kein Projekt; er gehört dem Projekt der Zeilen, die auf ihn zeigen.
// Von den Koordinationsnachrichten zählen die des Projektraums; Direkt- und
// Gruppenräume gehören zu keinem Projekt.
const projectAnchorIDs = `
	SELECT anchor_id FROM knowledge WHERE project=?1 AND anchor_id IS NOT NULL
	UNION SELECT kv.anchor_id FROM knowledge_versions kv JOIN knowledge k ON k.id=kv.knowledge_id WHERE k.project=?1 AND kv.anchor_id IS NOT NULL
	UNION SELECT anchor_id FROM ghost_files WHERE project=?1 AND anchor_id IS NOT NULL
	UNION SELECT anchor_id FROM ghost_file_versions WHERE project=?1 AND anchor_id IS NOT NULL
	UNION SELECT anchor_id FROM ghost_branch_files WHERE project=?1 AND anchor_id IS NOT NULL
	UNION SELECT e.anchor_id FROM request_evidence e JOIN requests r ON r.id=e.request_id WHERE r.project=?1 AND e.anchor_id IS NOT NULL
	UNION SELECT a.anchor_id FROM request_activity a JOIN requests r ON r.id=a.request_id WHERE r.project=?1 AND a.anchor_id IS NOT NULL
	UNION SELECT pe.anchor_id FROM pain_events pe JOIN pains p ON p.id=pe.pain_id WHERE p.project=?1 AND pe.anchor_id IS NOT NULL
	UNION SELECT anchor_id FROM ideas WHERE project=?1 AND anchor_id IS NOT NULL
	UNION SELECT fv.anchor_id FROM feature_versions fv JOIN features f ON f.id=fv.feature_id WHERE f.project=?1 AND fv.anchor_id IS NOT NULL
	UNION SELECT anchor_id FROM coord_messages WHERE destination_kind='room' AND destination_id='project:'||?1 AND anchor_id IS NOT NULL`

// RecordPullRequest nimmt ein PR-Ereignis auf (Kriterien 3 und 4 von REQ-597):
//
//   - merkt sich den PR (Titel, Head, Base, Stand);
//   - solange er offen ist oder gemergt wurde, bekommen alle Anker dieses
//     Projekts, die auf dem Head-Branch entstanden sind und noch keine PR-Nummer
//     tragen, seine Nummer (die Spalte darf nur einmal von NULL auf einen Wert);
//     ein Anker, der schon zu einem früheren PR desselben Branch-Namens gehört,
//     bleibt dort;
//   - ein offenes Arbeitspaket des Head-Branches ohne PR wird an ihn gebunden;
//     hat der Branch keines, legt der Server beim offenen PR eines an (REQ-601
//     AC-12, package_auto.go);
//   - beim Merge (einmal) werden die Branch-Beschreibungen der Ghost-Dateien auf
//     den Base-Branch gehoben und an den Requests des Pakets steht eine Notiz,
//     welches Branch-Wissen hineingegangen ist.
//
// Ein Ereignis, das nicht zu einem Projekt dieser Installation passt, ist kein
// Fehler und bewirkt nichts (Applied false): von außen ist "unbekannt" von
// "fremd" nicht zu unterscheiden.
func (s *Store) RecordPullRequest(c PullRequestChange) (PullRequestResult, error) {
	if s.writer != nil {
		return queueValue(s, []any{c}, func(d *Store, p []any) (PullRequestResult, error) {
			return d.RecordPullRequest(p[0].(PullRequestChange))
		})
	}
	head, okHead := cleanRef(c.Head)
	base, okBase := cleanRef(c.Base)
	remote, rerr := normalizeRemote(c.Remote)
	if !okHead || !okBase || rerr != nil || c.Number <= 0 || c.InstallationID <= 0 {
		return PullRequestResult{}, nil
	}
	if hr, err := normalizeRemote(c.HeadRemote); err != nil || hr != remote {
		return PullRequestResult{}, nil
	}
	state := c.State
	if state != "open" && state != "closed" && state != "merged" {
		return PullRequestResult{}, nil
	}
	defaultBranch, _ := cleanRef(c.DefaultBranch)
	title := cleanLine(c.Title, 200)
	mergeSHA := ""
	if gitanchor.ValidPrefix(gitanchor.Normalize(c.MergeSHA)) {
		mergeSHA = gitanchor.Normalize(c.MergeSHA)
	}
	headSHA, headAt := "", ""
	if h := gitanchor.Normalize(c.HeadSHA); (len(h) == 40 || len(h) == 64) && gitanchor.ValidPrefix(h) {
		headSHA = h
		headAt = normalizeEventTime(c.HeadAt)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return PullRequestResult{}, err
	}
	defer tx.Rollback()
	// Die Installation muss zu einer Quelle gehören, deren Konto das Repo
	// besitzt, und das Projekt zur selben Organisation: sonst könnte eine
	// fremde Installation Anker eines fremden Projekts markieren.
	var srcOrg int64
	var kind, login string
	if err := tx.QueryRow(`SELECT org_id, kind, login FROM git_sources WHERE installation_id=?`, c.InstallationID).Scan(&srcOrg, &kind, &login); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return PullRequestResult{}, nil
		}
		return PullRequestResult{}, err
	}
	host, _ := sourceHost(kind)
	if !strings.HasPrefix(remote, host+"/"+login+"/") {
		return PullRequestResult{}, nil
	}
	proj, known := projectTx(tx, remote)
	if !known || proj.OrgID != srcOrg {
		return PullRequestResult{}, nil
	}
	res := PullRequestResult{Project: remote, Applied: true}

	ts := now()
	var prevState, prevHead, prevBase, prevTitle, prevAt string
	prevErr := tx.QueryRow(`SELECT state, head_ref, base_ref, title, head_at FROM git_pull_requests WHERE project=? AND number=?`, remote, c.Number).
		Scan(&prevState, &prevHead, &prevBase, &prevTitle, &prevAt)
	if prevErr != nil && !errors.Is(prevErr, sql.ErrNoRows) {
		return res, prevErr
	}
	// Deliveries come late and twice. An event older than the stored state (every
	// webhook carries the head commit, so head_at is the time of the newest one)
	// changes nothing about it. A merge is final whatever the times say: GitHub
	// moves neither head nor base afterwards.
	at := normalizeEventTime(c.HeadAt)
	stale := prevErr == nil && at != "" && at < prevAt
	switch {
	case prevState == "merged" && stale:
		return res, tx.Commit()
	case prevState == "merged":
		head, base = prevHead, prevBase
	case stale && state != "merged":
		state, head, base, title = prevState, prevHead, prevBase, prevTitle
	}
	justMerged := state == "merged" && prevState != "merged"
	// Ein gemergter PR bleibt gemergt, auch wenn ein verspätetes Ereignis
	// (Wiederholung, "synchronize" nach dem Merge) etwas anderes meldet.
	if prevState == "merged" {
		state = "merged"
	}
	mergedAt := ""
	if state == "merged" {
		mergedAt = ts
	}
	author := cleanLogin(c.Author)
	if _, err := tx.Exec(`INSERT INTO git_pull_requests(project,number,title,state,head_ref,base_ref,default_branch,merge_sha,opened_at,updated_at,merged_at,author,head_sha,head_at,author_bot)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(project,number) DO UPDATE SET
			head_sha=CASE WHEN excluded.head_sha!='' AND excluded.head_at>=git_pull_requests.head_at THEN excluded.head_sha ELSE git_pull_requests.head_sha END,
			head_at=CASE WHEN excluded.head_sha!='' AND excluded.head_at>=git_pull_requests.head_at THEN excluded.head_at ELSE git_pull_requests.head_at END,
			author=CASE WHEN excluded.author!='' THEN excluded.author ELSE git_pull_requests.author END,
			author_bot=CASE WHEN excluded.author!='' THEN excluded.author_bot ELSE git_pull_requests.author_bot END,
			title=CASE WHEN excluded.title!='' THEN excluded.title ELSE git_pull_requests.title END,
			state=excluded.state, head_ref=excluded.head_ref, base_ref=excluded.base_ref,
			default_branch=CASE WHEN excluded.default_branch!='' THEN excluded.default_branch ELSE git_pull_requests.default_branch END,
			merge_sha=CASE WHEN excluded.merge_sha!='' THEN excluded.merge_sha ELSE git_pull_requests.merge_sha END,
			updated_at=excluded.updated_at,
			merged_at=CASE WHEN git_pull_requests.merged_at!='' THEN git_pull_requests.merged_at ELSE excluded.merged_at END`,
		remote, c.Number, title, state, head, base, defaultBranch, mergeSHA, ts, ts, mergedAt, author, headSHA, headAt, boolInt(author != "" && c.AuthorBot)); err != nil {
		return res, err
	}
	if c.Body != nil {
		at := normalizeEventTime(c.HeadAt)
		if _, err := tx.Exec(`UPDATE git_pull_requests SET body=?1, body_at=CASE WHEN ?2!='' THEN ?2 ELSE body_at END
			WHERE project=?3 AND number=?4 AND (?2='' OR ?2>=body_at)`, cleanPullBody(*c.Body), at, remote, c.Number); err != nil {
			return res, err
		}
	}
	if at := normalizeEventTime(c.MergedAt); at != "" && state == "merged" {
		if _, err := tx.Exec(`UPDATE git_pull_requests SET forge_merged_at=? WHERE project=? AND number=?`, at, remote, c.Number); err != nil {
			return res, err
		}
	}
	if c.RepoPrivate != nil {
		if err := setRepoPrivateTx(tx, remote, *c.RepoPrivate, ts); err != nil {
			return res, err
		}
	}
	// Ein gemergter oder geschlossener PR schließt sein Paket: sonst hielte es den
	// Branchnamen besetzt, und der nächste PR darauf bekäme kein eigenes Paket. Wird
	// ein geschlossener PR wieder geöffnet, öffnet sich auch sein Paket, solange der
	// Branch kein anderes offenes hat.
	switch {
	case state == "merged" || state == "closed":
		if _, err := tx.Exec(`UPDATE work_packages SET state='closed', updated_at=? WHERE project=? AND pr=? AND state='open'`, ts, remote, c.Number); err != nil {
			return res, err
		}
	case state == "open" && prevState == "closed":
		if _, err := tx.Exec(`UPDATE work_packages SET state='open', updated_at=? WHERE project=? AND pr=? AND state='closed'
			AND NOT EXISTS(SELECT 1 FROM work_packages o WHERE o.project=work_packages.project AND o.branch=work_packages.branch AND o.state='open')`, ts, remote, c.Number); err != nil {
			return res, err
		}
	}
	if prevState == "merged" {
		return res, tx.Commit()
	}
	if state == "closed" {
		return res, tx.Commit()
	}

	r, err := tx.Exec(`UPDATE git_anchors SET pr=?2 WHERE pr IS NULL AND branch=?3 AND id IN (`+projectAnchorIDs+`)`, remote, c.Number, head)
	if err != nil {
		return res, err
	}
	n, _ := r.RowsAffected()
	res.AnchorsTagged = int(n)
	r, err = tx.Exec(`UPDATE work_packages SET pr=?, updated_at=? WHERE project=? AND branch=? AND state='open' AND pr IS NULL
		AND NOT EXISTS(SELECT 1 FROM work_packages WHERE project=? AND pr=?)`, c.Number, ts, remote, head, remote, c.Number)
	if err != nil {
		return res, err
	}
	n, _ = r.RowsAffected()
	res.PackageBound = n > 0
	if !res.PackageBound && state == "open" {
		if res.PackageCreated, res.PackageMembers, err = autoPackageTx(tx, remote, c.Number, head, title, ts); err != nil {
			return res, err
		}
	}
	if state == "open" {
		// The head commit the review reads is the one just stored, not the one
		// the webhook happened to carry (a late delivery must not move it back).
		var storedHead string
		_ = tx.QueryRow(`SELECT head_sha FROM git_pull_requests WHERE project=? AND number=?`, remote, c.Number).Scan(&storedHead)
		switch c.Action {
		case "synchronize":
			err = recordPREventTx(tx, EventPRPushed, remote, c.Number, base, head, title, storedHead, ts)
		case "opened", "reopened":
			err = recordPREventTx(tx, EventPROpened, remote, c.Number, base, head, title, storedHead, ts)
		}
		if err != nil {
			return res, err
		}
	}
	if !justMerged {
		return res, tx.Commit()
	}

	res.Merged = true
	var storedDefault, storedSHA, storedTitle string
	if err := tx.QueryRow(`SELECT default_branch, merge_sha, title FROM git_pull_requests WHERE project=? AND number=?`, remote, c.Number).Scan(&storedDefault, &storedSHA, &storedTitle); err != nil {
		return res, err
	}
	// The merge goes into the event log in the same transaction; the dedupe key
	// keeps a second delivery from making a second event (REQ-693). A merge
	// that ctx github sync catches up on (action "sync") is history, not news:
	// it starts no workflow.
	merged := map[string]string{"pr": strconv.FormatInt(c.Number, 10), "base": base, "head": head, "title": storedTitle, "merge_sha": storedSHA}
	if storedDefault != "" && base == storedDefault {
		merged["default_branch"] = "1"
	}
	if c.Action != "sync" {
		if _, _, err := recordWorkflowEventTx(tx, WorkflowEventInput{Kind: EventPRMerged, Project: remote, SubjectKind: "pr", SubjectID: strconv.FormatInt(c.Number, 10),
			Data: merged, Origin: EventOrigin{Kind: OriginSystem, Person: "github"}, DedupeKey: EventPRMerged + ":" + remote + "#" + strconv.FormatInt(c.Number, 10)}); err != nil {
			return res, err
		}
	}
	if c.Action != "sync" && merged["default_branch"] == "1" {
		if err := recordGardenMergeTx(tx, remote, c.Number, storedSHA, ts); err != nil {
			return res, err
		}
	}
	res.GhostsPromoted, res.GhostsKeptNewer, err = promoteGhostBranchTx(tx, remote, head, base, storedDefault, c.Number, storedSHA, ts)
	if err != nil {
		return res, err
	}
	rows, err := tx.Query(`SELECT k.id FROM knowledge k JOIN git_anchors a ON a.id=k.anchor_id WHERE k.project=? AND a.pr=? ORDER BY k.id`, remote, c.Number)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return res, err
		}
		res.Knowledge = append(res.Knowledge, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}
	// REQ-834: the package of the pull request is merged and not yet checked; the
	// workflow package-close sets what it finds.
	if c.Action != "sync" {
		if err := markPackagesMergedTx(tx, remote, c.Number); err != nil {
			return res, err
		}
	}
	rows, err = tx.Query(`SELECT m.request_id FROM work_package_requests m JOIN work_packages p ON p.id=m.package_id WHERE p.project=? AND p.pr=?`, remote, c.Number)
	if err != nil {
		return res, err
	}
	var reqs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return res, err
		}
		reqs = append(reqs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}
	note := mergeNote(c.Number, storedTitle, base, res.Knowledge, res.GhostsPromoted)
	for _, id := range reqs {
		if _, err := tx.Exec(`INSERT INTO request_activity(request_id,kind,person,data,created_at) VALUES(?,'pr.merged','github',?,?)`, id, note, ts); err != nil {
			return res, err
		}
		res.RequestsNotified++
	}
	// Request und PR fertig: der Request schließt (request_autoclose.go). Ein
	// Nachholen (sync) ist Geschichte und setzt auch hier nichts in Gang.
	if c.Action != "sync" {
		settled, err := mergedRequestsTx(tx, remote)
		if err != nil {
			return res, err
		}
		if err := closeSettledRequestsTx(tx, settled, ts); err != nil {
			return res, err
		}
	}
	return res, tx.Commit()
}

// mergeNote ist der einzeilige Vermerk am Request: welches Branch-Wissen mit dem
// PR hineingegangen ist.
func mergeNote(pr int64, title, base string, knowledge []int64, ghosts int) string {
	const maxListed = 50
	var ids []string
	for i, id := range knowledge {
		if i == maxListed {
			ids = append(ids, fmt.Sprintf("+%d more", len(knowledge)-maxListed))
			break
		}
		ids = append(ids, knref.Format(id))
	}
	know := "no branch knowledge"
	if len(ids) > 0 {
		know = "branch knowledge " + strings.Join(ids, ", ")
	}
	out := fmt.Sprintf("PR #%d", pr)
	if title != "" {
		out += " " + title
	}
	return out + fmt.Sprintf(" merged into %s: %s; %d ghost descriptions lifted", base, know, ghosts)
}

// PullRequestBrief ist, was zu einem PR gesagt wurde: das Branch-Wissen (nach
// dem Merge das, was mit hineingegangen ist) und die Ghost-Pfade mit PR-Anker.
type PullRequestBrief struct {
	Project   string        `json:"project"`
	PR        int64         `json:"pr"`
	Known     bool          `json:"known"`
	Title     string        `json:"title,omitempty"`
	State     string        `json:"state,omitempty"`
	Head      string        `json:"head,omitempty"`
	Base      string        `json:"base,omitempty"`
	Knowledge []PRKnowledge `json:"knowledge"`
	Ghosts    []string      `json:"ghost_paths"`
}

// PRKnowledge nennt einen Wissenseintrag, der auf einem Commit des PRs entstand.
type PRKnowledge struct {
	ID      int64  `json:"id"`
	Type    string `json:"type"`
	Title   string `json:"title"`
	Branch  string `json:"branch,omitempty"`
	Status  string `json:"status"`
	Person  string `json:"person,omitempty"`
	Machine string `json:"-"`
	// Via says how the entry came to the pull request: anchor (its anchor names
	// it), branch (written on its head branch) or session (written by a session
	// linked to it, SessionID). CreatedAt is when it was written. A workflow
	// keeps an entry that came only through a session when it was written in a
	// turn of that session that worked on the pull request (REQ-881).
	Via       string `json:"-"`
	SessionID int64  `json:"-"`
	CreatedAt string `json:"-"`
}

// Ways an entry comes to a pull request (PRKnowledge.Via).
const (
	PRKnowledgeAnchor  = "anchor"
	PRKnowledgeBranch  = "branch"
	PRKnowledgeSession = "session"
)

// maxBriefCollect begrenzt, wie viele Einträge der Brief eines PRs einsammelt, bevor
// die Sichtprüfung je Eintrag (KnowledgeByID) läuft: ein Branch mit tausenden
// Einträgen soll die Seite nicht bremsen.
const maxBriefCollect = 2 * maxBriefEntries

// PullRequestBriefOf liefert die Einträge mit dem Anker dieses PRs. Das Recht,
// einzelne Einträge zu sehen, prüft der Aufrufer (Server) je Eintrag.
func (s *Store) PullRequestBriefOf(project string, pr int64) (PullRequestBrief, error) {
	if s.reader != nil {
		return s.reader.PullRequestBriefOf(project, pr)
	}
	project = scopeNormalize(project)
	b := PullRequestBrief{Project: project, PR: pr, Knowledge: []PRKnowledge{}, Ghosts: []string{}}
	err := s.db.QueryRow(`SELECT title,state,head_ref,base_ref FROM git_pull_requests WHERE project=? AND number=?`, project, pr).Scan(&b.Title, &b.State, &b.Head, &b.Base)
	switch {
	case err == nil:
		b.Known = true
	case !errors.Is(err, sql.ErrNoRows):
		return b, err
	}
	// Wissen des PRs (REQ-601 AC-13): was seinen Anker trägt, was auf seinem Branch
	// abgelegt wurde, und was die Sessions des PRs abgelegt haben (session_ref ist die
	// Session-ID des Harness). Sub-Agenten in eigenen Worktrees legen unter einem
	// anderen Branchnamen ab, tragen aber dieselbe Session (oder haben Commits im PR),
	// darum zählt der Weg über die Session. Wer es lesen darf, entscheidet der
	// Aufrufer je Eintrag (PullRequestBriefView).
	seen := map[int64]bool{}
	collect := func(via string, session int64, query string, args ...any) error {
		rows, err := s.db.Query(query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			k := PRKnowledge{Via: via, SessionID: session}
			if err := rows.Scan(&k.ID, &k.Type, &k.Title, &k.Branch, &k.Status, &k.Person, &k.Machine, &k.CreatedAt); err != nil {
				return err
			}
			if !seen[k.ID] && len(b.Knowledge) < maxBriefCollect {
				seen[k.ID] = true
				b.Knowledge = append(b.Knowledge, k)
			}
		}
		return rows.Err()
	}
	if err := collect(PRKnowledgeAnchor, 0, `SELECT k.id,k.type,k.title,k.branch,k.status,k.person,k.machine,k.created_at FROM knowledge k JOIN git_anchors a ON a.id=k.anchor_id
		WHERE k.project=? AND a.pr=? ORDER BY k.id`, project, pr); err != nil {
		return b, err
	}
	// Der Branchname trägt nur, solange er nie ein anderer PR war: sonst wäre es
	// dieselbe Bezeichnung für eine andere Arbeit (wie bei autoPackageTx).
	var reused int
	if b.Head != "" {
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM git_pull_requests WHERE project=? AND head_ref=? AND number<>?`, project, b.Head, pr).Scan(&reused); err != nil {
			return b, err
		}
	}
	if b.Head != "" && reused == 0 {
		if err := collect(PRKnowledgeBranch, 0, `SELECT k.id,k.type,k.title,k.branch,k.status,k.person,k.machine,k.created_at FROM knowledge k
			WHERE k.project=? AND k.branch=? ORDER BY k.id LIMIT ?`, project, b.Head, maxBriefCollect); err != nil {
			return b, err
		}
	}
	links, err := s.SessionsForPull(project, pr)
	if err != nil {
		return b, err
	}
	for _, l := range links {
		// Eine Verbindung, die nur auf einem Zeitfenster beruht (matched), trägt kein
		// Wissen in diese Liste: sie ist geraten, und das Wissen käme von einer
		// Session, die vielleicht nie an diesem PR gearbeitet hat.
		if l.Weak {
			continue
		}
		if err := collect(PRKnowledgeSession, l.SessionID, `SELECT k.id,k.type,k.title,k.branch,k.status,k.person,k.machine,k.created_at FROM knowledge k
			JOIN sessions s ON s.external_id=k.session_ref
			WHERE s.id=? AND s.project=? AND k.project=? AND k.session_ref!='' ORDER BY k.id LIMIT ?`, l.SessionID, project, project, maxBriefCollect); err != nil {
			return b, err
		}
	}
	sort.Slice(b.Knowledge, func(i, j int) bool { return b.Knowledge[i].ID < b.Knowledge[j].ID })
	rows, err := s.db.Query(`SELECT g.path FROM ghost_files g JOIN git_anchors a ON a.id=g.anchor_id WHERE g.project=? AND a.pr=?
		UNION SELECT g.path FROM ghost_branch_files g JOIN git_anchors a ON a.id=g.anchor_id WHERE g.project=? AND a.pr=? ORDER BY 1`, project, pr, project, pr)
	if err != nil {
		return b, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return b, err
		}
		b.Ghosts = append(b.Ghosts, p)
	}
	return b, rows.Err()
}

// PullSyncTarget ist ein Projekt mit Installation und den Branches, deren
// Anker noch keine PR-Nummer tragen: das, was das Nachholen abfragen muss.
type PullSyncTarget struct {
	Project        string
	InstallationID int64
	Branches       []string
}

// PullSyncTargets liefert die Ziele des Nachholens von PR-Nummern für bestehende
// Branches. project leer heißt alle Projekte mit Installation.
func (s *Store) PullSyncTargets(project string) ([]PullSyncTarget, error) {
	if s.reader != nil {
		return s.reader.PullSyncTargets(project)
	}
	project = scopeNormalize(project)
	rows, err := s.db.Query(`SELECT p.remote, gs.installation_id FROM projects p
		JOIN git_sources gs ON gs.org_id=p.org_id AND gs.installation_id>0 AND p.remote LIKE 'github.com/' || gs.login || '/%'
		WHERE ?='' OR p.remote=? ORDER BY p.remote`, project, project)
	if err != nil {
		return nil, err
	}
	var out []PullSyncTarget
	for rows.Next() {
		var t PullSyncTarget
		if err := rows.Scan(&t.Project, &t.InstallationID); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		br, err := s.db.Query(`SELECT DISTINCT branch FROM git_anchors WHERE pr IS NULL AND branch!='' AND id IN (`+projectAnchorIDs+`) ORDER BY branch`, out[i].Project)
		if err != nil {
			return nil, err
		}
		for br.Next() {
			var b string
			if err := br.Scan(&b); err != nil {
				br.Close()
				return nil, err
			}
			out[i].Branches = append(out[i].Branches, b)
		}
		br.Close()
	}
	return out, nil
}

// normalizeEventTime macht aus dem Zeitstempel eines Ereignisses (RFC 3339 von
// GitHub) eine Form, die sich als Text richtig vergleichen lässt: UTC, feste Breite.
// Ein Wert, der keine Zeit ist, wird zu "": er gilt dann als der älteste.
func normalizeEventTime(raw string) string {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

// PullsMergedInto are the pull requests that were merged into another branch than the base
// of the given pull request and whose commits the given pull request carries: for a release
// pull request, what it brings from dev to main. A pull request counts when its merge commit
// is a commit of the given pull request, or when one of its own commits is (merge commit style).
// Only pull requests merged after the last release pull request that went into the same base
// count, at most MaxPullsMergedInto of them. Oldest number first.
func (s *Store) PullsMergedInto(project string, pr int64) ([]int64, error) {
	if s.reader != nil {
		return s.reader.PullsMergedInto(project, pr)
	}
	project = scopeNormalize(project)
	rows, err := s.db.Query(`SELECT p.number FROM git_pull_requests p
		WHERE p.project=?1 AND p.state='merged' AND p.number!=?2
		AND p.base_ref!=COALESCE((SELECT base_ref FROM git_pull_requests WHERE project=?1 AND number=?2),'')
		AND p.merged_at>COALESCE((SELECT MAX(l.merged_at) FROM git_pull_requests l WHERE l.project=?1 AND l.number!=?2 AND l.state='merged'
		  AND l.head_ref LIKE 'release/%' AND l.base_ref=(SELECT base_ref FROM git_pull_requests WHERE project=?1 AND number=?2)),'')
		AND ((p.merge_sha!='' AND p.merge_sha IN (SELECT sha FROM git_pr_commits WHERE project=?1 AND pr=?2 AND in_pr=1))
		  OR EXISTS(SELECT 1 FROM git_pr_commits o JOIN git_pr_commits r ON r.project=o.project AND r.sha=o.sha AND r.pr=?2 AND r.in_pr=1
		    WHERE o.project=p.project AND o.pr=p.number AND o.in_pr=1))
		ORDER BY p.merged_at DESC, p.number DESC LIMIT ?3`, project, pr, MaxPullsMergedInto)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	slices.Sort(out)
	return out, rows.Err()
}

// MaxPullsMergedInto bounds what PullsMergedInto reads.
const MaxPullsMergedInto = 200

// PullTextOf is the title and the text of a pull request, nothing else.
func (s *Store) PullTextOf(project string, pr int64) (title, body string) {
	if s.reader != nil {
		return s.reader.PullTextOf(project, pr)
	}
	_ = s.db.QueryRow(`SELECT title, body FROM git_pull_requests WHERE project=? AND number=?`, scopeNormalize(project), pr).Scan(&title, &body)
	return title, body
}

// ReleaseCarriesOnlyMerged says whether every commit of the pull request is accounted for by the
// given merged pull requests: it is their merge commit, one of their own commits, or a merge
// commit (two parents or more) that carries no code of its own. A commit without a stored parent
// list counts as code of its own, and so does a full list of commits (the list may be cut).
func (s *Store) ReleaseCarriesOnlyMerged(project string, pr int64, merged []int64) (bool, error) {
	if s.reader != nil {
		return s.reader.ReleaseCarriesOnlyMerged(project, pr, merged)
	}
	project = scopeNormalize(project)
	if len(merged) == 0 {
		return false, nil
	}
	allowed := map[string]bool{}
	for _, n := range merged {
		var ms string
		_ = s.db.QueryRow(`SELECT merge_sha FROM git_pull_requests WHERE project=? AND number=?`, project, n).Scan(&ms)
		if ms != "" {
			allowed[strings.ToLower(ms)] = true
		}
		rows, err := s.db.Query(`SELECT sha FROM git_pr_commits WHERE project=? AND pr=? AND in_pr=1`, project, n)
		if err != nil {
			return false, err
		}
		for rows.Next() {
			var sha string
			if err := rows.Scan(&sha); err != nil {
				rows.Close()
				return false, err
			}
			allowed[strings.ToLower(sha)] = true
		}
		rows.Close()
	}
	rows, err := s.db.Query(`SELECT c.sha, COALESCE(m.parents,'[]') FROM git_pr_commits c
		LEFT JOIN git_commit_meta m ON m.project=c.project AND m.sha=c.sha
		WHERE c.project=? AND c.pr=? AND c.in_pr=1`, project, pr)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var sha, parents string
		if err := rows.Scan(&sha, &parents); err != nil {
			return false, err
		}
		count++
		if allowed[strings.ToLower(sha)] {
			continue
		}
		var ps []string
		if json.Unmarshal([]byte(parents), &ps) == nil && len(ps) >= 2 {
			continue
		}
		return false, nil
	}
	return count > 0 && count < MaxPullCommits, rows.Err()
}
