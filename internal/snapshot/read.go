package snapshot

import (
	"bytes"
	"context"
	"fmt"
	"io"
)

const readPageSize = 100

// Reader reads a stored snapshot: the client, which gets what the server gives an
// agent, or the store itself, which gives the operator everything.
type Reader interface {
	ContextSnapshot(ctx context.Context, project, name string) (Head, map[string]int64, error)
	ContextSnapshotEntries(ctx context.Context, project, name string, filter EntryFilter) (EntryPage, error)
}

// WithheldError is the refusal of an entry whose text agents do not get.
func WithheldError(domain, key string) *RuleError {
	return &RuleError{Code: "snapshot_entry_withheld",
		Message: "agents do not get the text of " + domain + "/" + key + ", because the account that wrote it may not write in the project; a person reads the entry in the web interface, the operator exports the whole snapshot on the server host: ctx snapshot export <name> --project <remote> --db <database>"}
}

// Export writes the snapshot, or the part filter names, as an export file. An
// export is complete or there is none: a withheld entry in it is an error.
func Export(ctx context.Context, r Reader, project, name string, filter *ExportFilter, dst io.Writer) error {
	if filter != nil && filter.Key != nil && (filter.Domain == "" || *filter.Key == "") {
		return &RuleError{Code: "snapshot_invalid_filter"}
	}
	head, counts, err := r.ContextSnapshot(ctx, project, name)
	if err != nil {
		return err
	}
	entries, withheld, err := readEntries(ctx, r, project, name, filter)
	if err != nil {
		return err
	}
	for i := range entries {
		if withheld[i] {
			return WithheldError(entries[i].Domain, entries[i].Key)
		}
	}
	return WriteExport(dst, head, counts, entries, filter)
}

// Verify reads the whole snapshot and checks it against its head. Entries the
// reader does not get are counted; with one of them the result is not full.
func Verify(ctx context.Context, r Reader, project, name string) (Verification, error) {
	head, counts, err := r.ContextSnapshot(ctx, project, name)
	if err != nil {
		return Verification{}, err
	}
	entries, withheld, err := readEntries(ctx, r, project, name, nil)
	if err != nil {
		return Verification{}, err
	}
	if len(withheld) == 0 {
		var exported bytes.Buffer
		if err := WriteExport(&exported, head, counts, entries, nil); err != nil {
			return Verification{}, err
		}
		return VerifyExport(&exported)
	}
	if err := ValidateHead(head, counts); err != nil {
		return Verification{}, err
	}
	if err := verifyEntries(head, counts, entries, true, withheld); err != nil {
		return Verification{}, err
	}
	digest := head.ContentDigest
	return Verification{SnapshotName: head.Name, EntryCount: int64(len(entries)), HeadBound: head.SchemaVersion >= 3, Digest: &digest, Withheld: int64(len(withheld))}, nil
}

// readEntries reads every entry the filter names with its payload; withheld are
// the indexes of those that came without one.
func readEntries(ctx context.Context, r Reader, project, name string, filter *ExportFilter) (entries []Entry, withheld map[int]bool, err error) {
	if filter != nil && filter.Key != nil {
		page, err := r.ContextSnapshotEntries(ctx, project, name, EntryFilter{Domain: filter.Domain, Key: *filter.Key})
		if err != nil {
			return nil, nil, err
		}
		if page.Exact == nil {
			return nil, nil, fmt.Errorf("context snapshot exact entry response omitted payload")
		}
		if page.Exact.Domain != filter.Domain || page.Exact.Key != *filter.Key {
			return nil, nil, fmt.Errorf("context snapshot exact entry does not match requested key %s/%s", filter.Domain, *filter.Key)
		}
		return []Entry{*page.Exact}, nil, nil
	}

	domain := ""
	if filter != nil {
		domain = filter.Domain
	}
	withheld = map[int]bool{}
	cursor := ""
	seen := map[string]struct{}{cursor: {}}
	for {
		page, err := r.ContextSnapshotEntries(ctx, project, name, EntryFilter{Domain: domain, Cursor: cursor, Limit: readPageSize})
		if err != nil {
			return nil, nil, err
		}
		for _, summary := range page.Entries {
			if summary.Withheld {
				withheld[len(entries)] = true
				entries = append(entries, Entry{Domain: summary.Domain, Key: summary.Key, PayloadDigest: summary.PayloadDigest, PayloadSize: summary.PayloadSize})
				continue
			}
			exact, err := r.ContextSnapshotEntries(ctx, project, name, EntryFilter{Domain: summary.Domain, Key: summary.Key})
			if err != nil {
				return nil, nil, err
			}
			if exact.Exact == nil {
				return nil, nil, fmt.Errorf("context snapshot exact entry response omitted payload for %s/%s", summary.Domain, summary.Key)
			}
			if !entryMatchesSummary(*exact.Exact, summary) {
				return nil, nil, fmt.Errorf("context snapshot exact entry does not match summary for %s/%s", summary.Domain, summary.Key)
			}
			entries = append(entries, *exact.Exact)
		}
		if page.NextCursor == "" {
			return entries, withheld, nil
		}
		if _, duplicate := seen[page.NextCursor]; duplicate {
			return nil, nil, fmt.Errorf("context snapshot entries returned a repeated cursor")
		}
		cursor = page.NextCursor
		seen[cursor] = struct{}{}
	}
}

func entryMatchesSummary(entry Entry, summary EntrySummary) bool {
	return entry.Domain == summary.Domain && entry.Key == summary.Key &&
		entry.PayloadDigest == summary.PayloadDigest && entry.PayloadSize == summary.PayloadSize
}
