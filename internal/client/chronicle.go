package client

import (
	"net/url"
	"strconv"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// ChronicleParams are the axes of GET /api/projects/{p}/chronicle; empty fields stay out.
type ChronicleParams struct {
	Branch, Since, Kind string
	Limit               int
}

// ChronicleList is the answer: the entries of a repository's chronicle, newest first.
type ChronicleList struct {
	Project string                    `json:"project"`
	Branch  string                    `json:"branch,omitempty"`
	Entries []store.ChronicleEntryRow `json:"entries"`
}

// Chronicle reads the chronicle of a project (REQ-836).
func (c *Client) Chronicle(project string, p ChronicleParams) (ChronicleList, error) {
	q := url.Values{}
	for k, v := range map[string]string{"branch": p.Branch, "since": p.Since, "kind": p.Kind} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if p.Limit > 0 {
		q.Set("limit", strconv.Itoa(p.Limit))
	}
	var out ChronicleList
	err := c.do("GET", "/api/projects/"+url.PathEscape(project)+"/chronicle", q, nil, &out)
	return out, err
}
