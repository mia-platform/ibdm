// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
)

var (
	// ErrMissingEnvVariable reports missing mandatory environment variables.
	ErrMissingEnvVariable = errors.New("missing environment variable")
	// ErrInvalidEnvVariable reports malformed environment variable values.
	ErrInvalidEnvVariable = errors.New("invalid environment value")
)

const (
	urlEnvName              = "JIRA_URL"
	emailEnvName            = "JIRA_EMAIL"
	tokenEnvName            = "JIRA_TOKEN"
	projectKeysEnvName      = "JIRA_PROJECT_KEYS"
	definitionsEnvName      = "JIRA_DEFINITIONS"
	prioritiesEnvName       = "JIRA_PRIORITIES"
	slaDaysEnvName          = "JIRA_SLA_DAYS"
	issuesJQLEnvName        = "JIRA_ISSUES_JQL"
	issuesFieldsEnvName     = "JIRA_ISSUES_FIELDS"
	hoursTimeZoneEnvName    = "JIRA_HOURS_TIME_ZONE"
	hoursCloseDayEnvName    = "JIRA_HOURS_CLOSE_DAY"
	hoursCategoriesEnvName  = "JIRA_HOURS_CATEGORIES"
	webhookPathEnvName      = "JIRA_WEBHOOK_PATH"
	webhookSecretEnvName    = "JIRA_WEBHOOK_SECRET" //nolint:gosec // a variable name, not a credential
	recomputeDelayEnvName   = "JIRA_WEBHOOK_RECOMPUTE_DELAY"
	httpTimeoutEnvName      = "JIRA_HTTP_TIMEOUT"
	pageSizeEnvName         = "JIRA_PAGE_SIZE"
	maxConcurrencyEnvName   = "JIRA_MAX_CONCURRENCY"
	retryMaxAttemptsEnvName = "JIRA_RETRY_MAX_ATTEMPTS"
	retryMaxWaitEnvName     = "JIRA_RETRY_MAX_WAIT"

	// maxPageSize is the largest page size a listing may ask for: the largest page Jira serves.
	maxPageSize = idPageSize
	// maxMaxConcurrency is the largest number of requests that may be in flight at once.
	maxMaxConcurrency = 16
	// maxRetryMaxAttempts is the largest number of attempts of one request.
	maxRetryMaxAttempts = 10
	// minRecomputeDelay is the shortest recompute delay: shorter delays recompute before the
	// search index of the site has caught up with the change.
	minRecomputeDelay = 5 * time.Second
	// maxRecomputeDelay is the longest recompute delay.
	maxRecomputeDelay = 15 * time.Minute

	// localTimeZone is the name time.LoadLocation accepts for the time zone of the machine,
	// which is not an IANA time zone.
	localTimeZone = "Local"

	// allProjectsValue, as the only value of JIRA_PROJECT_KEYS, selects every project the
	// account may browse.
	allProjectsValue = "*"
)

// projectKeyPattern is the form of a Jira project key.
var projectKeyPattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// config holds the environment-driven Jira settings. The email, the token and the webhook secret
// are read straight into credentials, so their values never sit in a plain string. The three variables
// holding JQL by name are JSON objects, decoded by resolve: JQL contains commas, colons and quotes
// that a list syntax could not carry.
type config struct {
	URL         string     `env:"JIRA_URL"`
	AuthMethod  string     `env:"JIRA_AUTH_METHOD"  envDefault:"api-token"`
	Email       credential `env:"JIRA_EMAIL"`
	CloudID     string     `env:"JIRA_CLOUD_ID"`
	Token       credential `env:"JIRA_TOKEN"`
	ProjectKeys []string   `env:"JIRA_PROJECT_KEYS" envSeparator:","`

	Definitions string   `env:"JIRA_DEFINITIONS"`
	Priorities  []string `env:"JIRA_PRIORITIES"   envDefault:"Highest,High,Medium,Low,Lowest" envSeparator:","`
	SLADays     string   `env:"JIRA_SLA_DAYS"`

	IssuesJQL    string   `env:"JIRA_ISSUES_JQL"    envDefault:"issuetype = Story"`
	IssuesFields []string `env:"JIRA_ISSUES_FIELDS" envSeparator:","`

	HoursEnabled    bool   `env:"JIRA_HOURS_ENABLED"    envDefault:"false"`
	HoursTimeZone   string `env:"JIRA_HOURS_TIME_ZONE"`
	HoursCloseDay   int    `env:"JIRA_HOURS_CLOSE_DAY"  envDefault:"5"`
	HoursCategories string `env:"JIRA_HOURS_CATEGORIES"`

	WebhookPath    string        `env:"JIRA_WEBHOOK_PATH"            envDefault:"/jira/webhook"`
	WebhookSecret  credential    `env:"JIRA_WEBHOOK_SECRET"`
	RecomputeDelay time.Duration `env:"JIRA_WEBHOOK_RECOMPUTE_DELAY" envDefault:"60s"`

	HTTPTimeout      time.Duration `env:"JIRA_HTTP_TIMEOUT"       envDefault:"30s"`
	PageSize         int           `env:"JIRA_PAGE_SIZE"          envDefault:"100"`
	MaxConcurrency   int           `env:"JIRA_MAX_CONCURRENCY"    envDefault:"4"`
	RetryMaxAttempts int           `env:"JIRA_RETRY_MAX_ATTEMPTS" envDefault:"5"`
	RetryMaxWait     time.Duration `env:"JIRA_RETRY_MAX_WAIT"     envDefault:"60s"`
}

// loadSettingsFromEnv reads the JIRA_* environment variables and resolves them into settings.
func loadSettingsFromEnv() (settings, error) {
	cfg, err := loadConfigFromEnv()
	if err != nil {
		return settings{}, err
	}
	return cfg.resolve()
}

// loadConfigFromEnv parses the JIRA_* environment variables into a config. A value that does not
// parse is reported by the name of its variable alone: the parser's own error quotes the value.
func loadConfigFromEnv() (config, error) {
	cfg, err := env.ParseAs[config]()
	if err != nil {
		return config{}, parseError(err)
	}
	return cfg, nil
}

// parseError turns an error of the environment parser into one naming the variables whose value
// does not parse, without their values.
func parseError(err error) error {
	configType := reflect.TypeFor[config]()
	names := make([]string, 0)
	var aggregate env.AggregateError
	if errors.As(err, &aggregate) {
		for _, member := range aggregate.Errors {
			var fieldErr env.ParseError
			if !errors.As(member, &fieldErr) {
				continue
			}
			if field, ok := configType.FieldByName(fieldErr.Name); ok {
				name, _, _ := strings.Cut(field.Tag.Get("env"), ",")
				names = append(names, name)
			}
		}
	}

	if len(names) == 0 {
		return fmt.Errorf("%w: the JIRA_* environment variables cannot be read", ErrInvalidEnvVariable)
	}
	return fmt.Errorf("%w: %s cannot be parsed", ErrInvalidEnvVariable, strings.Join(names, ", "))
}

// resolve checks every value of c against its bounds and returns the settings it describes. The
// errors name the variable and never its value. The webhook secret is not required here: only the
// webhook needs it, and it checks it when it is set up.
func (c config) resolve() (settings, error) {
	method, err := c.authMethod()
	if err != nil {
		return settings{}, err
	}
	if err := c.checkRequired(method); err != nil {
		return settings{}, err
	}
	auth, err := c.auth(method)
	if err != nil {
		return settings{}, err
	}
	siteURL := strings.TrimSpace(c.URL)
	if problem := siteURLProblem(siteURL); problem != "" {
		return settings{}, fmt.Errorf("%w: %s: %s", ErrInvalidEnvVariable, urlEnvName, problem)
	}

	projectKeys, allProjects, err := parseProjectKeys(c.ProjectKeys)
	if err != nil {
		return settings{}, err
	}
	if err := c.checkLimits(); err != nil {
		return settings{}, err
	}

	s := newSettings(siteURL, auth, projectKeys...)
	s.allProjects = allProjects
	s.httpTimeout = c.HTTPTimeout
	s.pageSize = c.PageSize
	s.maxConcurrency = c.MaxConcurrency
	s.retry = retrySettings{maxAttempts: c.RetryMaxAttempts, maxWait: c.RetryMaxWait}
	s.webhook = webhookSettings{path: c.WebhookPath, secret: c.WebhookSecret, recomputeDelay: c.RecomputeDelay}

	if s.definitions, err = c.definitions(); err != nil {
		return settings{}, err
	}
	if s.priorities, err = cleanList(prioritiesEnvName, c.Priorities); err != nil {
		return settings{}, err
	}
	if s.slaDays, err = parseSLADays(c.SLADays); err != nil {
		return settings{}, err
	}
	if s.issues, err = c.issues(); err != nil {
		return settings{}, err
	}
	if s.hours, err = c.hours(); err != nil {
		return settings{}, err
	}

	return s, nil
}

// checkRequired reports every variable that is not set and that every configuration, or the
// authentication method, requires.
func (c config) checkRequired(method authMethod) error {
	missing := make([]string, 0)
	if strings.TrimSpace(c.URL) == "" {
		missing = append(missing, urlEnvName)
	}
	missing = append(missing, c.missingAuth(method)...)
	if c.Token.isEmpty() {
		missing = append(missing, tokenEnvName)
	}
	if !slices.ContainsFunc(c.ProjectKeys, func(key string) bool { return strings.TrimSpace(key) != "" }) {
		missing = append(missing, projectKeysEnvName)
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: %s", ErrMissingEnvVariable, strings.Join(missing, ", "))
	}
	return nil
}

// checkLimits checks the numeric and duration values against their bounds.
func (c config) checkLimits() error {
	switch {
	case c.HTTPTimeout <= 0:
		return fmt.Errorf("%w: %s must be a positive duration", ErrInvalidEnvVariable, httpTimeoutEnvName)
	case c.PageSize < 1 || c.PageSize > maxPageSize:
		return fmt.Errorf("%w: %s must be between 1 and %d", ErrInvalidEnvVariable, pageSizeEnvName, maxPageSize)
	case c.MaxConcurrency < 1 || c.MaxConcurrency > maxMaxConcurrency:
		return fmt.Errorf("%w: %s must be between 1 and %d", ErrInvalidEnvVariable, maxConcurrencyEnvName, maxMaxConcurrency)
	case c.RetryMaxAttempts < 1 || c.RetryMaxAttempts > maxRetryMaxAttempts:
		return fmt.Errorf("%w: %s must be between 1 and %d", ErrInvalidEnvVariable, retryMaxAttemptsEnvName, maxRetryMaxAttempts)
	case c.RetryMaxWait < 0:
		return fmt.Errorf("%w: %s must not be negative", ErrInvalidEnvVariable, retryMaxWaitEnvName)
	case c.RecomputeDelay < minRecomputeDelay || c.RecomputeDelay > maxRecomputeDelay:
		return fmt.Errorf("%w: %s must be between %s and %s", ErrInvalidEnvVariable, recomputeDelayEnvName, minRecomputeDelay, maxRecomputeDelay)
	case !strings.HasPrefix(c.WebhookPath, "/"):
		return fmt.Errorf("%w: %s must start with /", ErrInvalidEnvVariable, webhookPathEnvName)
	case c.HoursCloseDay < 1 || c.HoursCloseDay > maxHoursCloseDay:
		return fmt.Errorf("%w: %s must be between 1 and %d", ErrInvalidEnvVariable, hoursCloseDayEnvName, maxHoursCloseDay)
	}
	return nil
}

// definitions returns the default definitions with those of JIRA_DEFINITIONS merged over them.
func (c config) definitions() (map[string]string, error) {
	configured, err := parseJQLMap(definitionsEnvName, c.Definitions)
	if err != nil {
		return nil, err
	}

	for _, name := range slices.Sorted(maps.Keys(configured)) {
		fragment := configured[name]
		switch {
		case !definitionNamePattern.MatchString(name):
			return nil, fmt.Errorf("%w: %s: every definition name must start with a letter and hold only letters and digits", ErrInvalidEnvVariable, definitionsEnvName)
		case strings.TrimSpace(fragment) == "":
			return nil, fmt.Errorf("%w: %s: definition %s has an empty query", ErrInvalidEnvVariable, definitionsEnvName, name)
		case strings.Contains(fragment, placeholderStart):
			return nil, fmt.Errorf("%w: %s: definition %s holds a placeholder, which definitions cannot use", ErrInvalidEnvVariable, definitionsEnvName, name)
		}
	}

	definitions := maps.Clone(defaultDefinitions)
	maps.Copy(definitions, configured)
	return definitions, nil
}

// issues returns the default work item selection of the issue data type.
func (c config) issues() (issueSettings, error) {
	if strings.TrimSpace(c.IssuesJQL) == "" {
		return issueSettings{}, fmt.Errorf("%w: %s must not be blank", ErrInvalidEnvVariable, issuesJQLEnvName)
	}

	fields, err := cleanList(issuesFieldsEnvName, c.IssuesFields)
	if err != nil {
		return issueSettings{}, err
	}
	return issueSettings{jql: c.IssuesJQL, fields: fields}, nil
}

// hours returns the settings of the worklogTotal data type. The time zone and the close day are
// checked even when hours are disabled: a wrong value is a mistake either way.
func (c config) hours() (hoursSettings, error) {
	timeZone := strings.TrimSpace(c.HoursTimeZone)
	if timeZone != "" {
		if _, err := time.LoadLocation(timeZone); err != nil || timeZone == localTimeZone {
			return hoursSettings{}, fmt.Errorf("%w: %s must be an IANA time zone", ErrInvalidEnvVariable, hoursTimeZoneEnvName)
		}
	}

	categories, err := parseJQLMap(hoursCategoriesEnvName, c.HoursCategories)
	if err != nil {
		return hoursSettings{}, err
	}
	for _, name := range slices.Sorted(maps.Keys(categories)) {
		switch {
		case !metricNamePattern.MatchString(name):
			return hoursSettings{}, fmt.Errorf("%w: %s: every category name must start with a lowercase letter and hold only letters and digits", ErrInvalidEnvVariable, hoursCategoriesEnvName)
		case strings.TrimSpace(categories[name]) == "":
			return hoursSettings{}, fmt.Errorf("%w: %s: category %s has an empty query", ErrInvalidEnvVariable, hoursCategoriesEnvName, name)
		}
	}

	return hoursSettings{
		enabled:    c.HoursEnabled,
		timeZone:   timeZone,
		closeDay:   c.HoursCloseDay,
		categories: categories,
	}, nil
}

// parseProjectKeys trims the keys of JIRA_PROJECT_KEYS and checks their form and that none is
// listed twice. A lone * selects every project the account may browse: it returns no key and
// true. A * listed with keys is an error. The errors give the position of a wrong key, never the
// key.
func parseProjectKeys(raw []string) ([]string, bool, error) {
	if len(raw) == 1 && strings.TrimSpace(raw[0]) == allProjectsValue {
		return nil, true, nil
	}

	keys := make([]string, 0, len(raw))
	for i, value := range raw {
		key := strings.TrimSpace(value)
		if key == allProjectsValue {
			return nil, false, fmt.Errorf("%w: %s: item %d is %s, which selects every project and must be the only value", ErrInvalidEnvVariable, projectKeysEnvName, i+1, allProjectsValue)
		}
		if !projectKeyPattern.MatchString(key) {
			return nil, false, fmt.Errorf("%w: %s: item %d is not a project key: an uppercase letter followed by uppercase letters, digits or underscores", ErrInvalidEnvVariable, projectKeysEnvName, i+1)
		}
		if first := slices.Index(keys, key); first >= 0 {
			return nil, false, fmt.Errorf("%w: %s: items %d and %d are the same project key", ErrInvalidEnvVariable, projectKeysEnvName, first+1, i+1)
		}
		keys = append(keys, key)
	}
	return keys, false, nil
}

// cleanList trims the items of the list held by the variable name. An unset variable gives an
// empty list; an empty item in a list is an error, so a stray comma is not silently ignored.
func cleanList(name string, raw []string) ([]string, error) {
	items := make([]string, 0, len(raw))
	for i, value := range raw {
		item := strings.TrimSpace(value)
		if item == "" {
			return nil, fmt.Errorf("%w: %s: item %d is empty", ErrInvalidEnvVariable, name, i+1)
		}
		items = append(items, item)
	}
	return items, nil
}

// parseJQLMap decodes the JSON object of strings held by the variable name. An unset variable
// gives an empty map. The errors never quote the value: it holds JQL.
func parseJQLMap(name, raw string) (map[string]string, error) {
	values := map[string]string{}
	if err := decodeJSONObject(name, raw, &values, "a string"); err != nil {
		return nil, err
	}
	return values, nil
}

// parseSLADays decodes JIRA_SLA_DAYS, a JSON object mapping a priority name to a number of days
// of at least one.
func parseSLADays(raw string) (map[string]int, error) {
	values := map[string]int{}
	if err := decodeJSONObject(slaDaysEnvName, raw, &values, "a whole number"); err != nil {
		return nil, err
	}

	for _, priority := range slices.Sorted(maps.Keys(values)) {
		switch {
		case strings.TrimSpace(priority) == "":
			return nil, fmt.Errorf("%w: %s: a priority name is empty", ErrInvalidEnvVariable, slaDaysEnvName)
		case values[priority] < 1:
			return nil, fmt.Errorf("%w: %s: every threshold must be at least 1 day", ErrInvalidEnvVariable, slaDaysEnvName)
		}
	}
	return values, nil
}

// decodeJSONObject decodes raw, the value of the variable name, into target when it is set. It
// must be a JSON object whose values are valueKind. The errors never quote the value.
func decodeJSONObject(name, raw string, target any, valueKind string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if !strings.HasPrefix(trimmed, "{") {
		return fmt.Errorf("%w: %s must be a JSON object", ErrInvalidEnvVariable, name)
	}

	if err := json.Unmarshal([]byte(trimmed), target); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			return fmt.Errorf("%w: %s: every value of the JSON object must be %s", ErrInvalidEnvVariable, name, valueKind)
		}
		return fmt.Errorf("%w: %s is not valid JSON", ErrInvalidEnvVariable, name)
	}
	return nil
}
