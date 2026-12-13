// Package chronicle holds what the web pages and the API share about the chronicle of a
// repository (REQ-836): the Atom feed of a branch, and the reading of the "since" of a
// request.
package chronicle

import (
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// Feed is an Atom feed (RFC 4287). Every text is of type "text": a feed reader shows it as
// text, so nothing in an entry is ever read as markup.
type Feed struct {
	XMLName xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	Title   atomText    `xml:"title"`
	ID      string      `xml:"id"`
	Updated string      `xml:"updated"`
	Links   []atomLink  `xml:"link"`
	Entries []atomEntry `xml:"entry"`
}

type atomText struct {
	Type string `xml:"type,attr"`
	Text string `xml:",chardata"`
}

type atomLink struct {
	Rel  string `xml:"rel,attr,omitempty"`
	Href string `xml:"href,attr"`
	Type string `xml:"type,attr,omitempty"`
}

type atomEntry struct {
	Title    atomText   `xml:"title"`
	ID       string     `xml:"id"`
	Updated  string     `xml:"updated"`
	Links    []atomLink `xml:"link"`
	Category *struct {
		Term string `xml:"term,attr"`
	} `xml:"category,omitempty"`
	Summary atomText `xml:"summary"`
}

// AtomInput says what a feed shows.
type AtomInput struct {
	// Title names the feed ("repo: main"); Self is the address of the feed itself, Page the
	// address of the page it stands for; both may be relative to the server and are made
	// absolute by Base when that is set.
	Title, Self, Page, Base string
	// ID is the stable name of the feed.
	ID string
	// Link is the address of one entry; it may be empty.
	Link func(store.ChronicleEntryRow) string
}

// Atom writes the feed of the entries, newest first as read. The caller has checked the
// rights; the feed carries exactly what the page shows.
func Atom(in AtomInput, entries []store.ChronicleEntryRow) ([]byte, error) {
	abs := func(h string) string {
		if h == "" || strings.Contains(h, "://") || in.Base == "" {
			return h
		}
		return strings.TrimRight(in.Base, "/") + h
	}
	f := Feed{Title: atomText{"text", in.Title}, ID: in.ID, Updated: time.Unix(0, 0).UTC().Format(time.RFC3339)}
	if in.Self != "" {
		f.Links = append(f.Links, atomLink{Rel: "self", Href: abs(in.Self), Type: "application/atom+xml"})
	}
	if in.Page != "" {
		f.Links = append(f.Links, atomLink{Rel: "alternate", Href: abs(in.Page), Type: "text/html"})
	}
	for i, e := range entries {
		if i == 0 || e.UpdatedAt > f.Updated {
			f.Updated = e.UpdatedAt
		}
		ae := atomEntry{Title: atomText{"text", e.Headline}, ID: "urn:ghosttree:chronicle:" + strconv.FormatInt(e.ID, 10), Updated: e.UpdatedAt,
			Summary: atomText{"text", Summary(e)}}
		ae.Category = &struct {
			Term string `xml:"term,attr"`
		}{Term: e.Kind}
		if in.Link != nil {
			if h := abs(in.Link(e)); h != "" {
				ae.Links = append(ae.Links, atomLink{Rel: "alternate", Href: h, Type: "text/html"})
			}
		}
		f.Entries = append(f.Entries, ae)
	}
	out, err := xml.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), out...), nil
}

// Summary is the text of an entry as plain lines: the sentences, the references and what
// stays open.
func Summary(e store.ChronicleEntryRow) string {
	var b strings.Builder
	b.WriteString(e.Body)
	if len(e.Refs) > 0 {
		fmt.Fprintf(&b, "\n\n%s", strings.Join(e.Refs, ", "))
	}
	for _, o := range e.OpenAfter {
		b.WriteString("\n- " + o)
	}
	return strings.TrimSpace(b.String())
}

// Since reads the "since" of a request: a day (2026-12-01), an RFC 3339 time, or a span back
// from now ("7d", "2w", "36h"). It returns an RFC 3339 time, or an error.
func Since(v string, now time.Time) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	if t, err := time.Parse("2006-01-02", v); err == nil {
		return t.UTC().Format(time.RFC3339), nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.UTC().Format(time.RFC3339), nil
	}
	if len(v) >= 2 {
		n, err := strconv.Atoi(v[:len(v)-1])
		if err == nil && n > 0 && n < 100000 {
			switch v[len(v)-1] {
			case 'h':
				return now.Add(-time.Duration(n) * time.Hour).UTC().Format(time.RFC3339), nil
			case 'd':
				return now.AddDate(0, 0, -n).UTC().Format(time.RFC3339), nil
			case 'w':
				return now.AddDate(0, 0, -7*n).UTC().Format(time.RFC3339), nil
			}
		}
	}
	return "", fmt.Errorf("since is a day (2026-12-01), a time in RFC 3339 or a span such as 7d, 2w, 36h")
}
