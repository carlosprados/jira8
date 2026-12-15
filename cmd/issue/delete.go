package issue

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/amplia/jira8/cmd/app"
	"github.com/amplia/jira8/internal/client"
	"github.com/spf13/cobra"
)

var deleteCmd = &cobra.Command{
	Use:   "delete ISSUE-KEY...",
	Short: "Delete issues for good (with --subtasks, their sub-tasks too)",
	Long: `Deletes each issue for good: it cannot be recovered. Jira refuses an issue
that has sub-tasks unless --subtasks is given. Needs the Delete Issues
permission. Jira sends its "Issue Deleted" notification as the project's
notification scheme says: the REST API has no switch to silence it.

Asks for confirmation once, naming every key; --yes skips it. Keys are done
one by one, repeated keys once. A missing issue or one Jira refuses does not
stop the rest. Missing the permission (403) skips the other keys of that
project; failed authentication or no network skip every key left. Keys not
tried come out as skipped. The exit code is the first failure's. With
--subtasks, do not list the sub-tasks too: they are gone with their parent and
would come out as not_found.`,
	Example: "  jira8 issue delete ABC-123\n  jira8 issue delete ABC-123 ABC-124 --subtasks --yes -o json\n  jira8 issue delete ABC-123 --dry-run",
	Args:    cobra.MinimumNArgs(1),
	RunE:    runDelete,
}

func init() {
	deleteCmd.Flags().Bool("subtasks", false, "Also delete the issues' sub-tasks (Jira refuses an issue with sub-tasks otherwise)")
	deleteCmd.Flags().Bool("yes", false, "Skip confirmation prompt")
}

// deleteOutcome is one key's result; status is deleted, not_found, forbidden,
// rejected (Jira answered 400/409, e.g. sub-tasks without --subtasks),
// unreachable, error or skipped.
type deleteOutcome struct {
	Key    string `json:"key"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

func runDelete(cmd *cobra.Command, args []string) error {
	a := app.Get()
	subtasks, _ := cmd.Flags().GetBool("subtasks")
	yes, _ := cmd.Flags().GetBool("yes")

	keys := uniqueKeys(args)
	what := "issue " + keys[0]
	if len(keys) > 1 {
		what = fmt.Sprintf("%d issues (%s)", len(keys), strings.Join(keys, ", "))
	}
	if subtasks {
		what += " and their sub-tasks"
	}
	if ok, err := app.Confirm(fmt.Sprintf("Delete %s? It cannot be undone.", what), yes); !ok {
		return err
	}

	var firstErr error
	stopAll := false
	blocked := map[string]bool{} // projects where Jira refused the permission
	out := make([]deleteOutcome, 0, len(keys))
	for _, key := range keys {
		o := deleteOutcome{Key: key}
		if stopAll || blocked[projectOf(key)] {
			o.Status = "skipped"
			out = append(out, o)
			continue
		}
		if err := a.Client.DeleteIssue(context.Background(), key, subtasks); err != nil {
			o.Status, o.Error = deleteStatus(err), err.Error()
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", key, err)
			}
			switch deleteScope(err) {
			case scopeAll:
				stopAll = true
			case scopeProject:
				blocked[projectOf(key)] = true
			}
		} else {
			o.Status = "deleted"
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

// What a failure stops: nothing else, the keys of the same project (403: the
// Delete Issues permission is per project) or every other key (401, no network).
const (
	scopeKey = iota
	scopeProject
	scopeAll
)

func deleteScope(err error) int {
	if errors.Is(err, client.ErrUnreachable) {
		return scopeAll
	}
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusUnauthorized:
			return scopeAll
		case http.StatusForbidden:
			return scopeProject
		}
	}
	return scopeKey
}

// projectOf returns the project key of an issue key (ABC-123 → ABC).
func projectOf(key string) string {
	if i := strings.LastIndex(key, "-"); i > 0 {
		return strings.ToUpper(key[:i])
	}
	return strings.ToUpper(key)
}

// uniqueKeys drops repeated keys (case-insensitive), keeping the first spelling
// and the order: deleting a key twice would report the second as not_found.
func uniqueKeys(keys []string) []string {
	seen := make(map[string]bool, len(keys))
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if u := strings.ToUpper(k); !seen[u] {
			seen[u] = true
			out = append(out, k)
		}
	}
	return out
}

func deleteStatus(err error) string {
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
		case http.StatusBadRequest, http.StatusConflict:
			return "rejected"
		}
	}
	return "error"
}
