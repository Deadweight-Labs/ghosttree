package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// The review of the bot (REQ-838 AC-4, REQ-613 AC-4): where the GitHub App has
// the right "Pull requests: write", ghosttree writes one comment on the pull
// request that it updates with every review, and a pull request review that
// approves or requests changes. Both are only the interface: the right is not
// part of the App's default set, so a refusal comes back as ErrPermissionMissing
// and the caller leaves it alone.

// Verdicts of a pull request review.
const (
	ReviewComment        = "COMMENT"
	ReviewRequestChanges = "REQUEST_CHANGES"
)

// CommentMarker is hidden in the comment of the bot, so that the comment can
// be recognised as the bot's.
const CommentMarker = "<!-- ghosttree:pr-review -->"

const maxReviewBody = 60000

func (g *GitHubApp) prWrite(ctx context.Context, installationID int64, method, repo, path string, body any, out any) error {
	parts, ok := repoParts(repo)
	if !ok {
		return fmt.Errorf("pull request review: repo must look like github.com/owner/repo")
	}
	tok, err := g.installationToken(ctx, installationID, map[string]string{"pull_requests": "write"})
	if err != nil {
		return tokenRefusal(err)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	target := g.cfg.APIBase + "/repos/" + url.PathEscape(parts[1]) + "/" + url.PathEscape(parts[2]) + path
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")
	if err := g.do(req, out); err != nil {
		var se *statusError
		if errors.As(err, &se) && (se.code == http.StatusForbidden || se.code == http.StatusUnauthorized) {
			return ErrPermissionMissing
		}
		return err
	}
	return nil
}

func clipBody(s string) string {
	if r := []rune(s); len(r) > maxReviewBody {
		return string(r[:maxReviewBody]) + "…"
	}
	return s
}

// UpsertPullComment writes the bot's comment on a pull request: it updates the
// comment existingID (the one an earlier call made) or, without one or when
// GitHub does not know it any more, adds it. It returns the id of the comment,
// so that the next push updates it instead of adding another.
func (g *GitHubApp) UpsertPullComment(ctx context.Context, installationID int64, repo string, number int64, body string, existingID int64) (int64, error) {
	if number <= 0 {
		return 0, fmt.Errorf("pull request comment: number must be positive")
	}
	if !strings.Contains(body, CommentMarker) {
		body = CommentMarker + "\n" + body
	}
	body = clipBody(body)
	if existingID > 0 {
		var out struct {
			ID int64 `json:"id"`
		}
		err := g.prWrite(ctx, installationID, http.MethodPatch, repo, fmt.Sprintf("/issues/comments/%d", existingID), map[string]string{"body": body}, &out)
		if err == nil {
			if out.ID == 0 {
				out.ID = existingID
			}
			return out.ID, nil
		}
		var se *statusError
		if !errors.As(err, &se) || se.code != http.StatusNotFound {
			return 0, err
		}
	}
	var out struct {
		ID int64 `json:"id"`
	}
	if err := g.prWrite(ctx, installationID, http.MethodPost, repo, fmt.Sprintf("/issues/%d/comments", number), map[string]string{"body": body}, &out); err != nil {
		return 0, err
	}
	return out.ID, nil
}

// SubmitPullReview writes a review on a pull request: ReviewComment or
// ReviewRequestChanges, on the commit headSHA. It returns the id of the review.
func (g *GitHubApp) SubmitPullReview(ctx context.Context, installationID int64, repo string, number int64, headSHA, verdict, body string) (int64, error) {
	if number <= 0 || !hexSHA(headSHA) {
		return 0, fmt.Errorf("pull request review: number must be positive and the sha hexadecimal")
	}
	if verdict != ReviewComment && verdict != ReviewRequestChanges {
		return 0, fmt.Errorf("pull request review: verdict must be %s or %s (the App never approves)", ReviewComment, ReviewRequestChanges)
	}
	var out struct {
		ID int64 `json:"id"`
	}
	err := g.prWrite(ctx, installationID, http.MethodPost, repo, fmt.Sprintf("/pulls/%d/reviews", number),
		map[string]string{"commit_id": headSHA, "event": verdict, "body": clipBody(body)}, &out)
	return out.ID, err
}

// DismissPullReview takes back a review of the bot that asked for changes (PUT
// .../reviews/{id}/dismissals), when a later commit or an owner has cleared what
// it asked for. GitHub allows it only for a review that is still standing.
func (g *GitHubApp) DismissPullReview(ctx context.Context, installationID int64, repo string, number, reviewID int64, message string) error {
	if number <= 0 || reviewID <= 0 {
		return fmt.Errorf("pull request review: number and review must be positive")
	}
	var out struct {
		ID int64 `json:"id"`
	}
	return g.prWrite(ctx, installationID, http.MethodPut, repo, fmt.Sprintf("/pulls/%d/reviews/%d/dismissals", number, reviewID), map[string]string{"message": clipBody(message)}, &out)
}
