package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/amplia/jira8/internal/config"
)

// TestDeleteIssueSendsDeleteSubtasks checks that the delete goes to the issue
// with deleteSubtasks stated both ways, so Jira never decides it for us.
func TestDeleteIssueSendsDeleteSubtasks(t *testing.T) {
	for _, subtasks := range []bool{false, true} {
		var method, path, query string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			method, path, query = r.Method, r.URL.Path, r.URL.RawQuery
			w.WriteHeader(http.StatusNoContent)
		}))
		c := New(&config.Config{URL: srv.URL, Token: "t"})
		if err := c.DeleteIssue(context.Background(), "ABC-1", subtasks); err != nil {
			t.Fatalf("subtasks=%v: %v", subtasks, err)
		}
		srv.Close()

		want := "deleteSubtasks=false"
		if subtasks {
			want = "deleteSubtasks=true"
		}
		if method != http.MethodDelete || path != "/rest/api/2/issue/ABC-1" || query != want {
			t.Errorf("subtasks=%v: sent %s %s?%s, want DELETE /rest/api/2/issue/ABC-1?%s",
				subtasks, method, path, query, want)
		}
	}
}

// TestDeleteIssueWithSubtasksRefused checks that Jira's refusal of a parent
// with sub-tasks reaches the caller as an APIError with its status.
func TestDeleteIssueWithSubtasksRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorMessages":["The issue has subtasks"],"errors":{}}`))
	}))
	defer srv.Close()

	err := New(&config.Config{URL: srv.URL, Token: "t"}).DeleteIssue(context.Background(), "ABC-1", false)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("err = %v, want APIError 400", err)
	}
}
