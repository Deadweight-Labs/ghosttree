package client

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/snapshot"
)

type contextSnapshotHeadResponse struct {
	Snapshot snapshot.Head    `json:"snapshot"`
	Counts   map[string]int64 `json:"counts"`
}

type contextSnapshotCreateResponse struct {
	Snapshot snapshot.Head      `json:"snapshot"`
	Counts   map[string]int64   `json:"counts"`
	Created  bool               `json:"created"`
	Warnings []snapshot.Warning `json:"warnings"`
}

func (c *Client) CreateContextSnapshot(ctx context.Context, in snapshot.CreateInput) (snapshot.CreateResult, error) {
	var response contextSnapshotCreateResponse
	if err := c.doContext(ctx, http.MethodPost, "/api/context-snapshots", nil, in, &response); err != nil {
		return snapshot.CreateResult{}, err
	}
	if response.Counts != nil {
		response.Snapshot.Counts = response.Counts
	}
	return snapshot.CreateResult{Snapshot: response.Snapshot, Created: response.Created, Warnings: response.Warnings}, nil
}

func (c *Client) ContextSnapshots(ctx context.Context, filter snapshot.ListFilter) (snapshot.SnapshotPage, error) {
	query := url.Values{"project": {filter.Project}}
	if filter.Cursor != "" {
		query.Set("cursor", filter.Cursor)
	}
	if filter.Limit > 0 {
		query.Set("limit", strconv.Itoa(filter.Limit))
	}
	var page snapshot.SnapshotPage
	err := c.doContext(ctx, http.MethodGet, "/api/context-snapshots", query, nil, &page)
	return page, err
}

func (c *Client) ContextSnapshot(ctx context.Context, project, name string) (snapshot.Head, map[string]int64, error) {
	query := url.Values{"project": {project}}
	var response contextSnapshotHeadResponse
	err := c.doContext(ctx, http.MethodGet, contextSnapshotPath(name), query, nil, &response)
	if err != nil {
		return snapshot.Head{}, nil, err
	}
	response.Snapshot.Counts = response.Counts
	return response.Snapshot, response.Counts, nil
}

func (c *Client) ContextSnapshotEntries(ctx context.Context, project, name string, filter snapshot.EntryFilter) (snapshot.EntryPage, error) {
	query := url.Values{"project": {project}}
	if filter.Domain != "" {
		query.Set("domain", filter.Domain)
	}
	if filter.Key != "" {
		query.Set("key", filter.Key)
	}
	if filter.Cursor != "" {
		query.Set("cursor", filter.Cursor)
	}
	if filter.Limit > 0 {
		query.Set("limit", strconv.Itoa(filter.Limit))
	}
	var page snapshot.EntryPage
	err := c.doContext(ctx, http.MethodGet, contextSnapshotPath(name)+"/entries", query, nil, &page)
	return page, err
}

func (c *Client) ExportContextSnapshot(ctx context.Context, project, name string, filter *snapshot.ExportFilter, dst io.Writer) error {
	return snapshot.Export(ctx, c, project, name, filter, dst)
}

func (c *Client) VerifyContextSnapshot(ctx context.Context, project, name string) (snapshot.Verification, error) {
	return snapshot.Verify(ctx, c, project, name)
}

func contextSnapshotPath(name string) string {
	segment := url.PathEscape(name)
	segment = strings.ReplaceAll(segment, "+", "%2B")
	return "/api/context-snapshots/" + segment
}
