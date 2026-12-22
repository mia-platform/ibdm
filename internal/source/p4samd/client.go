// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/mia-platform/ibdm/internal/info"
	"github.com/mia-platform/ibdm/internal/logger"
)

const (
	apiPrefix = "/api/v1"

	// maxPageSize is the largest page the paginated lists return.
	maxPageSize = 100
	// maxLinksPageSize is the largest page the trace link export returns.
	maxLinksPageSize = 500

	// maxListReads is how many times a paginated list that changes while it is read is read again
	// before giving up, the first time included.
	maxListReads = 3

	// maxErrorBodySize limits how many bytes are read from error response bodies.
	maxErrorBodySize = 4096

	// The paginated lists name their page size parameter in two ways.
	pageSizeCamel = "pageSize"
	pageSizeSnake = "page_size"
	versionParam  = "versionId"
)

var (
	// errUndecodableResponse reports a successful response that is not the expected JSON.
	errUndecodableResponse = errors.New("unexpected response body")

	// errIncompleteList reports a paginated list that never returned as many items as its total.
	errIncompleteList = errors.New("incomplete list")

	// errorCodePattern is the form of the error codes of P4SaMD, such as risk_not_found.
	errorCodePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
)

// client reads the REST API of one P4SaMD installation with a service account.
type client struct {
	apiRoot    string
	httpClient *http.Client
	tokens     *tokenCache
	retry      retryPolicy
	// slots bounds the requests in flight.
	slots chan struct{}
	// turns, when set, bounds how many requests wait for a slot. See [client.inBackground].
	turns chan struct{}
}

// newClient builds a client from the source configuration. The access token is requested when the
// first call needs it, and renewed when it expires.
func newClient(cfg config) *client {
	httpClient := &http.Client{
		Transport:     &identifiedTransport{base: http.DefaultTransport},
		Timeout:       cfg.HTTPTimeout,
		CheckRedirect: refuseRedirect,
	}
	return &client{
		apiRoot:    cfg.URL + apiPrefix,
		httpClient: httpClient,
		tokens:     newTokenCache(cfg, httpClient),
		retry:      newRetryPolicy(),
		slots:      make(chan struct{}, cfg.MaxConcurrency),
	}
}

// inBackground returns a client for long reads that run beside others. It shares the slots of c, but
// waits for them with fewer requests than there are slots: the slots are given in the order they
// are asked for, so the requests of c would otherwise wait for all those of the long read.
func (c *client) inBackground() *client {
	background := *c
	background.turns = make(chan struct{}, max(1, cap(c.slots)-1))
	return &background
}

// refuseRedirect makes a redirect an error. Following one would send the token, or the
// credentials, to an address that is not the configured one.
func refuseRedirect(_ *http.Request, _ []*http.Request) error {
	return http.ErrUseLastResponse
}

// identifiedTransport adds the User-Agent of ibdm to every request.
type identifiedTransport struct {
	base http.RoundTripper
}

// RoundTrip implements http.RoundTripper. The request is cloned, as the interface requires the
// original request to be left untouched.
func (t *identifiedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	identified := req.Clone(req.Context())
	identified.Header.Set("User-Agent", info.AppName+"/"+info.Version)
	return t.base.RoundTrip(identified)
}

// apiError is a refused request. It carries the error code of P4SaMD but not its message, which
// can quote regulated content.
type apiError struct {
	path       string
	statusCode int
	code       string
}

// Error implements error.
func (e *apiError) Error() string {
	if e.code == "" {
		return fmt.Sprintf("P4SaMD API %s returned status %d", e.path, e.statusCode)
	}
	return fmt.Sprintf("P4SaMD API %s returned status %d (%s)", e.path, e.statusCode, e.code)
}

// isNotFound reports whether err is a 404 answer of P4SaMD: what was asked for is not there.
func isNotFound(err error) bool {
	return isAnswer(err, http.StatusNotFound)
}

// isForbidden reports whether err is a 403 answer of P4SaMD: the service account cannot read it.
func isForbidden(err error) bool {
	return isAnswer(err, http.StatusForbidden)
}

// isAnswer reports whether err is P4SaMD refusing to read something with statusCode. It leaves out
// the refusals of the token endpoint, and those without the error code that P4SaMD always sends: they
// come from what stands in front of it, such as a proxy during a restart, and say nothing of what was
// asked for.
func isAnswer(err error, statusCode int) bool {
	var refused *apiError
	return errors.As(err, &refused) && refused.statusCode == statusCode && refused.path != tokenPath && refused.code != ""
}

// envelope wraps every successful response of the API.
type envelope[T any] struct {
	Data *T `json:"data"`
}

// get reads path, relative to the API root, and returns the data of the response. A transient
// refusal is retried.
func get[T any](ctx context.Context, c *client, path string, query url.Values) (T, error) {
	log := logger.FromContext(ctx).WithName(loggerName)
	var none T

	for attempt := 1; ; attempt++ {
		var response envelope[T]
		wait, err := c.attempt(ctx, path, query, &response)
		if err == nil {
			if response.Data == nil {
				return none, fmt.Errorf("%w of %s: no data", errUndecodableResponse, path)
			}
			return *response.Data, nil
		}

		var refused *apiError
		if !errors.As(err, &refused) || !isRetryableStatus(refused.statusCode) {
			return none, err
		}
		if wait > maxRetryAfter {
			return none, fmt.Errorf("P4SaMD asks to wait %s, longer than the maximum of %s: %w", wait, maxRetryAfter, err)
		}
		if attempt >= maxAttempts {
			return none, fmt.Errorf("giving up after %d attempts: %w", attempt, err)
		}

		wait = max(wait, c.retry.backoff(attempt))
		log.Info("request refused for a transient reason, retrying", "path", path, "status", refused.statusCode, "attempt", attempt, "wait", wait.String())
		if err := c.retry.sleep(ctx, wait); err != nil {
			return none, fmt.Errorf("waiting to retry %s: %w", path, err)
		}
	}
}

// attempt performs one GET while holding a slot, and decodes a successful answer into out. When the
// request is refused it returns an [apiError] and the wait P4SaMD asks for, zero when it asks for
// none.
func (c *client) attempt(ctx context.Context, path string, query url.Values, out any) (time.Duration, error) {
	for _, semaphore := range []chan struct{}{c.turns, c.slots} {
		if semaphore == nil {
			continue
		}
		release, err := acquire(ctx, semaphore)
		if err != nil {
			return 0, fmt.Errorf("waiting to call %s: %w", path, err)
		}
		defer release()
	}

	rawURL := c.apiRoot + path
	if len(query) > 0 {
		rawURL += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, fmt.Errorf("creating the request for %s: %w", path, withoutURL(err))
	}
	req.Header.Set("Accept", "application/json")

	token, err := c.tokens.get(ctx)
	if err != nil {
		var refused *oauth2.RetrieveError
		if errors.As(err, &refused) && refused.Response != nil {
			return parseRetryAfter(refused.Response.Header.Get("Retry-After")),
				&apiError{path: tokenPath, statusCode: refused.Response.StatusCode, code: errorCode(refused.ErrorCode)}
		}
		return 0, fmt.Errorf("calling %s: %w", tokenPath, withoutURL(err))
	}
	token.SetAuthHeader(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("calling %s: %w", path, withoutURL(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return parseRetryAfter(resp.Header.Get("Retry-After")), newAPIError(path, resp)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return 0, fmt.Errorf("%w of %s: %w", errUndecodableResponse, path, withoutURL(err))
	}
	return 0, nil
}

// newAPIError builds the error of a refused request from its response.
func newAPIError(path string, resp *http.Response) *apiError {
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	// The body only adds the code: an unreadable one leaves it out.
	_ = json.NewDecoder(io.LimitReader(resp.Body, maxErrorBodySize)).Decode(&body)
	return &apiError{path: path, statusCode: resp.StatusCode, code: errorCode(body.Error.Code)}
}

// errorCode returns code when it looks like an error code, so that no other text reaches the logs.
func errorCode(code string) string {
	if errorCodePattern.MatchString(code) {
		return code
	}
	return ""
}

// withoutURL drops the request URL that the HTTP client adds to its errors, since every error
// already names the path. The cause is kept, so a timeout still matches context.DeadlineExceeded.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

// page is one page of a paginated list. The test case list reports its total in a block of its own.
type page[T any] struct {
	Items      []T  `json:"items"`
	Total      *int `json:"total"`
	Pagination *struct {
		TotalItems *int `json:"totalItems"`
	} `json:"pagination"`
}

// total returns how many items the list holds, and false when the page does not say it.
func (p page[T]) total() (int, bool) {
	switch {
	case p.Total != nil:
		return *p.Total, true
	case p.Pagination != nil && p.Pagination.TotalItems != nil:
		return *p.Pagination.TotalItems, true
	default:
		return 0, false
	}
}

// identified is an entity with a P4SaMD id.
type identified interface {
	entityID() string
}

// listPages reads every page of a paginated list. An item that moves to another page while the list
// is read can come twice, and push another one out: the list is then read again, until it has given
// as many different items as its total, and a list that stays short is an error.
func listPages[T identified](ctx context.Context, c *client, path string, query url.Values, sizeParam string) ([]T, error) {
	items := make([]T, 0)
	seen := make(map[string]struct{})
	total := 0

	for range maxListReads {
		read := 0
		for number := 1; ; number++ {
			pageQuery := cloneQuery(query)
			pageQuery.Set("page", strconv.Itoa(number))
			pageQuery.Set(sizeParam, strconv.Itoa(maxPageSize))

			current, err := get[page[T]](ctx, c, path, pageQuery)
			if err != nil {
				return nil, err
			}
			var ok bool
			if total, ok = current.total(); !ok {
				// Without a total a partial list would look complete.
				return nil, fmt.Errorf("%w of %s: no total", errUndecodableResponse, path)
			}

			for _, item := range current.Items {
				if _, duplicate := seen[item.entityID()]; !duplicate {
					seen[item.entityID()] = struct{}{}
					items = append(items, item)
				}
			}

			read += len(current.Items)
			if len(current.Items) == 0 || read >= total {
				break
			}
		}
		if len(items) >= total {
			return items, nil
		}
	}
	return nil, fmt.Errorf("%w: %s returned %d of %d items", errIncompleteList, path, len(items), total)
}

// cloneQuery returns a copy of query that can be changed.
func cloneQuery(query url.Values) url.Values {
	clone := make(url.Values, len(query))
	for key, values := range query {
		clone[key] = append([]string(nil), values...)
	}
	return clone
}

// projectPath returns the API path of segments under the project with id.
func projectPath(id string, segments ...string) string {
	return joinPath("/projects", append([]string{id}, segments...)...)
}

// joinPath appends segments to base, each escaped as a single path segment.
func joinPath(base string, segments ...string) string {
	var path strings.Builder
	path.WriteString(base)
	for _, segment := range segments {
		path.WriteString("/" + url.PathEscape(segment))
	}
	return path.String()
}

// listProjectIDs returns the ids of the active products the service account can read.
func (c *client) listProjectIDs(ctx context.Context) ([]string, error) {
	projects, err := listPages[projectRef](ctx, c, "/projects", nil, pageSizeSnake)
	if err != nil {
		return nil, err
	}

	ids := make([]string, 0, len(projects))
	for _, listed := range projects {
		ids = append(ids, listed.ID)
	}
	return ids, nil
}

// getProject returns the product with id.
func (c *client) getProject(ctx context.Context, id string) (project, error) {
	return get[project](ctx, c, projectPath(id), nil)
}

// listRequirements returns the requirements of a version, without the sections that group them.
func (c *client) listRequirements(ctx context.Context, projectID, versionID string) ([]requirement, error) {
	rows, err := listPages[requirement](ctx, c, projectPath(projectID, "requirements"), url.Values{
		versionParam: {versionID}, "viewMode": {"flat"}, "sort": {"display_id"}, "order": {"asc"},
	}, pageSizeCamel)
	if err != nil {
		return nil, err
	}

	requirements := make([]requirement, 0, len(rows))
	for _, row := range rows {
		if row.ItemType == requirementItemType {
			requirements = append(requirements, row)
		}
	}
	return requirements, nil
}

// listRisks returns the risks of a version. The list leaves out the residual evaluation, which
// getRisk returns.
func (c *client) listRisks(ctx context.Context, projectID, versionID string) ([]risk, error) {
	return listPages[risk](ctx, c, projectPath(projectID, "risks"), url.Values{
		versionParam: {versionID}, "sort": {"seq_num"}, "order": {"asc"},
	}, pageSizeCamel)
}

// getRisk returns the risk with id.
func (c *client) getRisk(ctx context.Context, projectID, id string) (versioned[risk], error) {
	return get[versioned[risk]](ctx, c, projectPath(projectID, "risks", id), nil)
}

// getRequirement returns the requirement, or the section, with id.
func (c *client) getRequirement(ctx context.Context, projectID, id string) (versioned[requirement], error) {
	return get[versioned[requirement]](ctx, c, projectPath(projectID, "requirements", id), nil)
}

// getTestCase returns the test case with id.
func (c *client) getTestCase(ctx context.Context, projectID, id string) (versioned[testCase], error) {
	return get[versioned[testCase]](ctx, c, projectPath(projectID, "test-cases", id), nil)
}

// getSoftwareItem returns the software item with id.
func (c *client) getSoftwareItem(ctx context.Context, projectID, id string) (softwareItem, error) {
	return get[softwareItem](ctx, c, projectPath(projectID, "software-items", id), nil)
}

// listItemLinks returns the trace links that have an item at one end, in the direction they are
// stored. P4SaMD returns them even when an end was deleted.
func (c *client) listItemLinks(ctx context.Context, projectID, itemType, id string) ([]traceabilityLink, error) {
	return listItems[traceabilityLink](ctx, c, projectPath(projectID, "traceability-links"), url.Values{
		"itemType": {itemType}, "itemId": {id}, "direction": {"both"},
	})
}

// listRiskControlMeasures returns the control measures of one risk, even when it was deleted.
func (c *client) listRiskControlMeasures(ctx context.Context, projectID, versionID, riskID string) ([]controlMeasure, error) {
	return listItems[controlMeasure](ctx, c, projectPath(projectID, "control-measures"), url.Values{versionParam: {versionID}, "riskId": {riskID}})
}

// listControlMeasures returns the control measures of a version, those of its deleted risks
// included.
func (c *client) listControlMeasures(ctx context.Context, projectID, versionID string) ([]controlMeasure, error) {
	return listItems[controlMeasure](ctx, c, projectPath(projectID, "control-measures"), url.Values{versionParam: {versionID}})
}

// listTestCases returns the test cases of a version.
func (c *client) listTestCases(ctx context.Context, projectID, versionID string) ([]testCaseRow, error) {
	return listPages[testCaseRow](ctx, c, projectPath(projectID, "test-cases"), url.Values{
		versionParam: {versionID}, "sort": {"created_at"}, "sortDir": {"asc"},
	}, pageSizeCamel)
}

// listSoftwareItems returns the software items of a product, which do not belong to a version.
func (c *client) listSoftwareItems(ctx context.Context, projectID string) ([]softwareItem, error) {
	return listItems[softwareItem](ctx, c, projectPath(projectID, "software-items"), url.Values{"format": {"flat"}})
}

// listFindings returns the vulnerability findings of a version in every status: the list answers
// only the open ones when no status is given. P4SaMD lists the findings of the active git ref of
// each software item, and those reported by hand.
func (c *client) listFindings(ctx context.Context, projectID, versionID string) ([]finding, error) {
	return listPages[finding](ctx, c, projectPath(projectID, "security", "vulnerabilities"), url.Values{
		versionParam: {versionID}, "status": {"all"},
	}, pageSizeCamel)
}

// listSboms returns the latest completed SBOM scan of every git ref of a software item in a version.
func (c *client) listSboms(ctx context.Context, projectID, versionID, softwareItemID string) ([]sbomScan, error) {
	history, err := get[sbomHistory](ctx, c, projectPath(projectID, "software-items", softwareItemID, "sbom", "scans"), url.Values{
		versionParam: {versionID}, "page": {"1"}, pageSizeCamel: {"1"},
	})
	if err != nil {
		return nil, err
	}

	scans := make([]sbomScan, 0, len(history.Refs))
	for _, ref := range history.Refs {
		if ref.LatestCompleted != nil {
			scans = append(scans, *ref.LatestCompleted)
		}
	}
	return scans, nil
}

// listDesignFiles returns the design files of a software item.
func (c *client) listDesignFiles(ctx context.Context, projectID, softwareItemID string) ([]designFile, error) {
	return get[[]designFile](ctx, c, projectPath(projectID, "software-items", softwareItemID, "design-files"), nil)
}

// listGeneratedDocuments returns the documents generated for a version of a product.
func (c *client) listGeneratedDocuments(ctx context.Context, projectID, versionID string) ([]generatedDocument, error) {
	generations, err := listPages[generatedDocument](ctx, c, "/document-generations", url.Values{"projectId": {projectID}}, pageSizeSnake)
	if err != nil {
		return nil, err
	}

	documents := make([]generatedDocument, 0, len(generations))
	for _, generation := range generations {
		if generation.SystemVersionID == versionID {
			documents = append(documents, generation)
		}
	}
	return documents, nil
}

// listLinks returns every trace link of a version.
func (c *client) listLinks(ctx context.Context, projectID, versionID string) ([]traceabilityLink, error) {
	path := projectPath(projectID, "traceability-links", "export")
	links := make([]traceabilityLink, 0)
	cursor := ""

	for {
		query := url.Values{versionParam: {versionID}, pageSizeCamel: {strconv.Itoa(maxLinksPageSize)}}
		if cursor != "" {
			query.Set("cursor", cursor)
		}

		current, err := get[linkPage](ctx, c, path, query)
		if err != nil {
			return nil, err
		}
		links = append(links, current.Items...)

		if current.NextCursor == nil || *current.NextCursor == "" {
			return links, nil
		}
		if *current.NextCursor == cursor {
			return nil, fmt.Errorf("%w of %s: the cursor does not advance", errUndecodableResponse, path)
		}
		cursor = *current.NextCursor
	}
}

// listItems reads a list that is not paginated.
func listItems[T any](ctx context.Context, c *client, path string, query url.Values) ([]T, error) {
	response, err := get[struct {
		Items []T `json:"items"`
	}](ctx, c, path, query)
	return response.Items, err
}
