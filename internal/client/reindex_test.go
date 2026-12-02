package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/amplia/jira8/internal/config"
)

func TestReindexIssue(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/rest/api/2/reindex/issue" {
			http.NotFound(w, r)
			return
		}
		gotQuery = r.URL.RawQuery
		switch r.URL.Query().Get("issueId") {
		case "ABC-1":
			_, _ = w.Write([]byte(`{"currentProgress":100,"type":"FOREGROUND","startTime":"s","finishTime":"f","success":true}`))
		case "ABC-2":
			_, _ = w.Write([]byte(`{"success":false}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errorMessages":["Issue Does Not Exist"],"errors":{}}`))
		}
	}))
	defer srv.Close()
	c := New(&config.Config{URL: srv.URL, Token: "secret"})
	ctx := context.Background()

	r, err := c.ReindexIssue(ctx, "ABC-1")
	if err != nil || !r.Success || r.FinishTime != "f" {
		t.Fatalf("ABC-1: %+v, %v", r, err)
	}
	want := "indexChangeHistory=true&indexComments=true&indexWorklogs=true&issueId=ABC-1"
	if gotQuery != want {
		t.Errorf("query = %q, want %q", gotQuery, want)
	}

	if _, err := c.ReindexIssue(ctx, "ABC-2"); err == nil {
		t.Error("success=false must be an error")
	}

	_, err = c.ReindexIssue(ctx, "ABC-404")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound || errors.Is(err, ErrUnsupported) {
		t.Errorf("missing issue: got %v, want a plain 404", err)
	}

	// Without issueId Jira answers success and reindexes nothing.
	if _, err := c.ReindexIssue(ctx, ""); err == nil {
		t.Error("empty key must be refused")
	}
}

func TestReindexIssueUnsupported(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status) // bare: no Jira error body
		}))
		c := New(&config.Config{URL: srv.URL, Token: "secret"})
		_, err := c.ReindexIssue(context.Background(), "ABC-1")
		srv.Close()
		if !errors.Is(err, ErrUnsupported) {
			t.Errorf("HTTP %d: got %v, want ErrUnsupported", status, err)
		}
	}
}
