// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"fmt"
	"maps"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mia-platform/ibdm/internal/settings"
)

const (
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

	// allProjectsValue, as the only project key, selects every project the account may browse.
	allProjectsValue = "*"

	// siteURLScheme is the only scheme a Jira Cloud site is served with.
	siteURLScheme = "https"
	// loopbackScheme is the scheme also accepted for a site on a loopback address, such as a
	// local test server: requests to it never leave the machine.
	loopbackScheme = "http"
)

// JSON Pointers of the fields of the source block in the configuration document, named by
// Validate.
const (
	connectionPath     = "/source/connection"
	authMethodPath     = connectionPath + "/authMethod"
	baseURLPath        = connectionPath + "/parameters/base-url"
	cloudIDPath        = connectionPath + "/parameters/cloud-id"
	emailPath          = connectionPath + "/secrets/email"
	tokenPath          = connectionPath + "/secrets/token"
	projectKeysPath    = "/source/projectKeys"
	definitionsPath    = "/source/definitions"
	prioritiesPath     = "/source/priorities"
	slaDaysPath        = "/source/slaDays"
	issuesJQLPath      = "/source/issues/jql"
	issuesFieldsPath   = "/source/issues/fields"
	hoursTimeZonePath  = "/source/hours/timeZone"
	hoursCloseDayPath  = "/source/hours/closeDay"
	hoursCategoryPath  = "/source/hours/categories"
	httpTimeoutPath    = "/source/httpTimeout"
	pageSizePath       = "/source/pageSize"
	maxConcurrencyPath = "/source/maxConcurrency"
	maxAttemptsPath    = "/source/retry/maxAttempts"
	maxWaitPath        = "/source/retry/maxWait"
	webhookBlockPath   = "/source/webhook"
	webhookPathPath    = webhookBlockPath + "/path"
	webhookSecretPath  = webhookBlockPath + "/secret"
	recomputeDelayPath = webhookBlockPath + "/recomputeDelay"
)

// Messages of the errors returned by Validate. They never quote a value of the configuration.
const (
	msgRequired         = "required"
	msgRequiredInRun    = "required in run mode"
	msgNotAllowed       = "not allowed"
	msgNotEmpty         = "must not be empty"
	msgUnknownMethod    = "must be one of " + AuthMethodAPIToken + " or " + AuthMethodScopedToken
	msgInvalidURL       = "not a valid URL"
	msgURLScheme        = "must use the https scheme, or http for a loopback IP address"
	msgURLHost          = "must include a host"
	msgURLUser          = "must not include user information"
	msgURLQuery         = "must not include a query or a fragment"
	msgEmailColon       = "must not contain a colon"
	msgCloudID          = "must be a UUID"
	msgAllProjects      = "* selects every project and must be the only key"
	msgProjectKey       = "must be a project key: an uppercase letter followed by uppercase letters, digits or underscores"
	msgDuplicateKey     = "must not repeat an earlier key"
	msgDefinitionNames  = "every name must start with a letter and hold only letters and digits"
	msgPlaceholder      = "must not hold a placeholder: definitions cannot use them"
	msgPriorityNames    = "every priority name must not be empty"
	msgAtLeastOneDay    = "must be at least 1"
	msgCategoryNames    = "every name must start with a lowercase letter and hold only letters and digits"
	msgTimeZone         = "must be an IANA time zone"
	msgPositiveDuration = "must be a positive duration"
	msgNotNegative      = "must not be negative"
	msgWebhookPath      = "must start with /"
	msgRecomputeDelay   = "must be between 5s and 15m"
)

// projectKeyPattern is the form of a Jira project key.
var projectKeyPattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// pointerEscaper escapes a key of an object as a token of a JSON Pointer.
var pointerEscaper = strings.NewReplacer("~", "~0", "/", "~1")

// validateConnection checks the authentication method, the site URL, and the parameters and
// secrets of the method.
func (c Config) validateConnection() []error {
	var errs []error
	parameters := c.Connection.Parameters
	secrets := c.Connection.Secrets

	switch c.Connection.AuthMethod {
	case AuthMethodAPIToken:
		if parameters.CloudID != "" {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, cloudIDPath, msgNotAllowed))
		}
		switch email := secrets.Email.Read(); {
		case email == "":
			errs = append(errs, fieldError(settings.ErrMissingSetting, emailPath, msgRequired))
		case strings.Contains(email, emailSeparator):
			errs = append(errs, fieldError(settings.ErrInvalidSetting, emailPath, msgEmailColon))
		}
	case AuthMethodScopedToken:
		switch {
		case parameters.CloudID == "":
			errs = append(errs, fieldError(settings.ErrMissingSetting, cloudIDPath, msgRequired))
		case !cloudIDPattern.MatchString(parameters.CloudID):
			errs = append(errs, fieldError(settings.ErrInvalidSetting, cloudIDPath, msgCloudID))
		}
		if !secrets.Email.IsZero() {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, emailPath, msgNotAllowed))
		}
	default:
		errs = append(errs, fieldError(settings.ErrInvalidSetting, authMethodPath, msgUnknownMethod))
	}

	if secrets.Token.Read() == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, tokenPath, msgRequired))
	}
	if parameters.BaseURL == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, baseURLPath, msgRequired))
	} else if message := siteURLProblem(parameters.BaseURL); message != "" {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, baseURLPath, message))
	}
	return errs
}

// checkProjectKeys checks that keys is * alone, or a list of project keys each listed once.
// The errors give the position of a wrong key, never the key.
func checkProjectKeys(keys []string) []error {
	if len(keys) == 0 {
		return []error{fieldError(settings.ErrMissingSetting, projectKeysPath, msgRequired)}
	}
	if isAllProjects(keys) {
		return nil
	}

	var errs []error
	for i, key := range keys {
		path := projectKeysPath + "/" + strconv.Itoa(i)
		switch {
		case key == allProjectsValue:
			errs = append(errs, fieldError(settings.ErrInvalidSetting, path, msgAllProjects))
		case !projectKeyPattern.MatchString(key):
			errs = append(errs, fieldError(settings.ErrInvalidSetting, path, msgProjectKey))
		case slices.Contains(keys[:i], key):
			errs = append(errs, fieldError(settings.ErrInvalidSetting, path, msgDuplicateKey))
		}
	}
	return errs
}

// checkDefinitions checks the name of every definition and that its fragment is not blank
// and holds no placeholder. A wrong name is reported on the whole object, so that the error does
// not quote it.
func checkDefinitions(definitions map[string]string) []error {
	var errs []error
	badName := false
	for _, name := range slices.Sorted(maps.Keys(definitions)) {
		fragment := definitions[name]
		switch {
		case !definitionNamePattern.MatchString(name):
			badName = true
		case strings.TrimSpace(fragment) == "":
			errs = append(errs, fieldError(settings.ErrInvalidSetting, keyPath(definitionsPath, name), msgNotEmpty))
		case strings.Contains(fragment, placeholderStart):
			errs = append(errs, fieldError(settings.ErrInvalidSetting, keyPath(definitionsPath, name), msgPlaceholder))
		}
	}
	if badName {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, definitionsPath, msgDefinitionNames))
	}
	return errs
}

// checkPriorities checks that there is at least one priority and that none is blank.
func checkPriorities(priorities []string) []error {
	if len(priorities) == 0 {
		return []error{fieldError(settings.ErrMissingSetting, prioritiesPath, msgRequired)}
	}
	return validateList(prioritiesPath, priorities)
}

// checkSLADays checks that no priority name is blank and that every threshold is at least
// one day.
func checkSLADays(slaDays map[string]int) []error {
	var errs []error
	blankName := false
	for _, priority := range slices.Sorted(maps.Keys(slaDays)) {
		switch {
		case strings.TrimSpace(priority) == "":
			blankName = true
		case slaDays[priority] < 1:
			errs = append(errs, fieldError(settings.ErrInvalidSetting, keyPath(slaDaysPath, priority), msgAtLeastOneDay))
		}
	}
	if blankName {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, slaDaysPath, msgPriorityNames))
	}
	return errs
}

// validate checks that the query is not blank and that no field is blank.
func (i IssuesConfig) validate() []error {
	var errs []error
	if strings.TrimSpace(i.JQL) == "" {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, issuesJQLPath, msgNotEmpty))
	}
	return append(errs, validateList(issuesFieldsPath, i.Fields)...)
}

// validate checks the time zone, the close day and the categories, even when hours are
// disabled: a wrong value is a mistake either way. A wrong category name is reported on the
// whole object, so that the error does not quote it.
func (h HoursConfig) validate() []error {
	var errs []error
	if h.TimeZone != "" {
		if _, err := time.LoadLocation(h.TimeZone); err != nil || h.TimeZone == localTimeZone {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, hoursTimeZonePath, msgTimeZone))
		}
	}
	if h.CloseDay < 1 || h.CloseDay > maxHoursCloseDay {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, hoursCloseDayPath, betweenOneAnd(maxHoursCloseDay)))
	}

	badName := false
	for _, name := range slices.Sorted(maps.Keys(h.Categories)) {
		switch {
		case !metricNamePattern.MatchString(name):
			badName = true
		case strings.TrimSpace(h.Categories[name]) == "":
			errs = append(errs, fieldError(settings.ErrInvalidSetting, keyPath(hoursCategoryPath, name), msgNotEmpty))
		}
	}
	if badName {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, hoursCategoryPath, msgCategoryNames))
	}
	return errs
}

// validateLimits checks the HTTP timeout, the page size, the concurrency and the retries.
func (c Config) validateLimits() []error {
	var errs []error
	if c.HTTPTimeout.Std() <= 0 {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, httpTimeoutPath, msgPositiveDuration))
	}
	if c.PageSize < 1 || c.PageSize > maxPageSize {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, pageSizePath, betweenOneAnd(maxPageSize)))
	}
	if c.MaxConcurrency < 1 || c.MaxConcurrency > maxMaxConcurrency {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, maxConcurrencyPath, betweenOneAnd(maxMaxConcurrency)))
	}
	if c.Retry.MaxAttempts < 1 || c.Retry.MaxAttempts > maxRetryMaxAttempts {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, maxAttemptsPath, betweenOneAnd(maxRetryMaxAttempts)))
	}
	if c.Retry.MaxWait.Std() < 0 {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, maxWaitPath, msgNotNegative))
	}
	return errs
}

// validate checks the path and the recompute delay of the webhook. The secret is checked by
// Validate, in run mode only.
func (w WebhookConfig) validate() []error {
	var errs []error
	if !strings.HasPrefix(w.Path, "/") {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, webhookPathPath, msgWebhookPath))
	}
	if delay := w.RecomputeDelay.Std(); delay < minRecomputeDelay || delay > maxRecomputeDelay {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, recomputeDelayPath, msgRecomputeDelay))
	}
	return errs
}

// validateList reports every blank item of the list at path.
func validateList(path string, items []string) []error {
	var errs []error
	for i, item := range items {
		if strings.TrimSpace(item) == "" {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, path+"/"+strconv.Itoa(i), msgNotEmpty))
		}
	}
	return errs
}

// webhookSecretError returns the error of a webhook without a secret, in run mode.
func webhookSecretError() error {
	return fieldError(settings.ErrMissingSetting, webhookSecretPath, msgRequiredInRun)
}

// siteURLProblem returns what keeps rawURL from being the URL of a Jira Cloud site, or the empty
// string. The site must be served over https; plain http is accepted for a loopback IP address
// only, such as a local test server. The message never contains the URL: it could carry
// credentials.
func siteURLProblem(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	switch {
	case err != nil:
		return msgInvalidURL
	case !strings.EqualFold(parsed.Scheme, siteURLScheme) && !isLoopbackHTTP(parsed):
		return msgURLScheme
	case parsed.Host == "":
		return msgURLHost
	case parsed.User != nil:
		return msgURLUser
	case parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "":
		return msgURLQuery
	}
	return ""
}

// isLoopbackHTTP reports whether u is a plain HTTP URL whose host is a loopback IP address.
func isLoopbackHTTP(u *url.URL) bool {
	if !strings.EqualFold(u.Scheme, loopbackScheme) {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && ip.IsLoopback()
}

// betweenOneAnd returns the message of a whole number outside the bounds 1 and highest.
func betweenOneAnd(highest int) string {
	return fmt.Sprintf("must be between 1 and %d", highest)
}

// keyPath returns the JSON Pointer of the field key of the object at path.
func keyPath(path, key string) string {
	return path + "/" + pointerEscaper.Replace(key)
}

// fieldError returns an error matching sentinel about the field at path.
func fieldError(sentinel error, path, message string) error {
	return fmt.Errorf("%w: %w", sentinel, settings.FieldError{Path: path, Message: message})
}
