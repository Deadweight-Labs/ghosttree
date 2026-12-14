package store

import (
	"database/sql"
	"errors"
)

// PRBotState is what the bot of the review has written on a pull request: the id
// of its comment (0 when there is none), the head commit its last review was
// written for, and the id of a review that asks for changes and has not been
// dismissed (0 when there is none).
type PRBotState struct {
	CommentID, ChangesReviewID int64
	ReviewedHead               string
}

// PRBot reads the state of the bot on a pull request.
func (s *Store) PRBot(project string, pr int64) (PRBotState, error) {
	if s.reader != nil {
		return s.reader.PRBot(project, pr)
	}
	var b PRBotState
	err := s.db.QueryRow(`SELECT comment_id, review_head, changes_review_id FROM pr_review_comments WHERE project=? AND pr=?`, scopeNormalize(project), pr).Scan(&b.CommentID, &b.ReviewedHead, &b.ChangesReviewID)
	if errors.Is(err, sql.ErrNoRows) {
		return PRBotState{}, nil
	}
	return b, err
}

// SetPRBot remembers what the bot wrote, so that the next push updates the
// comment instead of adding a second and a review that asked for changes can be
// taken back.
func (s *Store) SetPRBot(project string, pr int64, b PRBotState) error {
	if s.writer != nil {
		return queueWrite(s, []any{project, pr, b.CommentID, b.ChangesReviewID, b.ReviewedHead}, func(d *Store, p []any) error {
			return d.SetPRBot(p[0].(string), p[1].(int64), PRBotState{CommentID: p[2].(int64), ChangesReviewID: p[3].(int64), ReviewedHead: p[4].(string)})
		})
	}
	_, err := s.db.Exec(`INSERT INTO pr_review_comments(project,pr,comment_id,review_head,changes_review_id) VALUES(?,?,?,?,?)
		ON CONFLICT(project,pr) DO UPDATE SET comment_id=excluded.comment_id, review_head=excluded.review_head, changes_review_id=excluded.changes_review_id`,
		scopeNormalize(project), pr, b.CommentID, b.ReviewedHead, b.ChangesReviewID)
	return err
}
