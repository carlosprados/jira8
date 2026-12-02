package issue

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/amplia/jira8/internal/client"
)

type fakeMeta struct{}

func (fakeMeta) ProjectName(_ context.Context, key string) (string, error) {
	if key == "ABC" {
		return "Alpha", nil
	}
	return "", &client.APIError{StatusCode: 404}
}

func (fakeMeta) ProjectStatusCategories(context.Context, string) (map[string]map[string]string, error) {
	return map[string]map[string]string{"Task": {"Backlog": "new", "Done": "done"}}, nil
}

func (fakeMeta) Resolutions(context.Context) ([]string, error) { return []string{"Done", "Fixed"}, nil }

func (fakeMeta) PriorityNames(context.Context) ([]string, error) { return []string{"Major"}, nil }

func (fakeMeta) UserExists(_ context.Context, u string) (bool, error) { return u == "jdoe", nil }

func importDoc(t *testing.T, s string) map[string]any {
	t.Helper()
	doc, err := decodeImport([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestPrepareImportNormalises(t *testing.T) {
	doc := importDoc(t, `{"projects":[{"key":"ABC","issues":[{"summary":"s","issueType":"task","status":"done",
		"resolution":"fixed","priority":"major","reporter":"jdoe","created":"2019-03-15T10:00:00+01:00",
		"description":"**bold**","comments":[{"author":"jdoe","body":"*it*","created":"2019-03-15T11:00:00+01:00"}]}]}]}`)
	plan, err := prepareImport(context.Background(), fakeMeta{}, doc, true)
	if err != nil {
		t.Fatal(err)
	}
	p := doc["projects"].([]any)[0].(map[string]any)
	is := p["issues"].([]any)[0].(map[string]any)
	for field, want := range map[string]string{"issueType": "Task", "status": "Done", "resolution": "Fixed",
		"priority": "Major", "created": "2019-03-15T10:00:00.000+0100", "description": "*bold*"} {
		if is[field] != want {
			t.Errorf("%s = %v, want %q", field, is[field], want)
		}
	}
	if p["name"] != "Alpha" || plan.issues != 1 {
		t.Errorf("name %v, issues %d", p["name"], plan.issues)
	}
	if c := is["comments"].([]any)[0].(map[string]any); c["body"] != "_it_" {
		t.Errorf("comment body = %v", c["body"])
	}
}

func TestPrepareImportRefuses(t *testing.T) {
	doc := importDoc(t, `{"projects":[
		{"key":"NOPE","issues":[{"summary":"x","issueType":"Task"}]},
		{"key":"ABC","issues":[
			{"summary":"a","issueType":"Task","status":"Done"},
			{"summary":"b","issueType":"Task","status":"Backlog","resolution":"Done"},
			{"summary":"c","issueType":"Bug","reporter":"ghost"},
			{"summary":"d","issueType":"Task","created":"yesterday"}]}]}`)
	_, err := prepareImport(context.Background(), fakeMeta{}, doc, false)
	if err == nil {
		t.Fatal("expected problems")
	}
	for _, want := range []string{"project NOPE does not exist", "is done: give a resolution",
		"is not done but has a resolution", `issueType "Bug"`, `user "ghost"`, "created: invalid date"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}
	if _, err := prepareImport(context.Background(), fakeMeta{}, importDoc(t, `{"users":[],"projects":[]}`), false); err == nil {
		t.Error(`"users" must be refused`)
	}
}

func TestSplitImport(t *testing.T) {
	doc := importDoc(t, `{"projects":[{"key":"ABC","versions":[],"issues":[{"summary":"1"},{"summary":"2"},{"summary":"3"}]},
		{"key":"XYZ","issues":[{"summary":"4"}]}]}`)
	batches, err := splitImport(doc, 2, maxImportBytes)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range batches {
		var parts []string
		for _, pv := range b["projects"].([]any) {
			p := pv.(map[string]any)
			for _, iv := range p["issues"].([]any) {
				parts = append(parts, p["key"].(string)+":"+iv.(map[string]any)["summary"].(string))
			}
		}
		got = append(got, strings.Join(parts, ","))
	}
	if want := "ABC:1,ABC:2|ABC:3,XYZ:4"; strings.Join(got, "|") != want {
		t.Errorf("batches = %v, want %s", got, want)
	}
	if one, _ := splitImport(doc, 10, maxImportBytes); len(one) != 1 {
		t.Errorf("small file must stay whole")
	}
	doc["links"] = []any{map[string]any{"name": "Blocks"}}
	if _, err := splitImport(doc, 2, maxImportBytes); err == nil || !strings.Contains(err.Error(), "--batch 4") {
		t.Errorf("links must refuse splitting: %v", err)
	}
}

func TestSplitImportBySize(t *testing.T) {
	big := strings.Repeat("x", 400)
	doc := importDoc(t, `{"projects":[{"key":"ABC","issues":[`+
		`{"summary":"1","description":"`+big+`"},{"summary":"2","description":"`+big+`"},`+
		`{"summary":"3","description":"`+big+`"}]}]}`)
	batches, err := splitImport(doc, 500, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(batches) != 2 {
		t.Fatalf("got %d batches, want 2 (two issues fit in 1000 bytes, three do not)", len(batches))
	}
	for i, b := range batches {
		if data, _ := json.Marshal(b); len(data) > 1000 {
			t.Errorf("batch %d is %d bytes, over 1000", i+1, len(data))
		}
	}
	if _, err := splitImport(doc, 500, 300); err == nil || !strings.Contains(err.Error(), "alone is") {
		t.Errorf("an issue bigger than a request must be refused: %v", err)
	}
	doc["links"] = []any{map[string]any{"name": "Blocks"}}
	if _, err := splitImport(doc, 500, 1000); err == nil || !strings.Contains(err.Error(), "split it by hand") {
		t.Errorf("links over the size must be refused: %v", err)
	}
}
