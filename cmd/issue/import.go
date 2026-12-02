package issue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/amplia/jira8/cmd/app"
	"github.com/amplia/jira8/internal/client"
	"github.com/amplia/jira8/internal/markup"
	"github.com/spf13/cobra"
)

var importCmd = &cobra.Command{
	Use:   "import FILE|-",
	Short: "Create issues with their original dates (Jira's JSON importer)",
	Long: `Creates issues from a file in the format of Jira's JSON importer, keeping
what a normal create cannot set: creation, update and resolution dates,
reporter, status and resolution without walking the workflow, and comments
and worklogs with their own author and date. For bringing issues over from
other systems. It only creates issues; it never changes existing ones.

Before sending, jira8 checks that every project, issue type, status,
resolution, priority and user exists, so the importer does not create
projects or (inactive) users on its own; names match case-insensitively. A
status in the done category needs a resolution, and only such a status may
have one. Dates take YYYY-MM-DD (09:00), YYYY-MM-DDTHH:MM (local) or RFC 3339.
Then it waits for the import job and prints the keys created.

Needs Jira administrator rights.`,
	Example: "  jira8 issue import issues.json --markdown\n  jira8 issue import issues.json --dry-run\n  cat issues.json | jira8 issue import - -o json",
	Args:    cobra.ExactArgs(1),
	RunE:    runImport,
}

func init() {
	importCmd.Flags().Bool("markdown", false, "Description, environment and comment bodies are Markdown: convert them to Wiki Markup")
	importCmd.Flags().Int("batch", 500, "Most issues per import job (jobs also stay under 3 MB); a file with links goes in one job")
	importCmd.Flags().Duration("timeout", 30*time.Minute, "How long to wait for each import job")
}

type importedIssue struct {
	Key     string `json:"key"`
	Summary string `json:"summary"`
	URL     string `json:"url"`
}

type importResult struct {
	Jobs     []string        `json:"jobs"`
	Issues   int             `json:"issues"`
	Created  []importedIssue `json:"created"`
	Warnings []string        `json:"warnings"`
	Failures []string        `json:"failures"`
}

func runImport(cmd *cobra.Command, args []string) error {
	a := app.Get()
	ctx := context.Background()
	md, _ := cmd.Flags().GetBool("markdown")
	batch, _ := cmd.Flags().GetInt("batch")
	timeout, _ := cmd.Flags().GetDuration("timeout")
	if batch < 1 {
		return errors.New("--batch must be at least 1")
	}

	raw, err := readImportFile(args[0])
	if err != nil {
		return err
	}
	doc, err := decodeImport(raw)
	if err != nil {
		return err
	}
	plan, err := prepareImport(ctx, a.Client, doc, md)
	if err != nil {
		return err
	}
	batches, err := splitImport(doc, batch, maxImportBytes)
	if err != nil {
		return err
	}

	res := importResult{Jobs: []string{}, Issues: plan.issues, Created: []importedIssue{}, Warnings: []string{}, Failures: []string{}}
	var runErr error
	for i, b := range batches {
		if err := importBatch(ctx, a.Client, b, plan.summaries, timeout, &res); err != nil {
			runErr = fmt.Errorf("batch %d of %d: %w; %d issue(s) were created before it (listed above). Retrying the whole file is safe if every issue has an externalId: the importer skips those already imported; otherwise take the created ones out first", i+1, len(batches), err, len(res.Created))
			break
		}
	}
	if a.Client.DryRun() {
		return runErr // Execute prints the planned requests
	}
	if plan.worklogs > 0 && len(res.Created) > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf(
			"%d issue(s) have worklogs: Jira's importer sets their update date to the import time, whatever \"updated\" says", plan.worklogs))
	}

	if a.Output == "json" {
		if err := app.OutputJSON(res); err != nil {
			return err
		}
	} else {
		fmt.Printf("Imported %d of %d issues (%d job(s))\n", len(res.Created), res.Issues, len(res.Jobs))
		for _, i := range res.Created {
			fmt.Printf("  %-14s %s\n", i.Key, i.Summary)
		}
		for _, w := range res.Warnings {
			fmt.Printf("  warning: %s\n", w)
		}
		for _, f := range res.Failures {
			fmt.Printf("  failure: %s\n", f)
		}
	}
	return runErr
}

// importBatch runs one import job and adds its outcome to res.
func importBatch(ctx context.Context, c *client.Client, doc map[string]any, summaries map[string]bool, timeout time.Duration, res *importResult) error {
	// The importer does not report keys: remember where each project ended.
	last := map[string]string{}
	projects := importProjects(doc)
	for _, p := range projects {
		var err error
		if last[p], err = lastKey(ctx, c, p); err != nil {
			return err
		}
	}
	body, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	id, err := c.StartJSONImport(ctx, body)
	if err != nil || id == "" { // id == "": dry run
		return err
	}
	res.Jobs = append(res.Jobs, id)
	job, err := waitImport(ctx, c, id, timeout)
	if err != nil {
		return fmt.Errorf("import job %s: %w", id, err)
	}
	res.Warnings = append(res.Warnings, rawStrings(job.Warnings)...)
	failures := rawStrings(job.Failures)
	res.Failures = append(res.Failures, failures...)
	for _, p := range projects {
		found, err := createdSince(ctx, c, p, last[p], summaries)
		if err != nil {
			return err
		}
		res.Created = append(res.Created, found...)
	}
	if len(failures) > 0 || job.Aborted {
		return &client.APIError{StatusCode: 422, Messages: []string{
			fmt.Sprintf("import job %s reported %d failure(s); see Jira's import log", id, len(failures))}}
	}
	return nil
}

func importProjects(doc map[string]any) []string {
	var keys []string
	projects, _ := doc["projects"].([]any)
	for _, pv := range projects {
		if p, ok := pv.(map[string]any); ok {
			keys = append(keys, str(p["key"]))
		}
	}
	return keys
}

// maxImportBytes caps the body of one import request. Proxies in front of
// Jira cut bigger requests without an HTTP answer (one measured at ~3.3 MB),
// which would look like Jira being unreachable.
const maxImportBytes = 3_000_000

// splitImport cuts doc into documents of at most n issues and maxBytes of
// JSON, keeping file order. Links refer to issues of the same job, so a file
// with links is never cut.
func splitImport(doc map[string]any, n, maxBytes int) ([]map[string]any, error) {
	whole, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	projects, _ := doc["projects"].([]any)
	total := 0
	for _, pv := range projects {
		p, _ := pv.(map[string]any)
		is, _ := p["issues"].([]any)
		total += len(is)
	}
	if total <= n && len(whole) <= maxBytes {
		return []map[string]any{doc}, nil
	}
	if links, _ := doc["links"].([]any); len(links) > 0 {
		if total > n {
			return nil, fmt.Errorf("the file has links, which need all %d issues in one job: pass --batch %d or more", total, total)
		}
		return nil, fmt.Errorf("the file has links, which need one job, but it is %d bytes and one request takes at most %d: split it by hand, keeping linked issues together", len(whole), maxBytes)
	}

	// Room for the top-level and project fields that every batch repeats.
	shell := map[string]any{}
	for k, v := range doc {
		if k != "projects" {
			shell[k] = v
		}
	}
	shellBytes, _ := json.Marshal(shell)
	overhead := len(shellBytes) + 64

	var out []map[string]any
	var cur, curProj map[string]any
	count, size := 0, 0
	for _, pv := range projects {
		p, _ := pv.(map[string]any)
		issues, _ := p["issues"].([]any)
		projShell := map[string]any{}
		for k, v := range p {
			if k != "issues" {
				projShell[k] = v
			}
		}
		projBytes, _ := json.Marshal(projShell)
		curProj = nil
		for ii, iv := range issues {
			ib, err := json.Marshal(iv)
			if err != nil {
				return nil, err
			}
			need := len(ib) + 1
			if curProj == nil {
				need += len(projBytes) + 16
			}
			if overhead+len(projBytes)+16+len(ib) > maxBytes {
				return nil, fmt.Errorf("%s issue %d (%q) alone is %d bytes, over the %d a request can take: shorten it (comments, description)",
					str(p["key"]), ii+1, str(iv.(map[string]any)["summary"]), len(ib), maxBytes)
			}
			if cur == nil || count == n || overhead+size+need > maxBytes {
				cur = map[string]any{}
				for k, v := range shell {
					cur[k] = v
				}
				cur["projects"] = []any{}
				out = append(out, cur)
				curProj, count, size = nil, 0, 0
				need = len(ib) + 1 + len(projBytes) + 16
			}
			if curProj == nil {
				curProj = map[string]any{}
				for k, v := range projShell {
					curProj[k] = v
				}
				curProj["issues"] = []any{}
				cur["projects"] = append(cur["projects"].([]any), curProj)
			}
			curProj["issues"] = append(curProj["issues"].([]any), iv)
			count++
			size += need
		}
	}
	return out, nil
}

func readImportFile(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(path)
}

func decodeImport(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // pass numbers through untouched
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("reading the import file: %w", err)
	}
	return doc, nil
}

type importPlan struct {
	projects  []string
	issues    int
	worklogs  int // issues with worklogs
	summaries map[string]bool
}

// importMeta is what prepareImport checks names against; behind an interface
// so tests can run without Jira.
type importMeta interface {
	ProjectName(ctx context.Context, key string) (string, error)
	ProjectStatusCategories(ctx context.Context, projectKey string) (map[string]map[string]string, error)
	Resolutions(ctx context.Context) ([]string, error)
	PriorityNames(ctx context.Context) ([]string, error)
	UserExists(ctx context.Context, username string) (bool, error)
}

// prepareImport validates doc against Jira and normalises it in place: exact
// names, Jira timestamps, Wiki Markup. Every problem is reported at once.
func prepareImport(ctx context.Context, meta importMeta, doc map[string]any, md bool) (*importPlan, error) {
	if _, ok := doc["users"]; ok {
		return nil, errors.New(`"users" is not supported: issues must use existing usernames ('jira8 user search' finds them)`)
	}
	projects, _ := doc["projects"].([]any)
	if len(projects) == 0 {
		return nil, errors.New(`the file has no "projects": see 'jira8 issue import --help'`)
	}
	plan := &importPlan{summaries: map[string]bool{}}
	var problems []string
	users := map[string]bool{}
	var resolutions, priorities []string

	for pi, pv := range projects {
		p, _ := pv.(map[string]any)
		key, _ := p["key"].(string)
		if key == "" {
			problems = append(problems, fmt.Sprintf("project %d: no key", pi+1))
			continue
		}
		name, err := meta.ProjectName(ctx, key)
		if err != nil {
			var apiErr *client.APIError
			if errors.As(err, &apiErr) && apiErr.StatusCode == 404 {
				problems = append(problems, fmt.Sprintf("project %s does not exist (jira8 never lets the importer create one)", key))
				continue
			}
			return nil, err
		}
		p["name"] = name // the importer matches the project by key and name
		cats, err := meta.ProjectStatusCategories(ctx, key)
		if err != nil {
			return nil, err
		}
		plan.projects = append(plan.projects, key)

		issues, _ := p["issues"].([]any)
		for ii, iv := range issues {
			is, _ := iv.(map[string]any)
			if is == nil {
				problems = append(problems, fmt.Sprintf("%s issue %d: not an object", key, ii+1))
				continue
			}
			plan.issues++
			summary, _ := is["summary"].(string)
			where := fmt.Sprintf("%s issue %d (%q)", key, ii+1, summary)
			bad := func(format string, a ...any) { problems = append(problems, where+": "+fmt.Sprintf(format, a...)) }
			if summary == "" {
				bad("no summary")
			}
			plan.summaries[summary] = true

			typeNames := mapKeys(cats)
			itype, ok := matchName(typeNames, str(is["issueType"]))
			if !ok {
				bad("issueType %q is not in %s: %s", str(is["issueType"]), key, strings.Join(typeNames, ", "))
			} else {
				is["issueType"] = itype
			}

			category := ""
			if s := str(is["status"]); s != "" && ok {
				names := mapKeys(cats[itype])
				if st, found := matchName(names, s); found {
					is["status"], category = st, cats[itype][st]
				} else {
					bad("status %q is not a %s status: %s", s, itype, strings.Join(names, ", "))
				}
			}

			resolution := str(is["resolution"])
			if resolution != "" {
				if resolutions == nil {
					if resolutions, err = meta.Resolutions(ctx); err != nil {
						return nil, err
					}
				}
				if r, found := matchName(resolutions, resolution); found {
					is["resolution"] = r
				} else {
					bad("resolution %q does not exist: %s", resolution, strings.Join(resolutions, ", "))
				}
			}
			switch {
			case category == "done" && resolution == "":
				bad("status %q is done: give a resolution, or JQL and boards treat the issue as open", is["status"])
			case category != "" && category != "done" && resolution != "":
				bad("status %q is not done but has a resolution: the issue would look resolved", is["status"])
			case resolution == "" && str(is["resolutionDate"]) != "":
				bad("resolutionDate without resolution")
			}

			if pr := str(is["priority"]); pr != "" {
				if priorities == nil {
					if priorities, err = meta.PriorityNames(ctx); err != nil {
						return nil, err
					}
				}
				if v, found := matchName(priorities, pr); found {
					is["priority"] = v
				} else {
					bad("priority %q does not exist: %s", pr, strings.Join(priorities, ", "))
				}
			}

			for _, f := range []string{"created", "updated", "resolutionDate"} {
				normDate(is, f, func(err error) { bad("%s: %v", f, err) })
			}
			for _, f := range []string{"reporter", "assignee"} {
				addUser(users, is[f])
			}
			if ws, ok := is["watchers"].([]any); ok {
				for _, w := range ws {
					addUser(users, w)
				}
			}
			for _, list := range []struct{ field, date, text string }{
				{"comments", "created", "body"}, {"worklogs", "startDate", "comment"}, {"history", "created", ""},
			} {
				items, _ := is[list.field].([]any)
				for ci, cv := range items {
					c, _ := cv.(map[string]any)
					if c == nil {
						continue
					}
					addUser(users, c["author"])
					normDate(c, list.date, func(err error) { bad("%s %d %s: %v", list.field, ci+1, list.date, err) })
					if md && list.field == "comments" {
						if b, ok := c[list.text].(string); ok {
							c[list.text] = markup.MarkdownToWiki(b)
						}
					}
				}
			}
			if ws, _ := is["worklogs"].([]any); len(ws) > 0 {
				plan.worklogs++
			}
			// Without "updated" the importer stamps an issue with worklogs as
			// updated now: default it to the latest date the issue carries.
			if str(is["updated"]) == "" {
				if latest := latestDate(is); latest != "" {
					is["updated"] = latest
				}
			}
			if md {
				for _, f := range []string{"description", "environment"} {
					if s, ok := is[f].(string); ok {
						is[f] = markup.MarkdownToWiki(s)
					}
				}
			}
		}
	}

	for _, u := range mapKeys(users) {
		ok, err := meta.UserExists(ctx, u)
		if err != nil {
			return nil, err
		}
		if !ok {
			problems = append(problems, fmt.Sprintf("user %q does not exist (the importer would create it, inactive): 'jira8 user search' finds the username", u))
		}
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("the import file has %d problem(s), nothing was sent:\n  %s", len(problems), strings.Join(problems, "\n  "))
	}
	if plan.issues == 0 {
		return nil, errors.New("the file has no issues")
	}
	return plan, nil
}

func waitImport(ctx context.Context, c *client.Client, id string, timeout time.Duration) (*client.ImportJob, error) {
	deadline := time.Now().Add(timeout)
	for {
		job, err := c.ImportJob(ctx, id)
		if err != nil {
			return nil, err
		}
		if !job.Running {
			return job, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("still running after %s: it goes on in Jira; check its keys later", timeout)
		}
		time.Sleep(2 * time.Second)
	}
}

func lastKey(ctx context.Context, c *client.Client, project string) (string, error) {
	r, err := c.SearchIssues(ctx, fmt.Sprintf("project = %q ORDER BY key DESC", project), 0, 1)
	if err != nil {
		return "", err
	}
	if len(r.Issues) == 0 {
		return "", nil
	}
	return r.Issues[0].Key, nil
}

// createdSince lists the issues created in project after the key last, keeping
// only summaries from the file (someone else may have created one meanwhile).
func createdSince(ctx context.Context, c *client.Client, project, last string, summaries map[string]bool) ([]importedIssue, error) {
	jql := fmt.Sprintf("project = %q", project)
	if last != "" {
		jql += fmt.Sprintf(" AND key > %q", last)
	}
	issues, _, err := c.SearchAllIssues(ctx, jql+" ORDER BY key ASC", 0)
	if err != nil {
		return nil, err
	}
	var out []importedIssue
	for _, i := range issues {
		if summaries[i.Fields.Summary] {
			out = append(out, importedIssue{Key: i.Key, Summary: i.Fields.Summary, URL: i.URL})
		}
	}
	return out, nil
}

func normDate(m map[string]any, field string, fail func(error)) {
	s, ok := m[field].(string)
	if !ok || s == "" {
		return
	}
	t, err := app.JiraTime(s)
	if err != nil {
		fail(err)
		return
	}
	m[field] = t
}

// latestDate returns the latest of an issue's (already normalised) dates.
func latestDate(is map[string]any) string {
	var best time.Time
	var bestS string
	consider := func(v any) {
		s, _ := v.(string)
		if t, err := time.Parse("2006-01-02T15:04:05.000-0700", s); err == nil && t.After(best) {
			best, bestS = t, s
		}
	}
	consider(is["created"])
	consider(is["resolutionDate"])
	for field, date := range map[string]string{"comments": "created", "worklogs": "startDate", "history": "created"} {
		items, _ := is[field].([]any)
		for _, v := range items {
			if m, ok := v.(map[string]any); ok {
				consider(m[date])
			}
		}
	}
	return bestS
}

func addUser(users map[string]bool, v any) {
	if s, ok := v.(string); ok && s != "" {
		users[s] = true
	}
}

func matchName(names []string, v string) (string, bool) {
	for _, n := range names {
		if strings.EqualFold(n, v) {
			return n, true
		}
	}
	return "", false
}

func mapKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func rawStrings(rs []json.RawMessage) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		var s string
		if json.Unmarshal(r, &s) == nil {
			out = append(out, s)
		} else {
			out = append(out, string(r))
		}
	}
	return out
}
