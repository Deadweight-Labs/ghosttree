package client

import (
	"net/url"
	"strconv"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// InsightsParams sind die Achsen von GET /api/projects/{p}/insights; leere
// Felder bleiben weg und der Server setzt die Vorgabe.
type InsightsParams struct {
	From, To, Bucket string
	Branch, Label    string
	Package, Feature int64
}

// Insights liest die Kennzahlen eines Projekts (REQ-835).
func (c *Client) Insights(project string, p InsightsParams) (store.Insights, error) {
	q := url.Values{}
	for k, v := range map[string]string{"from": p.From, "to": p.To, "bucket": p.Bucket, "branch": p.Branch, "label": p.Label} {
		if v != "" {
			q.Set(k, v)
		}
	}
	for k, v := range map[string]int64{"package": p.Package, "feature": p.Feature} {
		if v > 0 {
			q.Set(k, strconv.FormatInt(v, 10))
		}
	}
	var out store.Insights
	err := c.do("GET", "/api/projects/"+url.PathEscape(project)+"/insights", q, nil, &out)
	return out, err
}
