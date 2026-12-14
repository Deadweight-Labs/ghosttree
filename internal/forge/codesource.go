package forge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ErrFileMissing: the file is not in the commit (or is a directory). It is the
// answer "does not exist", not a failure to look.
var ErrFileMissing = errors.New("github has no such file at that commit")

// maxFileBytes is the largest file FileAt reads; the contents interface of
// GitHub does not return more than a megabyte anyway.
const maxFileBytes = 1 << 20

// DefaultBranchHead names the default branch of a repository and the commit it
// points at now (GET /repos/{owner}/{repo}, then .../branches/{branch}). It
// needs only the metadata and contents rights; a token that lacks them comes
// back as ErrPermissionMissing.
func (g *GitHubApp) DefaultBranchHead(ctx context.Context, installationID int64, repo string) (branch, sha string, err error) {
	parts, ok := repoParts(repo)
	if !ok {
		return "", "", fmt.Errorf("default branch: repo must look like github.com/owner/repo")
	}
	tok, err := g.installationToken(ctx, installationID, map[string]string{"contents": "read"})
	if err != nil {
		return "", "", tokenRefusal(err)
	}
	base := "/repos/" + url.PathEscape(parts[1]) + "/" + url.PathEscape(parts[2])
	var info struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := g.getAs(ctx, tok, base, &info); err != nil {
		return "", "", commitRefusal(err)
	}
	if info.DefaultBranch == "" {
		return "", "", ErrCommitUnavailable
	}
	var br struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := g.getAs(ctx, tok, base+"/branches/"+url.PathEscape(info.DefaultBranch), &br); err != nil {
		return "", "", commitRefusal(err)
	}
	sha = strings.ToLower(br.Commit.SHA)
	if !hexSHA(sha) {
		return "", "", ErrCommitUnavailable
	}
	return info.DefaultBranch, sha, nil
}

// FileAt reads one file of a commit (GET /repos/{owner}/{repo}/contents/{path}?ref=sha)
// with the text of the file and its git blob hash. A path that is not a file of
// the commit is ErrFileMissing. The path comes from text a stranger may have
// written: it is cleaned and every segment escaped before it is put into the address.
func (g *GitHubApp) FileAt(ctx context.Context, installationID int64, repo, sha, path string) (content []byte, blob string, err error) {
	parts, ok := repoParts(repo)
	if !ok || !hexSHA(sha) {
		return nil, "", fmt.Errorf("file: repo must look like github.com/owner/repo and the sha must be hexadecimal")
	}
	segs := strings.Split(path, "/")
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return nil, "", ErrFileMissing
		}
	}
	tok, err := g.installationToken(ctx, installationID, map[string]string{"contents": "read"})
	if err != nil {
		return nil, "", tokenRefusal(err)
	}
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	var raw json.RawMessage
	err = g.getAs(ctx, tok, "/repos/"+url.PathEscape(parts[1])+"/"+url.PathEscape(parts[2])+"/contents/"+strings.Join(segs, "/")+"?ref="+url.QueryEscape(sha), &raw)
	if err != nil {
		var se *statusError
		if errors.As(err, &se) && se.code == http.StatusNotFound {
			return nil, "", ErrFileMissing
		}
		return nil, "", commitRefusal(err)
	}
	var f struct {
		Type     string `json:"type"`
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
		SHA      string `json:"sha"`
		Size     int    `json:"size"`
	}
	// A directory is an array: not a file.
	if json.Unmarshal(raw, &f) != nil || f.Type != "file" {
		return nil, "", ErrFileMissing
	}
	if f.Encoding != "base64" || f.Size > maxFileBytes {
		return nil, "", fmt.Errorf("github gave the file in a form that cannot be read (%s, %d bytes)", f.Encoding, f.Size)
	}
	data, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
	if err != nil {
		return nil, "", fmt.Errorf("github gave a file that is not base64")
	}
	return data, strings.ToLower(f.SHA), nil
}
