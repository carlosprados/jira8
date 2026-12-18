package issue

import (
	"encoding/json"
	"testing"
)

// TestLinkSendsTheFirstKeyAsInwardIssue: 'issue link ABC-1 ABC-2 --type
// Blocks' must store "ABC-1 blocks ABC-2", and POST /issueLink reads its body
// as "inwardIssue blocks outwardIssue" (see issueLink10001: GET returns the
// same shape). Sending ABC-1 as outwardIssue stored "ABC-2 blocks ABC-1".
func TestLinkSendsTheFirstKeyAsInwardIssue(t *testing.T) {
	body, err := json.Marshal(linkRequest("Blocks", "ABC-1", "ABC-2", ""))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":{"name":"Blocks"},"inwardIssue":{"key":"ABC-1"},"outwardIssue":{"key":"ABC-2"}}`
	if string(body) != want {
		t.Errorf("body:\n got %s\nwant %s", body, want)
	}

	req := linkRequest("Blocks", "ABC-1", "ABC-2", "until merged")
	if req.Comment == nil || req.Comment.Body != "until merged" {
		t.Errorf("comment = %+v, want body %q", req.Comment, "until merged")
	}
}
