package qmetry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
)

// TestStep is one step of a test case, as QMetry stores it.
type TestStep struct {
	SeqNo          int    `json:"seqNo"`
	StepDetails    string `json:"stepDetails"`
	TestData       string `json:"testData"`
	ExpectedResult string `json:"expectedResult"`
}

// TestCaseContent is the human-written text of one test case version: what
// the AI authoring tool reads to work out the test data it needs.
type TestCaseContent struct {
	ID           string
	Key          string
	Summary      string
	Description  string
	Precondition string
	Steps        []TestStep
}

const stepPageSize = 100

// GetTestCaseContent fetches a test case version's summary, description,
// precondition and steps. Confirmed live against project ACP: the version
// endpoint returns description and precondition only when `fields` names
// them, and steps come from a separate POST search whose body may be empty.
func (c *Client) GetTestCaseContent(ctx context.Context, testCaseID string, versionNo int) (*TestCaseContent, error) {
	base := fmt.Sprintf("/rest/api/latest/testcases/%s/versions/%d", url.PathEscape(testCaseID), versionNo)
	body, err := c.get(ctx, base, url.Values{"fields": {"key,summary,description,precondition"}})
	if err != nil {
		return nil, err
	}
	var version struct {
		Data struct {
			ID           string `json:"id"`
			Key          string `json:"key"`
			Summary      string `json:"summary"`
			Description  string `json:"description"`
			Precondition string `json:"precondition"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &version); err != nil {
		return nil, fmt.Errorf("decoding test case response: %w", err)
	}
	content := &TestCaseContent{
		ID:           version.Data.ID,
		Key:          version.Data.Key,
		Summary:      version.Data.Summary,
		Description:  version.Data.Description,
		Precondition: version.Data.Precondition,
	}

	for startAt := 0; ; startAt += stepPageSize {
		query := url.Values{"maxResults": {strconv.Itoa(stepPageSize)}, "startAt": {strconv.Itoa(startAt)}}
		body, err := c.post(ctx, base+"/teststeps/search/", query, map[string]any{})
		if err != nil {
			return nil, fmt.Errorf("fetching test steps: %w", err)
		}
		var page struct {
			Total int        `json:"total"`
			Data  []TestStep `json:"data"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, fmt.Errorf("decoding test steps: %w", err)
		}
		content.Steps = append(content.Steps, page.Data...)
		if len(page.Data) == 0 || startAt+len(page.Data) >= page.Total {
			return content, nil
		}
	}
}
