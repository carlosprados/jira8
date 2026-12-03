package issue

import (
	"errors"
	"fmt"
	"testing"

	"github.com/amplia/jira8/internal/client"
)

// TestDeleteStatus checks how each failure is reported, and that only the
// ones that would fail every other key stop the run.
func TestDeleteStatus(t *testing.T) {
	cases := []struct {
		err   error
		want  string
		fatal bool
	}{
		{&client.APIError{StatusCode: 404}, "not_found", false},
		{&client.APIError{StatusCode: 400, Messages: []string{"The issue has subtasks"}}, "rejected", false},
		{&client.APIError{StatusCode: 409}, "rejected", false},
		{&client.APIError{StatusCode: 403}, "forbidden", true},
		{&client.APIError{StatusCode: 401}, "forbidden", true},
		{fmt.Errorf("ABC-1: %w", client.ErrUnreachable), "unreachable", true},
		{&client.APIError{StatusCode: 500}, "error", false},
		{errors.New("boom"), "error", false},
	}
	for _, tc := range cases {
		if got := deleteStatus(tc.err); got != tc.want {
			t.Errorf("deleteStatus(%v) = %q, want %q", tc.err, got, tc.want)
		}
		if got := fatalDelete(tc.err); got != tc.fatal {
			t.Errorf("fatalDelete(%v) = %v, want %v", tc.err, got, tc.fatal)
		}
	}
}
