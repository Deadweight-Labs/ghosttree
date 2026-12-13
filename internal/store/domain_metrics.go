package store

// DomainMetrics sind Zähler über den Bestand für /metrics (REQ-835). Sie tragen
// weder Projekt noch Person: nur Zustände, Bausteine und Summen.
type DomainMetrics struct {
	// Runs zählt Workflow-Läufe nach Baustein und Zustand.
	Runs []WorkflowRunCount
	// Cost ist die Summe von workflow_runs.cost_usd je Baustein.
	Cost                 []WorkflowCost
	OpenRequests         int
	OpenIdeas            int
	StagedKnowledge      int
	OpenRunbookProposals int
}

type WorkflowRunCount struct {
	Workflow, State string
	N               int
}

type WorkflowCost struct {
	Workflow string
	USD      float64
}

func (s *Store) DomainMetrics() (DomainMetrics, error) {
	if s.reader != nil {
		return s.reader.DomainMetrics()
	}
	var m DomainMetrics
	rows, err := s.db.Query(`SELECT workflow,state,COUNT(*) FROM workflow_runs GROUP BY workflow,state ORDER BY workflow,state`)
	if err != nil {
		return m, err
	}
	for rows.Next() {
		var c WorkflowRunCount
		if err := rows.Scan(&c.Workflow, &c.State, &c.N); err != nil {
			rows.Close()
			return m, err
		}
		m.Runs = append(m.Runs, c)
	}
	if err := rows.Close(); err != nil {
		return m, err
	}
	crows, err := s.db.Query(`SELECT workflow,COALESCE(SUM(cost_usd),0) FROM workflow_runs GROUP BY workflow ORDER BY workflow`)
	if err != nil {
		return m, err
	}
	for crows.Next() {
		var c WorkflowCost
		if err := crows.Scan(&c.Workflow, &c.USD); err != nil {
			crows.Close()
			return m, err
		}
		m.Cost = append(m.Cost, c)
	}
	if err := crows.Close(); err != nil {
		return m, err
	}
	for _, q := range []struct {
		to  *int
		sql string
	}{
		{&m.OpenRequests, `SELECT COUNT(*) FROM requests WHERE state='open'`},
		{&m.OpenIdeas, `SELECT COUNT(*) FROM ideas WHERE state='open'`},
		{&m.StagedKnowledge, `SELECT COUNT(*) FROM knowledge WHERE confidence IN ('staged','quarantined') AND status='active'`},
		{&m.OpenRunbookProposals, `SELECT COUNT(*) FROM runbook_proposals WHERE state='open'`},
	} {
		if err := s.db.QueryRow(q.sql).Scan(q.to); err != nil {
			return m, err
		}
	}
	return m, nil
}
