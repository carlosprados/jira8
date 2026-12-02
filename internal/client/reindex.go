package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
)

// ErrUnsupported means the Jira instance lacks the endpoint the command needs.
var ErrUnsupported = errors.New("not supported by this Jira version")

// ReindexResult is Jira's answer to an issue reindex.
type ReindexResult struct {
	Success    bool   `json:"success"`
	StartTime  string `json:"startTime,omitempty"`
	FinishTime string `json:"finishTime,omitempty"`
}

// ReindexIssue reindexes one issue (fields, comments, change history and
// worklogs) without changing it: no update date, no history entry. Jira does
// it synchronously and needs Jira administrator rights. Without issueId Jira
// answers success and does nothing, so an empty key is refused here.
func (c *Client) ReindexIssue(ctx context.Context, key string) (*ReindexResult, error) {
	if key == "" {
		return nil, errors.New("empty issue key")
	}
	q := url.Values{
		"issueId":            {key},
		"indexComments":      {"true"},
		"indexChangeHistory": {"true"},
		"indexWorklogs":      {"true"},
	}
	data, err := c.do(ctx, http.MethodPost, "/reindex/issue?"+q.Encode(), nil)
	if err != nil {
		return nil, reindexError(err)
	}
	if c.dryRun {
		return &ReindexResult{Success: true}, nil
	}
	var r ReindexResult
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("parsing reindex answer: %w", err)
	}
	if !r.Success {
		return &r, errors.New("jira reported the reindex as failed")
	}
	return &r, nil
}

// reindexError tells a missing issue (404 with Jira's message) from a Jira
// without the endpoint (bare 404 or 405).
func reindexError(err error) error {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return err
	}
	switch apiErr.StatusCode {
	case http.StatusNotFound:
		if slices.Contains(apiErr.Messages, "Issue Does Not Exist") {
			return err
		}
		return fmt.Errorf("POST /reindex/issue: %w", ErrUnsupported)
	case http.StatusMethodNotAllowed:
		return fmt.Errorf("POST /reindex/issue: %w", ErrUnsupported)
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("reindexing needs Jira administrator rights: %w", err)
	}
	return err
}
