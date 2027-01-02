package ranger

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/babourine/x/pkg/telemetry"
)

const (
	getUsersEndpoint           = `/service/xusers/users`
	getServicePoliciesEndpoint = `/service/public/v2/api/service/%s/policy`

	// requestTimeout bounds every call to Ranger: a hung server must not block the sync, or startup
	requestTimeout = 30 * time.Second
	pageSize       = 500
)

// errInvalidInput: Ranger answered INVALID_INPUT_DATA, which heimdall reads as "nothing there"
var errInvalidInput = errors.New(`ranger answered INVALID_INPUT_DATA`)

var (
	// per rbac service, so with several Ranger rbacs on-call can tell which one is failing
	telemetryClientExecuteRequest      = telemetryPackage.Method(`clientExecuteRequest`, telemetry.WithName(`ranger_request`), telemetry.WithLabels([]string{`service`}))
	telemetryClientExecuteBatchRequest = telemetryPackage.Method(`clientExecuteBatchRequest`, telemetry.WithName(`ranger_batch_request`), telemetry.WithLabels([]string{`service`}))
)

//go:generate go run github.com/vektra/mockery/v2@v2.53.4 --name=Client --output=./mocks --outpkg=mocks
type Client interface {
	GetUsers() (map[string]*User, error)
	GetPolicies(serviceName string) ([]*Policy, error)
}

type User struct {
	ID            int64    `json:"id,omitempty"`
	Name          string   `json:"name,omitempty"`
	FirstName     string   `json:"firstName,omitempty"`
	LastName      string   `json:"lastName,omitempty"`
	EmailAddress  string   `json:"emailAddress,omitempty"`
	UserRoleList  []string `json:"userRoleList,omitempty"`
	Password      string   `json:"password,omitempty"`
	SyncSource    string   `json:"syncSource,omitempty"`
	GroupNameList []string `json:"groupNameList,omitempty"`
}

type Group struct {
	ID          int64  `json:"id,omitempty"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	SyncSource  string `json:"syncSource,omitempty"`
}

type getResponse struct {
	PageSize     int             `json:"pageSize"`
	StartIndex   int             `json:"startIndex"`
	ResultSize   int             `json:"resultSize"`
	TotalCount   int             `json:"totalCount"`
	VXUsers      []*User         `json:"vXUsers,omitempty"`
	VXGroups     []*Group        `json:"vXGroups,omitempty"`
	VXGroupUsers []*vXGroupUsers `json:"vXGroupUsers,omitempty"`
}

type vXGroupUsers struct {
	ID        int64  `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	FirstName string `json:"firstName,omitempty"`
}

type client struct {
	service  string // the rbac's Ranger service, for metrics
	URL      string `yaml:"url,omitempty" json:"url,omitempty"`
	Username string `yaml:"username,omitempty" json:"username,omitempty"`
	Password string `yaml:"password,omitempty" json:"password,omitempty"`
	client   *http.Client
}

// NewClient returns a client of the Ranger at url, for the rbac of service.
func NewClient(service, url, username, password string) Client {
	return &client{
		service:  service,
		URL:      url,
		Username: username,
		Password: password,
		client:   &http.Client{Timeout: requestTimeout},
	}
}

func (c *client) GetUsers() (map[string]*User, error) {

	responses, err := c.executeBatchRequest(http.MethodGet, getUsersEndpoint)
	if err != nil {
		return nil, err
	}

	usersMap := make(map[string]*User)

	// Process all response batches into the map
	for _, resp := range responses {
		// Use type assertion to get the correct response type
		for _, user := range resp.VXUsers {
			usersMap[user.Name] = user
		}

	}

	return usersMap, nil

}

func (c *client) GetPolicies(serviceName string) ([]*Policy, error) {
	var policies []*Policy
	if err := c.executeRequest(http.MethodGet, fmt.Sprintf(getServicePoliciesEndpoint, serviceName), &policies, nil); err != nil {
		return nil, err
	}
	return policies, nil
}

func (c *client) createRequest(method, endpoint string, reqBody interface{}) (*http.Request, error) {
	var jsonBody []byte
	var err error

	// Marshal body if POST request
	if reqBody != nil {
		jsonBody, err = json.Marshal(reqBody)
		if err != nil {
			return nil, err
		}
	}

	// Create Request
	req, err := http.NewRequest(method, fmt.Sprintf("%s%s", c.URL, endpoint), bytes.NewBuffer(jsonBody))
	if err != nil {
		return nil, err
	}

	// Add auth headers
	req.SetBasicAuth(c.Username, c.Password)
	req.Header.Set("Content-Type", "application/json")

	return req, nil

}

func (c *client) executeRequest(method string, endpoint string, v interface{}, reqBody interface{}) error {

	m := telemetryClientExecuteRequest.With(c.service)
	defer m.Latency(time.Now())

	req, err := c.createRequest(method, endpoint, reqBody)
	if err != nil {
		m.Error("create_request")
		return err
	}

	resp, err := c.client.Do(req)
	if err != nil {
		m.Error("do")
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		if strings.Contains(string(body), "INVALID_INPUT_DATA") {
			m.Success("invalid_input")
			return errInvalidInput
		}
		m.Error("status")
		return fmt.Errorf("request to %s failed with status %s\n%s", req.URL.String(), resp.Status, body)
	}

	if v != nil {
		if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
			m.Error("decode")
			return fmt.Errorf("decode response from %s: %w", req.URL.String(), err)
		}
	}

	m.Success()

	return nil

}

// executeBatchRequest pulls every page of endpoint. It moves on by the rows each page returned, so
// a server that caps pages below pageSize is still read to the end, and stops at the total Ranger
// reports, at an empty page, or at a page that isn't the one it asked for. An INVALID_INPUT_DATA
// answer ends the pages too, except on the first one: that is errInvalidInput, for the caller to read.
func (c *client) executeBatchRequest(method string, endpoint string) ([]getResponse, error) {

	m := telemetryClientExecuteBatchRequest.With(c.service)
	defer m.Latency(time.Now())

	var results []getResponse
	for startIndex := 0; ; {

		page := getResponse{}
		err := c.executeRequest(method, fmt.Sprintf("%s?pageSize=%d&startIndex=%d", endpoint, pageSize, startIndex), &page, nil)
		if errors.Is(err, errInvalidInput) {
			if startIndex == 0 {
				m.Success("invalid_input")
				return nil, err
			}
			break
		}
		if err != nil {
			m.Error("execute_request")
			return nil, err
		}

		results = append(results, page)
		// a server that doesn't echo the page we asked for isn't paging: stop rather than loop
		if page.ResultSize == 0 || page.StartIndex != startIndex {
			break
		}
		startIndex += page.ResultSize
		if page.TotalCount > 0 && startIndex >= page.TotalCount {
			break
		}

	}

	m.Success()

	return results, nil

}
