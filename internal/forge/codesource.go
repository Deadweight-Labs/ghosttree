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
	"time"
)

var (
	// ErrFileMissing: nothing is at that path of the commit. It is the answer
	// "does not exist", not a failure to look.
	ErrFileMissing = errors.New("github has no such path at that commit")
	// ErrNotAFile: something is at that path, but it has no blob to read: a
	// directory, a symbolic link or a submodule. It exists.
	ErrNotAFile = errors.New("the path exists but is not a regular file")
	// ErrBadPath: the path is not one a repository can have (an empty segment, "."
	// or ".."); asking was refused, which says nothing about the repository.
	ErrBadPath = errors.New("not a path of a repository")
)

// maxFileBytes is the largest file FileAt reads; the contents interface of
// GitHub does not return more than a megabyte anyway.
const maxFileBytes = 1 << 20

// BranchHead is the commit a branch points at now and when it was made. An empty
// branch means the default branch of the repository, which is returned by name.
// It needs the contents right; a token that lacks it is ErrPermissionMissing.
func (g *GitHubApp) BranchHead(ctx context.Context, installationID int64, repo, branch string) (name, sha string, at time.Time, err error) {
	parts, ok := repoParts(repo)
	if !ok {
		return "", "", time.Time{}, fmt.Errorf("branch: repo must look like github.com/owner/repo")
	}
	tok, err := g.installationToken(ctx, installationID, map[string]string{"contents": "read"})
	if err != nil {
		return "", "", time.Time{}, tokenRefusal(err)
	}
	base := "/repos/" + url.PathEscape(parts[1]) + "/" + url.PathEscape(parts[2])
	if branch == "" {
		var info struct {
			DefaultBranch string `json:"default_branch"`
		}
		if err := g.getAs(ctx, tok, base, &info); err != nil {
			return "", "", time.Time{}, commitRefusal(err)
		}
		if info.DefaultBranch == "" {
			return "", "", time.Time{}, ErrCommitUnavailable
		}
		branch = info.DefaultBranch
	}
	var br struct {
		Commit struct {
			SHA    string `json:"sha"`
			Commit struct {
				Committer struct {
					Date time.Time `json:"date"`
				} `json:"committer"`
			} `json:"commit"`
		} `json:"commit"`
	}
	// The branch name is a single segment of the address: a name with a slash is
	// escaped as one, which GitHub reads as the branch.
	if err := g.getAs(ctx, tok, base+"/branches/"+url.PathEscape(branch), &br); err != nil {
		return "", "", time.Time{}, commitRefusal(err)
	}
	sha = strings.ToLower(br.Commit.SHA)
	if !hexSHA(sha) {
		return "", "", time.Time{}, ErrCommitUnavailable
	}
	return branch, sha, br.Commit.Commit.Committer.Date, nil
}

// FileAt reads one file of a commit (GET /repos/{owner}/{repo}/contents/{path}?ref=sha)
// with the text of the file and its git blob hash. Nothing at the path is
// ErrFileMissing; a directory, a symbolic link or a submodule is ErrNotAFile
// (it exists); a path no repository can have is ErrBadPath. The path comes from
// text a stranger may have written: every segment is escaped before it is put into
// the address.
func (g *GitHubApp) FileAt(ctx context.Context, installationID int64, repo, sha, path string) (content []byte, blob string, err error) {
	parts, ok := repoParts(repo)
	if !ok || !hexSHA(sha) {
		return nil, "", fmt.Errorf("file: repo must look like github.com/owner/repo and the sha must be hexadecimal")
	}
	segs := strings.Split(path, "/")
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return nil, "", ErrBadPath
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
	// A directory is an array.
	if t := strings.TrimSpace(string(raw)); strings.HasPrefix(t, "[") {
		return nil, "", ErrNotAFile
	}
	var f struct {
		Type     string `json:"type"`
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
		SHA      string `json:"sha"`
		Size     int    `json:"size"`
	}
	if json.Unmarshal(raw, &f) != nil {
		return nil, "", fmt.Errorf("github gave an answer that cannot be read")
	}
	if f.Type != "file" {
		return nil, "", ErrNotAFile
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
