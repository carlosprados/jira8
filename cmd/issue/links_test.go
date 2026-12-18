package issue

import (
	"encoding/json"
	"testing"

	"github.com/amplia/jira8/internal/models"
)

// The fixtures below have the shape Jira 8.7.1 returned on a real instance
// (keys and texts replaced), and the meaning written in each one's comment is
// what the history of those issues said ("This issue blocks …"). The tests pin
// each command to that, not to each other: creating and reading once agreed
// with each other while both were reversed against Jira.

// ABC-1 blocks ABC-2, and ABC-3 blocks ABC-1, read from ABC-1: Jira leaves
// ABC-1 out of each entry and names the other issue by its place in the
// outward phrase.
const abc1IssueLinks = `[
  {"id": "10001", "self": "https://jira.example/rest/api/2/issueLink/10001",
   "type": {"id": "10000", "name": "Blocks", "inward": "is blocked by", "outward": "blocks", "self": "https://jira.example/rest/api/2/issueLinkType/10000"},
   "outwardIssue": {"id": "20002", "key": "ABC-2", "self": "https://jira.example/rest/api/2/issue/20002",
     "fields": {"summary": "second", "status": {"name": "Backlog", "id": "1"}}}},
  {"id": "10002", "self": "https://jira.example/rest/api/2/issueLink/10002",
   "type": {"id": "10000", "name": "Blocks", "inward": "is blocked by", "outward": "blocks", "self": "https://jira.example/rest/api/2/issueLinkType/10000"},
   "inwardIssue": {"id": "20003", "key": "ABC-3", "self": "https://jira.example/rest/api/2/issue/20003",
     "fields": {"summary": "third", "status": {"name": "Done", "id": "2"}}}}
]`

// The same ABC-1 blocks ABC-2, read from ABC-2.
const abc2IssueLinks = `[
  {"id": "10001", "self": "https://jira.example/rest/api/2/issueLink/10001",
   "type": {"id": "10000", "name": "Blocks", "inward": "is blocked by", "outward": "blocks", "self": "https://jira.example/rest/api/2/issueLinkType/10000"},
   "inwardIssue": {"id": "20001", "key": "ABC-1", "self": "https://jira.example/rest/api/2/issue/20001",
     "fields": {"summary": "first", "status": {"name": "Backlog", "id": "1"}}}}
]`

// GET /issueLink/10001 for ABC-1 blocks ABC-2: both sides set, the subject in
// inwardIssue.
const issueLink10001 = `{"id": "10001", "self": "https://jira.example/rest/api/2/issueLink/10001",
  "type": {"id": "10000", "name": "Blocks", "inward": "is blocked by", "outward": "blocks", "self": "https://jira.example/rest/api/2/issueLinkType/10000"},
  "inwardIssue": {"id": "20001", "key": "ABC-1", "self": "https://jira.example/rest/api/2/issue/20001",
    "fields": {"summary": "first", "status": {"name": "Backlog", "id": "1"}}},
  "outwardIssue": {"id": "20002", "key": "ABC-2", "self": "https://jira.example/rest/api/2/issue/20002",
    "fields": {"summary": "second", "status": {"name": "Backlog", "id": "1"}}}}`

func decode[T any](t *testing.T, doc string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return v
}

// TestIssueLinksReadWhatTheIssueDoesToTheOther: on ABC-1, "blocks ABC-2" and
// "is blocked by ABC-3"; on ABC-2, "is blocked by ABC-1". The text of
// 'issue view' renders these same rows.
func TestIssueLinksReadWhatTheIssueDoesToTheOther(t *testing.T) {
	cases := []struct {
		holder string
		doc    string
		want   []LinkRow
	}{
		{"ABC-1", abc1IssueLinks, []LinkRow{
			{ID: "10001", Type: "Blocks", Direction: "outward", Phrase: "blocks", Key: "ABC-2", Summary: "second", Status: "Backlog"},
			{ID: "10002", Type: "Blocks", Direction: "inward", Phrase: "is blocked by", Key: "ABC-3", Summary: "third", Status: "Done"},
		}},
		{"ABC-2", abc2IssueLinks, []LinkRow{
			{ID: "10001", Type: "Blocks", Direction: "inward", Phrase: "is blocked by", Key: "ABC-1", Summary: "first", Status: "Backlog"},
		}},
	}
	for _, tc := range cases {
		links := decode[[]models.IssueLink](t, tc.doc)
		if len(links) != len(tc.want) {
			t.Fatalf("%s: %d links, want %d", tc.holder, len(links), len(tc.want))
		}
		for i, l := range links {
			if got := linkRow(l); got != tc.want[i] {
				t.Errorf("%s link %s:\n got %+v\nwant %+v", tc.holder, l.ID, got, tc.want[i])
			}
		}
	}
}

// TestLinkDeleteNamesTheSubjectFirst: the link GET /issueLink/10001 returns
// is described as "ABC-1 blocks ABC-2", and -o json says outward ABC-1,
// inward ABC-2, as 'issue link ABC-1 ABC-2' would.
func TestLinkDeleteNamesTheSubjectFirst(t *testing.T) {
	link := decode[models.IssueLink](t, issueLink10001)
	outward, inward := linkEnds(&link)
	if outward != "ABC-1" || inward != "ABC-2" {
		t.Errorf("linkEnds = %s, %s; want ABC-1, ABC-2 (ABC-1 blocks ABC-2)", outward, inward)
	}
}
