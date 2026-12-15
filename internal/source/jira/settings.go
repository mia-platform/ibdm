// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"fmt"
	"io"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	// defaultHTTPTimeout bounds every request, from connection to the end of the body.
	defaultHTTPTimeout = 30 * time.Second
	// defaultPageSize is the number of results asked for in every page of a listing.
	defaultPageSize = 100
	// defaultMaxConcurrency is the number of requests that may be in flight at once.
	defaultMaxConcurrency = 4
	// defaultRetryMaxAttempts is the number of attempts of a request Jira asks to retry,
	// the first one included.
	defaultRetryMaxAttempts = 5
	// defaultRetryMaxWait is the longest Retry-After the client waits for.
	defaultRetryMaxWait = 60 * time.Second

	// apiRootPath is the path of the REST API under the site URL, or under the path of the site
	// on the Atlassian API gateway.
	apiRootPath = "/rest/api/2"
	// defaultGatewayURL is the Atlassian API gateway, which scoped tokens must call.
	defaultGatewayURL = "https://api.atlassian.com"
	// gatewayJiraPath is the path of the Jira sites on the gateway, followed by the cloud id of
	// the site.
	gatewayJiraPath = "/ex/jira/"

	// emailSeparator separates the email from the token in HTTP basic authentication, so the
	// email cannot contain it.
	emailSeparator = ":"

	// redactedText replaces the value of a credential wherever it is printed.
	redactedText = "[redacted]"

	// defaultIssuesJQL selects the work items emitted by the issue data type when a mapping does
	// not choose them.
	defaultIssuesJQL = "issuetype = Story"

	// defaultHoursCloseDay is the last day of a month on which the hours of the previous month
	// are still recomputed.
	defaultHoursCloseDay = 5
	// maxHoursCloseDay is the latest close day, so that every month has that day.
	maxHoursCloseDay = 28

	// defaultWebhookPath is the path the webhook is served at.
	defaultWebhookPath = "/jira/webhook"
	// defaultRecomputeDelay is how long the changes of a project are gathered before its
	// signals and hours are recomputed, which also gives the search index of the site time to
	// catch up with them.
	defaultRecomputeDelay = 60 * time.Second
)

// defaultDefinitions are the named JQL fragments the queries of the mappings refer to with
// placeholders, written for the issue types, statuses and priorities of a site with Jira's own
// defaults. The configuration of a site replaces any of them.
var defaultDefinitions = map[string]string{
	"bug":      "issuetype = Bug",
	"open":     "statusCategory != Done",
	"critical": "priority = Highest",
	"security": "labels = security OR level is not EMPTY",
}

// defaultPriorities are the priorities of a site with Jira's own defaults, which every metric
// grouped by priority reports, zero included.
var defaultPriorities = []string{"Highest", "High", "Medium", "Low", "Lowest"}

// definitionNamePattern is the form of the name of a definition.
var definitionNamePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9]*$`)

// cloudIDPattern is the form of the cloud id of a site, a UUID.
var cloudIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// authMethod is the way the source authenticates to Jira Cloud.
type authMethod string

const (
	// authMethodAPIToken sends the email of the account and its API token with HTTP basic
	// authentication to the site URL.
	authMethodAPIToken authMethod = "api-token"
	// authMethodScopedToken sends a scoped API token, typically of a service account, as a
	// bearer token to the Atlassian API gateway, which reaches the site by its cloud id.
	authMethodScopedToken authMethod = "scoped-token"
)

// authSettings holds the credentials of the source and the way they are sent.
type authSettings struct {
	// method chooses how the credentials are sent and which API root is called.
	method authMethod
	// email is the email of the account the API token belongs to, used by authMethodAPIToken
	// only. It is personal data, so it is held as a credential and never printed.
	email credential
	// cloudID is the cloud id of the site, used by authMethodScopedToken only.
	cloudID string
	// token is the API token.
	token credential
}

// newAPITokenAuth returns the settings of the authentication with the email of an account and
// its API token.
func newAPITokenAuth(email, token credential) authSettings {
	return authSettings{method: authMethodAPIToken, email: email, token: token}
}

// newScopedTokenAuth returns the settings of the authentication with a scoped API token through
// the Atlassian API gateway, for the site with cloudID.
func newScopedTokenAuth(cloudID string, token credential) authSettings {
	return authSettings{method: authMethodScopedToken, cloudID: cloudID, token: token}
}

// validate reports the first invalid value of a. The errors never contain the email, the token
// or the cloud id.
func (a authSettings) validate() error {
	if a.token.isEmpty() {
		return fmt.Errorf("%w: the API token is empty", ErrInvalidSettings)
	}

	switch a.method {
	case authMethodAPIToken:
		switch {
		case a.email.isEmpty():
			return fmt.Errorf("%w: the email is empty", ErrInvalidSettings)
		case strings.Contains(a.email.reveal(), emailSeparator):
			return fmt.Errorf("%w: the email must not contain a colon", ErrInvalidSettings)
		}
	case authMethodScopedToken:
		if !cloudIDPattern.MatchString(a.cloudID) {
			return fmt.Errorf("%w: the cloud id must be a UUID", ErrInvalidSettings)
		}
	default:
		return fmt.Errorf("%w: the authentication method must be %s or %s", ErrInvalidSettings, authMethodAPIToken, authMethodScopedToken)
	}
	return nil
}

// settings holds the resolved configuration of the source.
type settings struct {
	// siteURL is the URL of the Jira Cloud site, as people reach it in a browser. It identifies
	// the site and builds the links shown to people, and it is the API root of authMethodAPIToken.
	siteURL string
	// gatewayURL is the URL of the Atlassian API gateway, the API root of authMethodScopedToken.
	gatewayURL string
	// auth holds the credentials and the way they are sent.
	auth authSettings
	// httpTimeout bounds every request.
	httpTimeout time.Duration
	// pageSize is the number of results asked for in every page of a listing.
	pageSize int
	// maxConcurrency is the number of requests that may be in flight at once.
	maxConcurrency int
	// retry configures the retries of the requests Jira refuses because of rate limiting.
	retry retrySettings
	// projectKeys lists the keys of the projects the source reads. It is empty when allProjects
	// is set.
	projectKeys []string
	// allProjects makes the source read every project the account may browse instead of the
	// projects of projectKeys.
	allProjects bool
	// definitions maps the name of a JQL fragment to the fragment, which the queries of the
	// mappings refer to with a ${name} placeholder.
	definitions map[string]string
	// issues holds the work item selection used when a mapping of the issue data type does not
	// choose its own.
	issues issueSettings
	// priorities lists the priority names every metric grouped by priority reports.
	priorities []string
	// slaDays maps a priority name to the number of days after which an open work item of that
	// priority is out of its service level. A priority without an entry has no threshold.
	slaDays map[string]int
	// hours configures the worklogTotal data type.
	hours hoursSettings
	// webhook configures the webhook that keeps the items current between syncs.
	webhook webhookSettings
}

// webhookSettings configures the webhook Jira calls on every change.
type webhookSettings struct {
	// path is the path the webhook is served at.
	path string
	// secret is the secret Jira signs every delivery with. Only the webhook needs it, so it is
	// checked when the webhook is set up, not when the source is built.
	secret credential
	// recomputeDelay is how long the changes of a project are gathered before its signals and
	// hours are recomputed.
	recomputeDelay time.Duration
}

// hoursSettings configures the monthly worklog totals of the worklogTotal data type.
type hoursSettings struct {
	// enabled tells whether worklogs are read at all: when false, the worklogTotal data type is
	// never read, even when a mapping selects it.
	enabled bool
	// timeZone is the IANA time zone the months are cut in. When empty, the time zone the
	// server reports is used.
	timeZone string
	// closeDay is the last day of a month on which the previous month is still recomputed.
	closeDay int
	// categories maps the name of a category to the JQL selecting its work items, placeholders
	// included, used when a mapping does not choose its own.
	categories map[string]string
}

// issueSettings is the default work item selection of the issue data type.
type issueSettings struct {
	// jql selects the work items of a project, placeholders included.
	jql string
	// fields lists the fields read besides the fixed ones, by id or by name.
	fields []string
}

// retrySettings configures the retries of the requests Jira refuses because of rate limiting.
type retrySettings struct {
	// maxAttempts is the number of attempts of one request, the first one included.
	maxAttempts int
	// maxWait is the longest Retry-After the client waits for: a longer one stops the work
	// with ErrRateLimited.
	maxWait time.Duration
}

// newSettings returns the settings for the projects with projectKeys of the site at siteURL read
// with auth, with the default gateway, limits, definitions and work item selection.
func newSettings(siteURL string, auth authSettings, projectKeys ...string) settings {
	return settings{
		siteURL:        siteURL,
		gatewayURL:     defaultGatewayURL,
		auth:           auth,
		httpTimeout:    defaultHTTPTimeout,
		pageSize:       defaultPageSize,
		maxConcurrency: defaultMaxConcurrency,
		retry: retrySettings{
			maxAttempts: defaultRetryMaxAttempts,
			maxWait:     defaultRetryMaxWait,
		},
		projectKeys: projectKeys,
		definitions: maps.Clone(defaultDefinitions),
		issues:      issueSettings{jql: defaultIssuesJQL},
		priorities:  slices.Clone(defaultPriorities),
		slaDays:     map[string]int{},
		hours:       hoursSettings{closeDay: defaultHoursCloseDay, categories: map[string]string{}},
		webhook:     webhookSettings{path: defaultWebhookPath, recomputeDelay: defaultRecomputeDelay},
	}
}

// validate reports the first invalid value of s. The errors never contain a URL or a credential:
// a URL could carry credentials.
func (s settings) validate() error {
	if err := validateURL("site URL", s.siteURL); err != nil {
		return err
	}
	if err := s.auth.validate(); err != nil {
		return err
	}
	if s.auth.method == authMethodScopedToken {
		if err := validateURL("gateway URL", s.gatewayURL); err != nil {
			return err
		}
	}

	switch {
	case s.httpTimeout <= 0:
		return fmt.Errorf("%w: the HTTP timeout must be positive", ErrInvalidSettings)
	case s.pageSize < 1:
		return fmt.Errorf("%w: the page size must be at least 1", ErrInvalidSettings)
	case s.maxConcurrency < 1:
		return fmt.Errorf("%w: the maximum concurrency must be at least 1", ErrInvalidSettings)
	case s.retry.maxAttempts < 1:
		return fmt.Errorf("%w: the maximum number of attempts must be at least 1", ErrInvalidSettings)
	case s.retry.maxWait < 0:
		return fmt.Errorf("%w: the maximum retry wait must not be negative", ErrInvalidSettings)
	case !strings.HasPrefix(s.webhook.path, "/"):
		return fmt.Errorf("%w: the webhook path must start with /", ErrInvalidSettings)
	case s.webhook.recomputeDelay <= 0:
		return fmt.Errorf("%w: the recompute delay must be positive", ErrInvalidSettings)
	}

	if err := validateProjectKeys(s.projectKeys, s.allProjects); err != nil {
		return err
	}
	if err := validateDefinitions(s.definitions); err != nil {
		return err
	}
	if err := validatePriorities(s.priorities, s.slaDays); err != nil {
		return err
	}
	return s.hours.validate()
}

// validate checks the hours settings when hours are enabled: they are not used otherwise. The
// errors never contain a time zone or a query.
func (h hoursSettings) validate() error {
	if !h.enabled {
		return nil
	}

	if h.closeDay < 1 || h.closeDay > maxHoursCloseDay {
		return fmt.Errorf("%w: the hours close day must be between 1 and %d", ErrInvalidSettings, maxHoursCloseDay)
	}
	if h.timeZone != "" {
		if _, err := time.LoadLocation(h.timeZone); err != nil {
			return fmt.Errorf("%w: the hours time zone is not a known IANA time zone", ErrInvalidSettings)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(h.categories)) {
		switch {
		case name == "":
			return fmt.Errorf("%w: an hours category has an empty name", ErrInvalidSettings)
		case !metricNamePattern.MatchString(name):
			return fmt.Errorf("%w: the name of hours category %s must start with a lowercase letter and hold only letters and digits", ErrInvalidSettings, name)
		case strings.TrimSpace(h.categories[name]) == "":
			return fmt.Errorf("%w: hours category %s has an empty query", ErrInvalidSettings, name)
		}
	}
	return nil
}

// validatePriorities checks that no priority name is empty and that every service level
// threshold is at least one day.
func validatePriorities(priorities []string, slaDays map[string]int) error {
	if slices.Contains(priorities, "") {
		return fmt.Errorf("%w: a priority name is empty", ErrInvalidSettings)
	}
	for _, priority := range slices.Sorted(maps.Keys(slaDays)) {
		switch {
		case priority == "":
			return fmt.Errorf("%w: a service level threshold has an empty priority name", ErrInvalidSettings)
		case slaDays[priority] < 1:
			return fmt.Errorf("%w: the service level threshold of priority %s must be at least one day", ErrInvalidSettings, priority)
		}
	}
	return nil
}

// validateProjectKeys checks that keys names at least one project and no empty key, or, when
// every project is read, that it names none.
func validateProjectKeys(keys []string, allProjects bool) error {
	if allProjects {
		if len(keys) > 0 {
			return fmt.Errorf("%w: no project key may be configured when every project is read", ErrInvalidSettings)
		}
		return nil
	}
	if len(keys) == 0 {
		return fmt.Errorf("%w: no project key is configured", ErrInvalidSettings)
	}
	if slices.Contains(keys, "") {
		return fmt.Errorf("%w: a project key is empty", ErrInvalidSettings)
	}
	return nil
}

// validateDefinitions checks the name of every definition and that every fragment is not empty
// and holds no placeholder. The errors name the definition, never its fragment.
func validateDefinitions(definitions map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(definitions)) {
		fragment := definitions[name]
		switch {
		case !definitionNamePattern.MatchString(name):
			return fmt.Errorf("%w: a definition name is not made of letters and digits", ErrInvalidSettings)
		case strings.TrimSpace(fragment) == "":
			return fmt.Errorf("%w: definition %s is empty", ErrInvalidSettings, name)
		case strings.Contains(fragment, placeholderStart):
			return fmt.Errorf("%w: definition %s holds a placeholder", ErrInvalidSettings, name)
		}
	}
	return nil
}

// validateURL checks that rawURL, the URL described by name, is an absolute http or https URL
// without credentials, query or fragment.
func validateURL(name, rawURL string) error {
	if problem := urlProblem(rawURL); problem != "" {
		return fmt.Errorf("%w: the %s %s", ErrInvalidSettings, name, problem)
	}
	return nil
}

// urlProblem describes what keeps rawURL from being the URL of a site or of the gateway, or
// returns an empty string when it can be one. The description never contains the URL: it could
// carry credentials.
func urlProblem(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "is not a valid URL"
	}

	switch {
	case parsed.User != nil:
		return "must not carry credentials"
	case !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https"):
		return "must use http or https"
	case parsed.Host == "":
		return "has no host"
	case parsed.RawQuery != "" || parsed.ForceQuery:
		return "must not have a query"
	case parsed.Fragment != "":
		return "must not have a fragment"
	}

	return ""
}

// apiRoot returns the root URL of the REST API: under the site URL for authMethodAPIToken, under
// the path of the site on the gateway for authMethodScopedToken.
func (s settings) apiRoot() string {
	if s.auth.method == authMethodScopedToken {
		return strings.TrimRight(s.gatewayURL, "/") + gatewayJiraPath + url.PathEscape(s.auth.cloudID) + apiRootPath
	}
	return strings.TrimRight(s.siteURL, "/") + apiRootPath
}

// credential holds a secret or personal value, like a token or an email. It prints as [redacted]
// under every fmt verb and in JSON, so the value cannot reach a log line or an error by accident;
// only reveal returns it. The value is kept behind a pointer so that printing a struct holding a
// credential in an unexported field, which fmt does without calling its methods, shows an address
// instead of the value.
type credential struct {
	value *string
}

// newCredential returns a credential holding value.
func newCredential(value string) credential {
	return credential{value: &value}
}

// reveal returns the secret value.
func (c credential) reveal() string {
	if c.value == nil {
		return ""
	}
	return *c.value
}

// UnmarshalText implements encoding.TextUnmarshaler, so a credential is read straight from its
// environment variable. Surrounding whitespace, like the trailing newline of a value read from a
// file, is dropped.
func (c *credential) UnmarshalText(text []byte) error {
	*c = newCredential(strings.TrimSpace(string(text)))
	return nil
}

// isEmpty reports whether the credential holds no value.
func (c credential) isEmpty() bool {
	return c.reveal() == ""
}

// String implements fmt.Stringer.
func (credential) String() string {
	return redactedText
}

// GoString implements fmt.GoStringer.
func (credential) GoString() string {
	return redactedText
}

// Format implements fmt.Formatter, so that every verb prints the redacted text.
func (credential) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, redactedText)
}

// MarshalJSON implements json.Marshaler.
func (credential) MarshalJSON() ([]byte, error) {
	return []byte(`"` + redactedText + `"`), nil
}
