package store

import (
	"context"
	"encoding/json"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/snapshot"
)

// ContextSnapshotEntries reads a snapshot for an agent: of knowledge and
// descriptions it does not get, the list names key and digest (withheld), and the
// entry itself is refused. The stored snapshot stays as it was sealed; the operator
// reads it from the store. The delivery rule is asked now, about the text the
// snapshot holds: a review counts only when it is in the snapshot.
func (a *ProjectAccess) ContextSnapshotEntries(ctx context.Context, project, name string, filter snapshot.EntryFilter) (snapshot.EntryPage, error) {
	page, err := a.st.ContextSnapshotEntries(ctx, project, name, filter)
	if err != nil {
		return page, err
	}
	if e := page.Exact; e != nil {
		if ok, err := a.deliversSnapshotEntry(project, e.Domain, e.Payload); err != nil || !ok {
			if err == nil {
				err = snapshot.WithheldError(e.Domain, e.Key)
			}
			return snapshot.EntryPage{}, err
		}
		return page, nil
	}
	authors, err := a.st.snapshotEntryAuthors(ctx, project, name, page.Entries)
	if err != nil {
		return snapshot.EntryPage{}, err
	}
	for i, e := range page.Entries {
		if raw, ok := authors[[2]string{e.Domain, e.Key}]; ok {
			delivers, err := a.deliversSnapshotEntry(project, e.Domain, raw)
			if err != nil {
				return snapshot.EntryPage{}, err
			}
			page.Entries[i].Withheld = !delivers
		}
	}
	return page, nil
}

// deliversSnapshotEntry asks the delivery rule about the payload of an entry.
// Requests and documents have no author rule. What held_entries keeps back of them
// is not asked here yet.
func (a *ProjectAccess) deliversSnapshotEntry(project, domain string, payload []byte) (bool, error) {
	switch domain {
	case "knowledge":
		var p knowledgePayloadV1
		if err := json.Unmarshal(payload, &p); err != nil {
			return false, integrityStoreError("knowledge payload")
		}
		return a.CanDeliverKnowledge(Knowledge{ID: p.ID, Scope: scope.Axes{Project: project}, Person: p.Person.Label,
			CreatedAt: p.CreatedAt, ConfirmedBy: p.ConfirmedBy.Label, Confidence: p.Confidence}), nil
	case "ghost":
		var p ghostPayloadV1
		if err := json.Unmarshal(payload, &p); err != nil {
			return false, integrityStoreError("ghost payload")
		}
		return a.CanDeliverGhost(GhostFile{Project: project, Path: p.Path, Person: p.Person.Label, Harness: p.Harness, SessionRef: p.SessionRef}), nil
	}
	return true, nil
}

// snapshotEntryAuthors reads the payloads of the listed knowledge and descriptions
// without their long texts.
func (s *Store) snapshotEntryAuthors(ctx context.Context, project, name string, list []snapshot.EntrySummary) (map[[2]string][]byte, error) {
	if s.reader != nil {
		return s.reader.snapshotEntryAuthors(ctx, project, name, list)
	}
	keys := [][2]string{}
	for _, e := range list {
		if e.Domain == "knowledge" || e.Domain == "ghost" {
			keys = append(keys, [2]string{e.Domain, e.Key})
		}
	}
	out := make(map[[2]string][]byte, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	raw, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT e.domain, e.entry_key, json_remove(CAST(e.payload AS TEXT),'$.body','$.evidence','$.description')
		FROM json_each(?) j CROSS JOIN context_snapshot_entries e ON e.domain=json_extract(j.value,'$[0]') AND e.entry_key=json_extract(j.value,'$[1]')
		WHERE e.snapshot_id=(SELECT id FROM context_snapshots WHERE project=? AND name=? AND state='sealed')`, string(raw), project, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key [2]string
		var payload []byte
		if err := rows.Scan(&key[0], &key[1], &payload); err != nil {
			return nil, err
		}
		out[key] = payload
	}
	return out, rows.Err()
}
