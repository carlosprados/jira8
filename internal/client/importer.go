package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// importerBasePath is the REST API of the Jira Importers Plugin (JIM), bundled
// with Jira Server.
const importerBasePath = "/rest/jira-importers-plugin/1.0/importer/json"

// ImportJob is the state of a JSON import job.
type ImportJob struct {
	Running  bool                      `json:"running"`
	Aborted  bool                      `json:"aborted"`
	Failures []json.RawMessage         `json:"failures"`
	Warnings []json.RawMessage         `json:"warnings"`
	Stages   map[string]ImportJobStage `json:"stages"`
}

// ImportJobStage counts one stage (ISSUES, USERS, LINKS…) of an import.
type ImportJobStage struct {
	ToImport int    `json:"itemsToBeImported"`
	Imported int    `json:"itemsImported"`
	Created  int    `json:"itemsCreated"`
	Failures int    `json:"failures"`
	Warnings int    `json:"warnings"`
	State    string `json:"state"`
}

// StartJSONImport submits a JIM JSON import and returns its job id. The job
// runs in the background: poll ImportJob. Needs Jira administrator rights.
// A dry run records the request and returns an empty id.
func (c *Client) StartJSONImport(ctx context.Context, body json.RawMessage) (string, error) {
	data, err := c.doAt(ctx, http.MethodPost, importerBasePath, body)
	if err != nil {
		return "", importerError(err)
	}
	if c.dryRun {
		return "", nil
	}
	var r struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &r); err != nil || r.ID == "" {
		return "", fmt.Errorf("unexpected importer answer: %s", data)
	}
	return r.ID, nil
}

// ImportJob returns the state of an import job.
func (c *Client) ImportJob(ctx context.Context, id string) (*ImportJob, error) {
	data, err := c.doAt(ctx, http.MethodGet, importerBasePath+"/job/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, importerError(err)
	}
	var j ImportJob
	if err := json.Unmarshal(data, &j); err != nil {
		return nil, fmt.Errorf("parsing import job: %w", err)
	}
	return &j, nil
}

func importerError(err error) error {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return err
	}
	switch apiErr.StatusCode {
	case http.StatusNotFound:
		if len(apiErr.Messages) == 0 {
			return fmt.Errorf("JSON importer (Jira Importers Plugin): %w", ErrUnsupported)
		}
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("importing needs Jira administrator rights: %w", err)
	}
	return err
}

// ProjectStatusCategories maps, for each issue type of a project, its status names
// to their category key (new, indeterminate, done).
func (c *Client) ProjectStatusCategories(ctx context.Context, projectKey string) (map[string]map[string]string, error) {
	data, err := c.do(ctx, http.MethodGet, "/project/"+url.PathEscape(projectKey)+"/statuses", nil)
	if err != nil {
		return nil, err
	}
	var types []struct {
		Name     string `json:"name"`
		Statuses []struct {
			Name     string `json:"name"`
			Category struct {
				Key string `json:"key"`
			} `json:"statusCategory"`
		} `json:"statuses"`
	}
	if err := json.Unmarshal(data, &types); err != nil {
		return nil, fmt.Errorf("parsing project statuses: %w", err)
	}
	out := make(map[string]map[string]string, len(types))
	for _, t := range types {
		m := make(map[string]string, len(t.Statuses))
		for _, s := range t.Statuses {
			m[s.Name] = s.Category.Key
		}
		out[t.Name] = m
	}
	return out, nil
}

// Resolutions returns the names of the resolutions defined in Jira.
func (c *Client) Resolutions(ctx context.Context) ([]string, error) {
	data, err := c.do(ctx, http.MethodGet, "/resolution", nil)
	if err != nil {
		return nil, err
	}
	var rs []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(data, &rs); err != nil {
		return nil, fmt.Errorf("parsing resolutions: %w", err)
	}
	names := make([]string, len(rs))
	for i, r := range rs {
		names[i] = r.Name
	}
	return names, nil
}

// UserExists reports whether a username exists (active or not).
func (c *Client) UserExists(ctx context.Context, username string) (bool, error) {
	_, err := c.do(ctx, http.MethodGet, "/user?username="+url.QueryEscape(username), nil)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
		return false, nil
	}
	return err == nil, err
}

// ProjectName returns a project's name, or a 404 error if it does not exist.
func (c *Client) ProjectName(ctx context.Context, key string) (string, error) {
	data, err := c.do(ctx, http.MethodGet, "/project/"+url.PathEscape(key), nil)
	if err != nil {
		return "", err
	}
	var p struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return "", fmt.Errorf("parsing project: %w", err)
	}
	return p.Name, nil
}

// PriorityNames returns the names of the priorities defined in Jira.
func (c *Client) PriorityNames(ctx context.Context) ([]string, error) {
	ps, err := c.GetPriorities(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(ps))
	for i, p := range ps {
		names[i] = p.Name
	}
	return names, nil
}
