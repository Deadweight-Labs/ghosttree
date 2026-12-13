package store

// ProjectActivity is, for each of the given projects, the time of the newest
// sign of work in it: a request that changed, a session that was seen, a pull
// request that moved. Projects without any are left out of the result. The
// caller passes only projects the viewer may open; nothing else is read.
func (s *Store) ProjectActivity(projects []string) (map[string]string, error) {
	if s.reader != nil {
		return s.reader.ProjectActivity(projects)
	}
	out := make(map[string]string, len(projects))
	if len(projects) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(projects)*3)
	for range 3 {
		for _, p := range projects {
			args = append(args, p)
		}
	}
	in := placeholders(len(projects))
	rows, err := s.db.Query(`SELECT project, MAX(at) FROM (
		SELECT project, updated_at AS at FROM requests WHERE project IN (`+in+`)
		UNION ALL SELECT project, last_seen_at FROM sessions WHERE project IN (`+in+`)
		UNION ALL SELECT project, updated_at FROM git_pull_requests WHERE project IN (`+in+`))
		GROUP BY project`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var project, at string
		if err := rows.Scan(&project, &at); err != nil {
			return nil, err
		}
		out[project] = at
	}
	return out, rows.Err()
}
