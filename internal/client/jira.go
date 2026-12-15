package client

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/amplia/jira8/internal/config"
	"github.com/amplia/jira8/internal/models"
)

const (
	maxRetries  = 3
	pageSize    = 50
	apiBasePath = "/rest/api/2"
	// agileBasePath is the Jira Software (Greenhopper) REST API. Boards, columns
	// and issue ranking live here, not under /rest/api/2. The legacy
	// /rest/greenhopper/1.0 endpoints are gone in Jira Server 8.
	agileBasePath = "/rest/agile/1.0"

	// Jira Server 8 schema identifiers for Greenhopper (Agile) custom fields.
	// These are stable across instances; the numeric customfield_XXXXX IDs are NOT,
	// which is why we resolve them dynamically via GET /field.
	SchemaEpicName = "com.pyxis.greenhopper.jira:gh-epic-label"
	SchemaEpicLink = "com.pyxis.greenhopper.jira:gh-epic-link"
	// SchemaRank identifies the LexoRank field that drives the vertical order of
	// board columns. Do not confuse it with "gh-global-rank", the obsolete
	// pre-LexoRank field that some instances still expose.
	SchemaRank = "com.pyxis.greenhopper.jira:gh-lexo-rank"
)

// APIError represents a Jira API error with status code and messages.
type APIError struct {
	StatusCode int
	Messages   []string
	Errors     map[string]string
}

func (e *APIError) Error() string {
	var parts []string
	parts = append(parts, e.Messages...)
	for field, msg := range e.Errors {
		parts = append(parts, fmt.Sprintf("%s: %s", field, msg))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("Jira API error (HTTP %d)", e.StatusCode)
	}
	return fmt.Sprintf("Jira API error (HTTP %d): %s", e.StatusCode, strings.Join(parts, "; "))
}

// parseAPIError builds an APIError from a Jira error response body. A body that
// is not the expected JiraError shape leaves Messages/Errors empty, so the
// error still carries the HTTP status code.
func parseAPIError(statusCode int, respBody []byte) *APIError {
	apiErr := &APIError{StatusCode: statusCode}
	var jiraErr models.JiraError
	if json.Unmarshal(respBody, &jiraErr) == nil {
		apiErr.Messages = jiraErr.ErrorMessages
		apiErr.Errors = jiraErr.Errors
	}
	return apiErr
}

// ErrUnreachable wraps the errors of requests that never got an answer from
// Jira (network, DNS, VPN, timeout).
var ErrUnreachable = errors.New("cannot reach Jira")

// Client is the Jira REST API client.
type Client struct {
	baseURL    string
	authHeader string
	httpClient *http.Client
	// uploadClient is used for multipart attachment uploads. It has no
	// total-request timeout so large files on slow links are not aborted
	// after the global 15s; callers must supply a context to bound the call.
	uploadClient *http.Client

	dryRun  bool
	planned []PlannedRequest
}

// New creates a new Jira API client from config.
// Supports Bearer token auth and Basic auth (user:password).
func New(cfg *config.Config) *Client {
	auth := "Bearer " + cfg.Token
	if cfg.Token == "" && cfg.User != "" {
		auth = "Basic " + base64.StdEncoding.EncodeToString([]byte(cfg.User+":"+cfg.Password))
	}
	return &Client{
		baseURL:    strings.TrimRight(cfg.URL, "/"),
		authHeader: auth,
		httpClient: &http.Client{
			Timeout: 15 * time.Second,
		},
		uploadClient: &http.Client{},
	}
}

// do executes an HTTP request against the Jira REST API v2 (/rest/api/2).
func (c *Client) do(ctx context.Context, method, path string, body any) ([]byte, error) {
	return c.doAt(ctx, method, apiBasePath+path, body)
}

// doAgile executes an HTTP request against the Jira Software Agile API
// (/rest/agile/1.0), used for boards and issue ranking.
func (c *Client) doAgile(ctx context.Context, method, path string, body any) ([]byte, error) {
	return c.doAt(ctx, method, agileBasePath+path, body)
}

// doAt executes an HTTP request against an absolute API path (base included)
// with auth, retries, and error handling.
func (c *Client) doAt(ctx context.Context, method, apiPath string, body any) ([]byte, error) {
	if c.dryRun && method != http.MethodGet {
		return c.plan(method, apiPath, body, nil), nil
	}
	var bodyBytes []byte
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshaling request body: %w", err)
		}
		bodyBytes = data
	}

	fullURL := c.baseURL + apiPath

	for attempt := range maxRetries {
		// Recreate the reader on every attempt; a retried request needs a fresh
		// reader because the previous attempt consumed the previous one.
		var bodyReader io.Reader
		if bodyBytes != nil {
			bodyReader = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
		if err != nil {
			return nil, fmt.Errorf("creating request: %w", err)
		}
		req.Header.Set("Authorization", c.authHeader)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%w (check the network or VPN): %w", ErrUnreachable, err)
		}

		respBody, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("reading response body: %w", err)
		}

		if resp.StatusCode == http.StatusTooManyRequests && attempt < maxRetries-1 {
			wait := 5 * time.Second
			if ra := resp.Header.Get("Retry-After"); ra != "" {
				if secs, err := strconv.Atoi(ra); err == nil && secs > 0 && secs <= 30 {
					wait = time.Duration(secs) * time.Second
				}
			}
			time.Sleep(wait)
			continue
		}

		if resp.StatusCode >= 400 {
			return nil, parseAPIError(resp.StatusCode, respBody)
		}

		return respBody, nil
	}

	return nil, fmt.Errorf("max retries exceeded")
}

// defaultSearchFields is the baseline field set fetched by search queries.
var defaultSearchFields = []string{"summary", "status", "assignee", "priority", "issuetype", "project", "created", "updated"}

// SearchIssues searches for issues using JQL. extraFields, if non-empty, is appended
// to the default field set (e.g. resolved Epic Link/Name custom field IDs).
func (c *Client) SearchIssues(ctx context.Context, jql string, startAt, maxResults int, extraFields ...string) (*models.SearchResult, error) {
	fields := defaultSearchFields
	if len(extraFields) > 0 {
		fields = append(append([]string{}, defaultSearchFields...), extraFields...)
	}
	path := fmt.Sprintf("/search?jql=%s&startAt=%d&maxResults=%d&fields=%s",
		url.QueryEscape(jql), startAt, maxResults, strings.Join(fields, ","))

	data, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}

	var result models.SearchResult
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("parsing search results: %w", err)
	}
	for i := range result.Issues {
		result.Issues[i].URL = c.BrowseURL(result.Issues[i].Key)
	}
	return &result, nil
}

// SearchAllIssues fetches the issues matching JQL with automatic pagination,
// up to max (all when max <= 0). It also returns how many match in total, so
// callers can tell a truncated list from a complete one.
func (c *Client) SearchAllIssues(ctx context.Context, jql string, max int, extraFields ...string) ([]models.Issue, int, error) {
	var all []models.Issue
	startAt, total := 0, 0

	for {
		perPage := pageSize
		if max > 0 && max-len(all) < perPage {
			perPage = max - len(all)
		}

		result, err := c.SearchIssues(ctx, jql, startAt, perPage, extraFields...)
		if err != nil {
			return nil, 0, err
		}
		total = result.Total
		all = append(all, result.Issues...)

		if len(result.Issues) == 0 || startAt+len(result.Issues) >= result.Total {
			break
		}
		if max > 0 && len(all) >= max {
			break
		}
		startAt += len(result.Issues)
	}

	return all, total, nil
}

// GetIssue fetches a single issue by key.
func (c *Client) GetIssue(ctx context.Context, key string) (*models.Issue, error) {
	return c.getIssue(ctx, key, false)
}

// GetIssueWithChangelog fetches an issue with its history (expand=changelog):
// status, assignee, priority… changes with author and time.
func (c *Client) GetIssueWithChangelog(ctx context.Context, key string) (*models.Issue, error) {
	return c.getIssue(ctx, key, true)
}

func (c *Client) getIssue(ctx context.Context, key string, changelog bool) (*models.Issue, error) {
	path := "/issue/" + url.PathEscape(key)
	if changelog {
		path += "?expand=changelog"
	}
	data, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}

	var issue models.Issue
	if err := json.Unmarshal(data, &issue); err != nil {
		return nil, fmt.Errorf("parsing issue: %w", err)
	}
	issue.URL = c.BrowseURL(issue.Key)
	return &issue, nil
}

// CreateIssue creates a new issue.
func (c *Client) CreateIssue(ctx context.Context, req *models.CreateIssueRequest) (*models.CreateIssueResponse, error) {
	data, err := c.do(ctx, http.MethodPost, "/issue", req)
	if err != nil {
		return nil, err
	}

	var resp models.CreateIssueResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("parsing create response: %w", err)
	}
	resp.URL = c.BrowseURL(resp.Key)
	return &resp, nil
}

// BrowseURL is the address of an issue in the browser.
func (c *Client) BrowseURL(key string) string {
	return c.baseURL + "/browse/" + url.PathEscape(key)
}

// EditIssue updates an existing issue.
func (c *Client) EditIssue(ctx context.Context, key string, req *models.EditIssueRequest) error {
	_, err := c.do(ctx, http.MethodPut, "/issue/"+url.PathEscape(key), req)
	return err
}

// GetTransitions returns the transitions available now, with their screen fields.
func (c *Client) GetTransitions(ctx context.Context, key string) ([]models.Transition, error) {
	data, err := c.do(ctx, http.MethodGet, "/issue/"+url.PathEscape(key)+"/transitions?expand=transitions.fields", nil)
	if err != nil {
		return nil, err
	}

	var resp models.TransitionsResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("parsing transitions: %w", err)
	}
	return resp.Transitions, nil
}

// DoTransition performs a workflow transition on an issue.
func (c *Client) DoTransition(ctx context.Context, key string, req *models.TransitionRequest) error {
	_, err := c.do(ctx, http.MethodPost, "/issue/"+url.PathEscape(key)+"/transitions", req)
	return err
}

// GetIssueLinkTypes returns the issue link types configured in the Jira instance.
func (c *Client) GetIssueLinkTypes(ctx context.Context) ([]models.IssueLinkType, error) {
	data, err := c.do(ctx, http.MethodGet, "/issueLinkType", nil)
	if err != nil {
		return nil, err
	}
	var resp models.IssueLinkTypesResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("parsing issue link types: %w", err)
	}
	return resp.IssueLinkTypes, nil
}

// LinkIssues creates a link between two issues (POST /issueLink).
func (c *Client) LinkIssues(ctx context.Context, req *models.IssueLinkRequest) error {
	_, err := c.do(ctx, http.MethodPost, "/issueLink", req)
	return err
}

// Assign sets the assignee (username, or "" to unassign). Unlike an edit it
// needs only the Assign Issues permission.
func (c *Client) Assign(ctx context.Context, key, username string) error {
	var name *string
	if username != "" {
		name = &username
	}
	_, err := c.do(ctx, http.MethodPut, "/issue/"+url.PathEscape(key)+"/assignee", map[string]*string{"name": name})
	return err
}

// GetWatchers lists who watches an issue.
func (c *Client) GetWatchers(ctx context.Context, key string) (*models.Watchers, error) {
	data, err := c.do(ctx, http.MethodGet, "/issue/"+url.PathEscape(key)+"/watchers", nil)
	if err != nil {
		return nil, err
	}
	var w models.Watchers
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, fmt.Errorf("parsing watchers: %w", err)
	}
	return &w, nil
}

// AddWatcher makes username watch the issue.
func (c *Client) AddWatcher(ctx context.Context, key, username string) error {
	_, err := c.do(ctx, http.MethodPost, "/issue/"+url.PathEscape(key)+"/watchers", username)
	return err
}

// RemoveWatcher stops username watching the issue.
func (c *Client) RemoveWatcher(ctx context.Context, key, username string) error {
	_, err := c.do(ctx, http.MethodDelete, "/issue/"+url.PathEscape(key)+"/watchers?username="+url.QueryEscape(username), nil)
	return err
}

// ServerInfo returns the server version and base URL.
func (c *Client) ServerInfo(ctx context.Context) (*models.ServerInfo, error) {
	data, err := c.do(ctx, http.MethodGet, "/serverInfo", nil)
	if err != nil {
		return nil, err
	}
	var info models.ServerInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, fmt.Errorf("parsing server info: %w", err)
	}
	return &info, nil
}

// GetIssueLinks returns the links of an issue (fields.issuelinks).
func (c *Client) GetIssueLinks(ctx context.Context, key string) ([]models.IssueLink, error) {
	data, err := c.do(ctx, http.MethodGet, "/issue/"+url.PathEscape(key)+"?fields=issuelinks", nil)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Fields struct {
			IssueLinks []models.IssueLink `json:"issuelinks"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("parsing issue links: %w", err)
	}
	return resp.Fields.IssueLinks, nil
}

// GetIssueLink returns one link by id, with both issues.
func (c *Client) GetIssueLink(ctx context.Context, id string) (*models.IssueLink, error) {
	data, err := c.do(ctx, http.MethodGet, "/issueLink/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, err
	}
	var link models.IssueLink
	if err := json.Unmarshal(data, &link); err != nil {
		return nil, fmt.Errorf("parsing issue link: %w", err)
	}
	return &link, nil
}

// DeleteIssueLink removes a link by id.
func (c *Client) DeleteIssueLink(ctx context.Context, id string) error {
	_, err := c.do(ctx, http.MethodDelete, "/issueLink/"+url.PathEscape(id), nil)
	return err
}

// AddWorklog adds a worklog entry to an issue.
func (c *Client) AddWorklog(ctx context.Context, key string, req *models.AddWorklogRequest) (*models.Worklog, error) {
	data, err := c.do(ctx, http.MethodPost, "/issue/"+url.PathEscape(key)+"/worklog", req)
	if err != nil {
		return nil, err
	}

	var wl models.Worklog
	if err := json.Unmarshal(data, &wl); err != nil {
		return nil, fmt.Errorf("parsing worklog response: %w", err)
	}
	return &wl, nil
}

// GetWorklogs returns all worklog entries for an issue.
func (c *Client) GetWorklogs(ctx context.Context, key string) ([]models.Worklog, error) {
	data, err := c.do(ctx, http.MethodGet, "/issue/"+url.PathEscape(key)+"/worklog", nil)
	if err != nil {
		return nil, err
	}

	var resp models.WorklogsResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("parsing worklogs: %w", err)
	}
	return resp.Worklogs, nil
}

// DeleteWorklog removes a worklog entry from an issue.
func (c *Client) DeleteWorklog(ctx context.Context, key, worklogID string) error {
	path := "/issue/" + url.PathEscape(key) + "/worklog/" + url.PathEscape(worklogID)
	_, err := c.do(ctx, http.MethodDelete, path, nil)
	return err
}

// DeleteIssue deletes an issue for good. With subtasks it deletes its
// sub-tasks too; without, Jira refuses an issue that has any (400), so a
// parent is never left behind half-deleted by accident.
func (c *Client) DeleteIssue(ctx context.Context, key string, subtasks bool) error {
	path := "/issue/" + url.PathEscape(key) + "?deleteSubtasks=" + strconv.FormatBool(subtasks)
	_, err := c.do(ctx, http.MethodDelete, path, nil)
	return err
}

// AddComment adds a comment to an issue.
func (c *Client) AddComment(ctx context.Context, key string, req *models.AddCommentRequest) (*models.Comment, error) {
	data, err := c.do(ctx, http.MethodPost, "/issue/"+url.PathEscape(key)+"/comment", req)
	if err != nil {
		return nil, err
	}

	var comment models.Comment
	if err := json.Unmarshal(data, &comment); err != nil {
		return nil, fmt.Errorf("parsing comment response: %w", err)
	}
	return &comment, nil
}

// EditComment updates an existing comment on an issue.
func (c *Client) EditComment(ctx context.Context, key, commentID, body string) (*models.Comment, error) {
	path := "/issue/" + url.PathEscape(key) + "/comment/" + url.PathEscape(commentID)
	data, err := c.do(ctx, http.MethodPut, path, &models.AddCommentRequest{Body: body})
	if err != nil {
		return nil, err
	}

	var comment models.Comment
	if err := json.Unmarshal(data, &comment); err != nil {
		return nil, fmt.Errorf("parsing comment response: %w", err)
	}
	return &comment, nil
}

// DeleteComment removes a comment from an issue.
func (c *Client) DeleteComment(ctx context.Context, key, commentID string) error {
	path := "/issue/" + url.PathEscape(key) + "/comment/" + url.PathEscape(commentID)
	_, err := c.do(ctx, http.MethodDelete, path, nil)
	return err
}

// GetComments returns all comments for an issue.
func (c *Client) GetComments(ctx context.Context, key string) ([]models.Comment, error) {
	data, err := c.do(ctx, http.MethodGet, "/issue/"+url.PathEscape(key)+"/comment", nil)
	if err != nil {
		return nil, err
	}

	var resp models.CommentsResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("parsing comments: %w", err)
	}
	return resp.Comments, nil
}

// AddAttachments uploads one or more files to an issue.
// Files are streamed via multipart/form-data; the call requires
// X-Atlassian-Token: no-check (Jira XSRF protection).
func (c *Client) AddAttachments(ctx context.Context, key string, files []string) ([]models.Attachment, error) {
	if len(files) == 0 {
		return nil, fmt.Errorf("no files to upload")
	}
	path := "/issue/" + url.PathEscape(key) + "/attachments"
	data, err := c.doMultipartUpload(ctx, path, files)
	if err != nil {
		return nil, err
	}

	var attachments []models.Attachment
	if err := json.Unmarshal(data, &attachments); err != nil {
		return nil, fmt.Errorf("parsing attachment response: %w", err)
	}
	return attachments, nil
}

// ListAttachments returns all attachments on an issue. Jira already includes
// the attachment list in the standard issue payload, so this is a thin wrapper
// over GetIssue that surfaces fields.attachment as the primary return value.
func (c *Client) ListAttachments(ctx context.Context, key string) ([]models.Attachment, error) {
	issue, err := c.GetIssue(ctx, key)
	if err != nil {
		return nil, err
	}
	return issue.Fields.Attachment, nil
}

// DeleteAttachment removes an attachment by its ID. The ID is the numeric
// attachment identifier returned by AddAttachments / ListAttachments — not
// the issue key. The endpoint lives outside /issue (DELETE /attachment/{id}).
func (c *Client) DeleteAttachment(ctx context.Context, attachmentID string) error {
	_, err := c.do(ctx, http.MethodDelete, "/attachment/"+url.PathEscape(attachmentID), nil)
	return err
}

// GetMyself returns the currently authenticated user.
func (c *Client) GetMyself(ctx context.Context) (*models.User, error) {
	data, err := c.do(ctx, http.MethodGet, "/myself", nil)
	if err != nil {
		return nil, err
	}

	var user models.User
	if err := json.Unmarshal(data, &user); err != nil {
		return nil, fmt.Errorf("parsing user: %w", err)
	}
	return &user, nil
}

// SearchUsers finds active users whose username, name or email matches query.
// With a project, only users assignable to issues in it are returned.
func (c *Client) SearchUsers(ctx context.Context, query, project string, max int) ([]models.UserInfo, error) {
	q := url.Values{"username": {query}, "maxResults": {strconv.Itoa(max)}}
	path := "/user/search?"
	if project != "" {
		path = "/user/assignable/search?"
		q.Set("project", project)
	}
	data, err := c.do(ctx, http.MethodGet, path+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var users []models.UserInfo
	if err := json.Unmarshal(data, &users); err != nil {
		return nil, fmt.Errorf("parsing users: %w", err)
	}
	return users, nil
}

// Me returns the authenticated user.
func (c *Client) Me(ctx context.Context) (*models.UserInfo, error) {
	data, err := c.do(ctx, http.MethodGet, "/myself", nil)
	if err != nil {
		return nil, err
	}
	var u models.UserInfo
	if err := json.Unmarshal(data, &u); err != nil {
		return nil, fmt.Errorf("parsing user: %w", err)
	}
	return &u, nil
}

// ResolveAssignee maps the "me" alias (case-insensitive) to the authenticated
// user's username via GetMyself; any other value is returned unchanged. Callers
// are responsible for the empty-string case (skip the field, or clear it).
func (c *Client) ResolveAssignee(ctx context.Context, assignee string) (string, error) {
	if !strings.EqualFold(assignee, "me") {
		return assignee, nil
	}
	user, err := c.GetMyself(ctx)
	if err != nil {
		return "", fmt.Errorf("resolving current user: %w", err)
	}
	return user.Name, nil
}

// GetProjectStatuses returns issue types and their statuses for a project.
func (c *Client) GetProjectStatuses(ctx context.Context, projectKey string) ([]models.IssueTypeWithStatuses, error) {
	data, err := c.do(ctx, http.MethodGet, "/project/"+url.PathEscape(projectKey)+"/statuses", nil)
	if err != nil {
		return nil, err
	}

	var result []models.IssueTypeWithStatuses
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("parsing project statuses: %w", err)
	}
	return result, nil
}

// GetCreateMeta returns issue types available for creation in a project.
func (c *Client) GetCreateMeta(ctx context.Context, projectKey string) (*models.CreateMetaProject, error) {
	path := "/issue/createmeta?projectKeys=" + url.QueryEscape(projectKey)
	data, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}

	var meta models.CreateMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, fmt.Errorf("parsing create meta: %w", err)
	}
	if len(meta.Projects) == 0 {
		return nil, fmt.Errorf("project %s not found or no issue types available", projectKey)
	}
	return &meta.Projects[0], nil
}

// GetCreateFields returns the fields on the create screen of a project's
// issue type, keyed by field id. The type name matches case-insensitively.
func (c *Client) GetCreateFields(ctx context.Context, projectKey, issueType string) (map[string]models.FieldMeta, error) {
	path := "/issue/createmeta?expand=projects.issuetypes.fields&projectKeys=" + url.QueryEscape(projectKey)
	data, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	var meta models.CreateMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, fmt.Errorf("parsing create meta: %w", err)
	}
	if len(meta.Projects) == 0 {
		return nil, fmt.Errorf("project %s not found or no issue types available", projectKey)
	}
	var names []string
	for _, t := range meta.Projects[0].IssueTypes {
		if strings.EqualFold(t.Name, issueType) {
			return t.Fields, nil
		}
		names = append(names, t.Name)
	}
	return nil, fmt.Errorf("issue type %q not available in %s; available: %s", issueType, projectKey, strings.Join(names, ", "))
}

// GetEditFields returns the fields on an issue's edit screen, keyed by field id.
func (c *Client) GetEditFields(ctx context.Context, key string) (map[string]models.FieldMeta, error) {
	data, err := c.do(ctx, http.MethodGet, "/issue/"+url.PathEscape(key)+"/editmeta", nil)
	if err != nil {
		return nil, err
	}
	var meta models.EditMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, fmt.Errorf("parsing edit meta: %w", err)
	}
	return meta.Fields, nil
}

// GetPriorities returns all available priorities.
func (c *Client) GetPriorities(ctx context.Context) ([]models.Priority, error) {
	data, err := c.do(ctx, http.MethodGet, "/priority", nil)
	if err != nil {
		return nil, err
	}

	var result []models.Priority
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("parsing priorities: %w", err)
	}
	return result, nil
}

// JQLFilters groups the individual filter inputs accepted by BuildJQLWith.
// Fields are optional — empty values are skipped.
type JQLFilters struct {
	Project      string
	Status       string
	Assignee     string // username or "me"
	Reporter     string // username or "me"
	Epic         string // issue key whose Epic Link equals this value
	Type         string // issue type name (e.g. "Epic", "Story")
	Priority     string
	Component    string
	Labels       []string // all of them
	Text         string   // full-text search (summary, description, comments)
	CreatedAfter string   // JQL date: 2026-10-01 or relative -7d
	UpdatedAfter string
	Sort         string // created, updated, priority, key or rank; default updated
	Asc          bool
}

// SortFields maps the --sort names to their JQL field.
var SortFields = map[string]string{
	"created": "created", "updated": "updated", "priority": "priority", "key": "key", "rank": "Rank",
}

// BuildJQLWith constructs a JQL query from a JQLFilters struct.
func BuildJQLWith(f JQLFilters) string {
	var clauses []string
	add := func(field, value string) {
		if value != "" {
			clauses = append(clauses, field+" = "+jqlQuote(value))
		}
	}
	user := func(field, value string) {
		if strings.EqualFold(value, "me") {
			clauses = append(clauses, field+" = currentUser()")
		} else {
			add(field, value)
		}
	}

	if f.Project != "" {
		clauses = append(clauses, "project = "+f.Project)
	}
	add("status", f.Status)
	user("assignee", f.Assignee)
	user("reporter", f.Reporter)
	add("issuetype", f.Type)
	add("priority", f.Priority)
	add("component", f.Component)
	for _, l := range f.Labels {
		add("labels", l)
	}
	if f.Epic != "" {
		clauses = append(clauses, `"Epic Link" = `+f.Epic)
	}
	if f.Text != "" {
		clauses = append(clauses, "text ~ "+jqlQuote(f.Text))
	}
	if f.CreatedAfter != "" {
		clauses = append(clauses, "created >= "+jqlQuote(f.CreatedAfter))
	}
	if f.UpdatedAfter != "" {
		clauses = append(clauses, "updated >= "+jqlQuote(f.UpdatedAfter))
	}

	order := "updated"
	if field, ok := SortFields[f.Sort]; ok {
		order = field
	}
	dir := " DESC"
	if f.Asc {
		dir = " ASC"
	}
	orderBy := "ORDER BY " + order + dir
	if len(clauses) == 0 {
		return orderBy
	}
	return strings.Join(clauses, " AND ") + " " + orderBy
}

// jqlQuote makes s a JQL string literal.
func jqlQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// GetFields returns all field descriptors from the Jira instance (system + custom).
// Used to discover custom field IDs dynamically (e.g. Epic Name, Epic Link) since
// they vary between instances.
func (c *Client) GetFields(ctx context.Context) ([]models.Field, error) {
	data, err := c.do(ctx, http.MethodGet, "/field", nil)
	if err != nil {
		return nil, err
	}

	var fields []models.Field
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, fmt.Errorf("parsing fields: %w", err)
	}
	return fields, nil
}

// ResolveEpicFields returns the customfield_XXXXX IDs for Epic Name and Epic Link
// on this Jira instance, by querying /field and matching on schema.custom.
// Returns an error if either is not found (the Agile/Greenhopper plugin is likely
// not installed).
func (c *Client) ResolveEpicFields(ctx context.Context) (epicNameID, epicLinkID string, err error) {
	fields, err := c.GetFields(ctx)
	if err != nil {
		return "", "", err
	}

	for _, f := range fields {
		if f.Schema == nil {
			continue
		}
		switch f.Schema.Custom {
		case SchemaEpicName:
			epicNameID = f.ID
		case SchemaEpicLink:
			epicLinkID = f.ID
		}
	}

	if epicNameID == "" || epicLinkID == "" {
		return "", "", fmt.Errorf("epic fields not found on this Jira instance (Epic Name: %q, Epic Link: %q); is the Agile/Greenhopper plugin installed?", epicNameID, epicLinkID)
	}
	return epicNameID, epicLinkID, nil
}

// ResolveRankField returns the numeric ID of the LexoRank custom field on this
// instance (e.g. 10200 for "customfield_10200"), matched on SchemaRank. Ranking
// needs the bare number, both for the rank API payload and for JQL "cf[10200]"
// ordering clauses. Used as a fallback when a board's configuration does not
// report ranking.rankCustomFieldId.
func (c *Client) ResolveRankField(ctx context.Context) (int, error) {
	fields, err := c.GetFields(ctx)
	if err != nil {
		return 0, err
	}

	for _, f := range fields {
		if f.Schema == nil || f.Schema.Custom != SchemaRank {
			continue
		}
		id, err := strconv.Atoi(strings.TrimPrefix(f.ID, "customfield_"))
		if err != nil {
			return 0, fmt.Errorf("unexpected rank field ID %q: %w", f.ID, err)
		}
		return id, nil
	}

	return 0, fmt.Errorf("rank field not found on this Jira instance (schema %s); is Jira Software (Agile) installed?", SchemaRank)
}
