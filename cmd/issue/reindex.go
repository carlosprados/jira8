package issue

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/amplia/jira8/cmd/app"
	"github.com/amplia/jira8/internal/client"
	"github.com/spf13/cobra"
)

var reindexCmd = &cobra.Command{
	Use:   "reindex ISSUE-KEY...",
	Short: "Reindex issues so JQL, boards and search see their current data",
	Long: `Reindexes each issue (fields, comments, change history, worklogs) without
changing it: the update date and the history stay as they are. Use it after
the data changed behind Jira's back (a direct database fix), when the issue
view shows the new value but JQL, boards and 'issue list' still find the old
one. Needs Jira administrator rights; Jira does it synchronously.

Keys are done one by one. A missing issue does not stop the rest; missing
rights, a Jira without the endpoint or a network failure do, and the keys not
tried come out as skipped. The exit code is the first failure's.`,
	Example: "  jira8 issue reindex ABC-123\n  jira8 issue reindex ABC-123 ABC-124 -o json",
	Args:    cobra.MinimumNArgs(1),
	RunE:    runReindex,
}

type reindexOutcome struct {
	Key        string `json:"key"`
	Status     string `json:"status"` // reindexed, not_found, forbidden, unsupported, unreachable, error, skipped
	Error      string `json:"error,omitempty"`
	StartTime  string `json:"startTime,omitempty"`
	FinishTime string `json:"finishTime,omitempty"`
	URL        string `json:"url,omitempty"`
}

func runReindex(cmd *cobra.Command, args []string) error {
	a := app.Get()
	var firstErr error
	out := make([]reindexOutcome, 0, len(args))
	for _, key := range args {
		o := reindexOutcome{Key: key, URL: a.Client.BrowseURL(key)}
		if firstErr != nil && fatalReindex(firstErr) {
			o.Status = "skipped"
			out = append(out, o)
			continue
		}
		r, err := a.Client.ReindexIssue(context.Background(), key)
		if err != nil {
			o.Status, o.Error = reindexStatus(err), err.Error()
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", key, err)
			}
		} else {
			o.Status, o.StartTime, o.FinishTime = "reindexed", r.StartTime, r.FinishTime
		}
		out = append(out, o)
	}

	if a.Output == "json" {
		if err := app.OutputJSON(out); err != nil {
			return err
		}
	} else {
		for _, o := range out {
			if o.Error != "" {
				fmt.Printf("%-14s %-12s %s\n", o.Key, o.Status, o.Error)
			} else {
				fmt.Printf("%-14s %s\n", o.Key, o.Status)
			}
		}
	}
	return firstErr
}

// fatalReindex reports an error that would fail every other key too.
func fatalReindex(err error) bool {
	s := reindexStatus(err)
	return s == "forbidden" || s == "unsupported" || s == "unreachable"
}

func reindexStatus(err error) string {
	if errors.Is(err, client.ErrUnsupported) {
		return "unsupported"
	}
	if errors.Is(err, client.ErrUnreachable) {
		return "unreachable"
	}
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusNotFound:
			return "not_found"
		case http.StatusUnauthorized, http.StatusForbidden:
			return "forbidden"
		}
	}
	return "error"
}
