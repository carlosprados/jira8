package issue

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/amplia/jira8/internal/client"
)

// TestDeleteStatus checks how each failure is reported and what it stops:
// a 403 only the keys of its project, a 401 or no network every other key.
func TestDeleteStatus(t *testing.T) {
	cases := []struct {
		err   error
		want  string
		scope int
	}{
		{&client.APIError{StatusCode: 404}, "not_found", scopeKey},
		{&client.APIError{StatusCode: 400, Messages: []string{"The issue has subtasks"}}, "rejected", scopeKey},
		{&client.APIError{StatusCode: 409}, "rejected", scopeKey},
		{&client.APIError{StatusCode: 403}, "forbidden", scopeProject},
		{&client.APIError{StatusCode: 401}, "forbidden", scopeAll},
		{fmt.Errorf("ABC-1: %w", client.ErrUnreachable), "unreachable", scopeAll},
		{&client.APIError{StatusCode: 500}, "error", scopeKey},
		{errors.New("boom"), "error", scopeKey},
	}
	for _, tc := range cases {
		if got := deleteStatus(tc.err); got != tc.want {
			t.Errorf("deleteStatus(%v) = %q, want %q", tc.err, got, tc.want)
		}
		if got := deleteScope(tc.err); got != tc.scope {
			t.Errorf("deleteScope(%v) = %v, want %v", tc.err, got, tc.scope)
		}
	}
}

func TestUniqueKeysAndProject(t *testing.T) {
	got := uniqueKeys([]string{"ABC-1", "abc-1", "XY-2", "ABC-1", "ABC-3"})
	if want := []string{"ABC-1", "XY-2", "ABC-3"}; !slices.Equal(got, want) {
		t.Errorf("uniqueKeys = %v, want %v", got, want)
	}
	for key, want := range map[string]string{"ABC-12": "ABC", "my_proj-3": "MY_PROJ", "A2B-1": "A2B"} {
		if got := projectOf(key); got != want {
			t.Errorf("projectOf(%q) = %q, want %q", key, got, want)
		}
	}
}
