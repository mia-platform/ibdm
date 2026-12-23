// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// variableTarget is where the setting of an environment variable goes in the configuration
// document.
type variableTarget struct {
	// integration is the source.type the path belongs to; empty for the blocks other than source.
	integration string
	// path is the JSON Pointer of the field in the document.
	path string
	// note describes a conversion between the variable and the field, if any.
	note string
}

// variableTargets maps every environment variable that configured ibdm before the configuration
// document to the field of the document that replaces it. TestEveryVariableHasADocumentTarget
// checks that every field exists.
var variableTargets = map[string]variableTarget{
	// destination
	"MIA_CATALOG_ENDPOINT":         {path: "/destination/endpoint", note: "without the trailing client id, which ibdm appends from auth.clientId"},
	"MIA_CATALOG_CLIENT_ID":        {path: "/destination/auth/clientId"},
	"MIA_CATALOG_CLIENT_SECRET":    {path: "/destination/auth/clientSecret", note: "auth.method clientCredentials"},
	"MIA_CATALOG_PRIVATE_KEY_PATH": {path: "/destination/auth/privateKey", note: "auth.method privateKeyJwt; the key is a secret, usually a file reference"},
	"MIA_CATALOG_AUTH_ENDPOINT":    {path: "/destination/auth/tokenEndpoint", note: "auth.method clientCredentials"},
	"MIA_CATALOG_TOKEN_ENDPOINT":   {path: "/destination/auth/tokenEndpoint", note: "auth.method privateKeyJwt"},
	"MIA_CATALOG_ISSUER":           {path: "/destination/auth/issuer"},
	"MIA_CATALOG_ISSUER_METADATA":  {path: "/destination/auth/issuerMetadata"},
	"MIA_CATALOG_CUSTOM_SCOPE":     {path: "/destination/auth/scope"},
	"CUSTOM_KEY_ID":                {path: "/destination/auth/keyId"},
	"OIDC_DISCOVERY_PATH":          {path: "/destination/auth/discoveryPath"},

	// server
	"HTTP_HOST":               {path: "/server/host"},
	"HTTP_PORT":               {path: "/server/port"},
	"HTTP_MAX_BODY_SIZE":      {path: "/server/maxBodySize"},
	"DISABLE_STARTUP_MESSAGE": {path: "/server/disableStartupMessage"},

	// azure
	"AZURE_SUBSCRIPTION_ID":                {integration: "azure", path: "/source/subscriptionId"},
	"AZURE_EVENT_HUB_CONNECTION_STRING":    {integration: "azure", path: "/source/connections/eventHub/secrets/connection-string", note: "authMethod connection-string"},
	"AZURE_EVENT_HUB_NAMESPACE":            {integration: "azure", path: "/source/connections/eventHub/parameters/namespace", note: "authMethod azure-identity"},
	"AZURE_EVENT_HUB_NAME":                 {integration: "azure", path: "/source/connections/eventHub/parameters/name"},
	"AZURE_EVENT_HUB_CONSUMER_GROUP":       {integration: "azure", path: "/source/eventHub/consumerGroup"},
	"AZURE_STORAGE_BLOB_CONNECTION_STRING": {integration: "azure", path: "/source/connections/checkpointStore/secrets/connection-string", note: "authMethod connection-string"},
	"AZURE_STORAGE_BLOB_ACCOUNT_NAME":      {integration: "azure", path: "/source/connections/checkpointStore/parameters/account-name", note: "authMethod azure-identity"},
	"AZURE_STORAGE_BLOB_CONTAINER_NAME":    {integration: "azure", path: "/source/connections/checkpointStore/parameters/container"},

	// azure-devops
	"AZURE_DEVOPS_ORGANIZATION_URL": {integration: "azure-devops", path: "/source/connection/parameters/organization-url"},
	"AZURE_DEVOPS_PERSONAL_TOKEN":   {integration: "azure-devops", path: "/source/connection/secrets/personal-token"},
	"AZURE_DEVOPS_WEBHOOK_PATH":     {integration: "azure-devops", path: "/source/webhook/path"},
	"AZURE_DEVOPS_WEBHOOK_USER":     {integration: "azure-devops", path: "/source/webhook/user"},
	"AZURE_DEVOPS_WEBHOOK_PASSWORD": {integration: "azure-devops", path: "/source/webhook/password"},

	// bitbucket
	"BITBUCKET_URL":            {integration: "bitbucket", path: "/source/connection/parameters/api-url"},
	"BITBUCKET_ACCESS_TOKEN":   {integration: "bitbucket", path: "/source/connection/secrets/access-token", note: "authMethod access-token"},
	"BITBUCKET_API_USERNAME":   {integration: "bitbucket", path: "/source/connection/parameters/username", note: "authMethod api-token"},
	"BITBUCKET_API_TOKEN":      {integration: "bitbucket", path: "/source/connection/secrets/api-token", note: "authMethod api-token"},
	"BITBUCKET_HTTP_TIMEOUT":   {integration: "bitbucket", path: "/source/httpTimeout"},
	"BITBUCKET_WORKSPACE":      {integration: "bitbucket", path: "/source/workspace"},
	"BITBUCKET_WEBHOOK_SECRET": {integration: "bitbucket", path: "/source/webhook/secret"},
	"BITBUCKET_WEBHOOK_PATH":   {integration: "bitbucket", path: "/source/webhook/path"},

	// console
	"CONSOLE_ENDPOINT":       {integration: "console", path: "/source/connection/parameters/endpoint"},
	"CONSOLE_AUTH_ENDPOINT":  {integration: "console", path: "/source/connection/parameters/auth-endpoint"},
	"CONSOLE_CLIENT_ID":      {integration: "console", path: "/source/connection/parameters/client-id", note: "authMethod client-credentials"},
	"CONSOLE_CLIENT_SECRET":  {integration: "console", path: "/source/connection/secrets/client-secret", note: "authMethod client-credentials"},
	"CONSOLE_WEBHOOK_PATH":   {integration: "console", path: "/source/webhook/path"},
	"CONSOLE_WEBHOOK_SECRET": {integration: "console", path: "/source/webhook/secret"},

	// gcp
	"GOOGLE_CLOUD_SYNC_PARENT":         {integration: "gcp", path: "/source/syncParent"},
	"GOOGLE_CLOUD_PUBSUB_PROJECT":      {integration: "gcp", path: "/source/pubsub/project"},
	"GOOGLE_CLOUD_PUBSUB_SUBSCRIPTION": {integration: "gcp", path: "/source/pubsub/subscription"},

	// github
	"GITHUB_URL":            {integration: "github", path: "/source/connection/parameters/api-url", note: "the API root, as the variable; base-url, the web root, derives it instead"},
	"GITHUB_TOKEN":          {integration: "github", path: "/source/connection/secrets/token"},
	"GITHUB_ORG":            {integration: "github", path: "/source/organization"},
	"GITHUB_HTTP_TIMEOUT":   {integration: "github", path: "/source/httpTimeout"},
	"GITHUB_PAGE_SIZE":      {integration: "github", path: "/source/pageSize"},
	"GITHUB_WEBHOOK_PATH":   {integration: "github", path: "/source/webhook/path"},
	"GITHUB_WEBHOOK_SECRET": {integration: "github", path: "/source/webhook/secret"},

	// gitlab
	"GITLAB_BASE_URL":      {integration: "gitlab", path: "/source/connection/parameters/base-url"},
	"GITLAB_TOKEN":         {integration: "gitlab", path: "/source/connection/secrets/token"},
	"GITLAB_WEBHOOK_PATH":  {integration: "gitlab", path: "/source/webhook/path"},
	"GITLAB_WEBHOOK_TOKEN": {integration: "gitlab", path: "/source/webhook/token"},

	// jenkins
	"JENKINS_URL":          {integration: "jenkins", path: "/source/connection/parameters/url"},
	"JENKINS_USERNAME":     {integration: "jenkins", path: "/source/connection/parameters/username"},
	"JENKINS_API_TOKEN":    {integration: "jenkins", path: "/source/connection/secrets/api-token"},
	"JENKINS_HTTP_TIMEOUT": {integration: "jenkins", path: "/source/httpTimeout"},

	// jira
	"JIRA_URL":                     {integration: "jira", path: "/source/connection/parameters/base-url"},
	"JIRA_AUTH_METHOD":             {integration: "jira", path: "/source/connection/authMethod", note: "required; the variable defaulted to api-token"},
	"JIRA_EMAIL":                   {integration: "jira", path: "/source/connection/secrets/email", note: "authMethod api-token"},
	"JIRA_CLOUD_ID":                {integration: "jira", path: "/source/connection/parameters/cloud-id", note: "authMethod scoped-token"},
	"JIRA_TOKEN":                   {integration: "jira", path: "/source/connection/secrets/token"},
	"JIRA_PROJECT_KEYS":            {integration: "jira", path: "/source/projectKeys", note: "an array instead of a comma-separated list"},
	"JIRA_DEFINITIONS":             {integration: "jira", path: "/source/definitions", note: "an object instead of a JSON object in a string"},
	"JIRA_PRIORITIES":              {integration: "jira", path: "/source/priorities", note: "an array instead of a comma-separated list"},
	"JIRA_SLA_DAYS":                {integration: "jira", path: "/source/slaDays", note: "an object instead of a JSON object in a string"},
	"JIRA_ISSUES_JQL":              {integration: "jira", path: "/source/issues/jql"},
	"JIRA_ISSUES_FIELDS":           {integration: "jira", path: "/source/issues/fields", note: "an array instead of a comma-separated list"},
	"JIRA_HOURS_ENABLED":           {integration: "jira", path: "/source/hours/enabled"},
	"JIRA_HOURS_TIME_ZONE":         {integration: "jira", path: "/source/hours/timeZone"},
	"JIRA_HOURS_CLOSE_DAY":         {integration: "jira", path: "/source/hours/closeDay"},
	"JIRA_HOURS_CATEGORIES":        {integration: "jira", path: "/source/hours/categories", note: "an object instead of a JSON object in a string"},
	"JIRA_WEBHOOK_PATH":            {integration: "jira", path: "/source/webhook/path"},
	"JIRA_WEBHOOK_SECRET":          {integration: "jira", path: "/source/webhook/secret"},
	"JIRA_WEBHOOK_RECOMPUTE_DELAY": {integration: "jira", path: "/source/webhook/recomputeDelay"},
	"JIRA_HTTP_TIMEOUT":            {integration: "jira", path: "/source/httpTimeout"},
	"JIRA_PAGE_SIZE":               {integration: "jira", path: "/source/pageSize"},
	"JIRA_MAX_CONCURRENCY":         {integration: "jira", path: "/source/maxConcurrency"},
	"JIRA_RETRY_MAX_ATTEMPTS":      {integration: "jira", path: "/source/retry/maxAttempts"},
	"JIRA_RETRY_MAX_WAIT":          {integration: "jira", path: "/source/retry/maxWait"},

	// k8s
	"K8S_API_SERVER":           {integration: "k8s", path: "/source/connection/parameters/api-server", note: "authMethod service-account-token"},
	"K8S_BEARER_TOKEN":         {integration: "k8s", path: "/source/connection/secrets/bearer-token", note: "authMethod service-account-token"},
	"K8S_CA_CERT":              {integration: "k8s", path: "/source/connection/secrets/ca-cert", note: "a secret holding the PEM text instead of its base64 encoding"},
	"K8S_INSECURE_SKIP_VERIFY": {integration: "k8s", path: "/source/connection/parameters/insecure-skip-verify"},
	"K8S_CLUSTER_NAME":         {integration: "k8s", path: "/source/connection/parameters/cluster-name"},
	"K8S_KUBECONFIG_PATH":      {integration: "k8s", path: "/source/connection/secrets/kubeconfig", note: "authMethod kubeconfig; the content of the kubeconfig instead of its path"},
	"K8S_KUBECONFIG_CONTEXT":   {integration: "k8s", path: "/source/connection/parameters/context", note: "authMethod kubeconfig"},

	// nexus
	"NEXUS_URL_SCHEMA":          {integration: "nexus", path: "/source/connection/parameters/url", note: "the scheme of url"},
	"NEXUS_URL_HOST":            {integration: "nexus", path: "/source/connection/parameters/url", note: "the host and port of url"},
	"NEXUS_TOKEN_NAME":          {integration: "nexus", path: "/source/connection/secrets/token-name"},
	"NEXUS_TOKEN_PASSCODE":      {integration: "nexus", path: "/source/connection/secrets/token-passcode"},
	"NEXUS_HTTP_TIMEOUT":        {integration: "nexus", path: "/source/httpTimeout"},
	"NEXUS_SPECIFIC_REPOSITORY": {integration: "nexus", path: "/source/specificRepository"},
	"NEXUS_WEBHOOK_PATH":        {integration: "nexus", path: "/source/webhook/path"},
	"NEXUS_WEBHOOK_SECRET":      {integration: "nexus", path: "/source/webhook/secret"},

	// sonarqube
	"SONARQUBE_URL":                    {integration: "sonarqube", path: "/source/connection/parameters/url"},
	"SONARQUBE_PUBLIC_URL":             {integration: "sonarqube", path: "/source/connection/parameters/public-url"},
	"SONARQUBE_TOKEN":                  {integration: "sonarqube", path: "/source/connection/secrets/token"},
	"SONARQUBE_HTTP_TIMEOUT":           {integration: "sonarqube", path: "/source/httpTimeout"},
	"SONARQUBE_ISSUE_STATUSES":         {integration: "sonarqube", path: "/source/issueStatuses", note: "an array instead of a comma-separated list"},
	"SONARQUBE_NEW_CODE_ONLY":          {integration: "sonarqube", path: "/source/newCodeOnly"},
	"SONARQUBE_MAX_ISSUES":             {integration: "sonarqube", path: "/source/maxIssues"},
	"SONARQUBE_PROJECT_KEYS":           {integration: "sonarqube", path: "/source/projectKeys", note: "an array instead of a comma-separated list"},
	"SONARQUBE_SCM_PROVIDER":           {integration: "sonarqube", path: "/source/scm/provider"},
	"SONARQUBE_SCM_URL_TEMPLATE":       {integration: "sonarqube", path: "/source/scm/urlTemplate"},
	"SONARQUBE_WEBHOOK_PATH":           {integration: "sonarqube", path: "/source/webhook/path"},
	"SONARQUBE_WEBHOOK_SECRET":         {integration: "sonarqube", path: "/source/webhook/secret"},
	"SONARQUBE_WEBHOOK_ALLOW_UNSIGNED": {integration: "sonarqube", path: "/source/webhook/allowUnsigned"},

	// sysdig
	"SYSDIG_URL":          {integration: "sysdig", path: "/source/connection/parameters/url"},
	"SYSDIG_BASE_URL":     {integration: "sysdig", path: "/source/connection/parameters/vulnerability-url", note: "defaults to url"},
	"SYSDIG_API_TOKEN":    {integration: "sysdig", path: "/source/connection/secrets/api-token"},
	"SYSDIG_BEARER_TOKEN": {integration: "sysdig", path: "/source/connection/secrets/vulnerability-token", note: "defaults to api-token"},
	"SYSDIG_HTTP_TIMEOUT": {integration: "sysdig", path: "/source/httpTimeout"},
	"SYSDIG_PAGE_SIZE":    {integration: "sysdig", path: "/source/pageSize"},
	"SYSDIG_WEBHOOK_URL":  {integration: "sysdig", path: "/source/webhook/path"},
}

// TestEveryVariableHasADocumentTarget checks that the target of every variable in
// variableTargets exists in the Go type of its block or of its integration.
func TestEveryVariableHasADocumentTarget(t *testing.T) {
	t.Parallel()

	require.NotEmpty(t, variableTargets)
	for name, target := range variableTargets {
		assertVariableTarget(t, name, target)
	}
}

// assertVariableTarget checks that the target of a variable exists in the Go type of its block or
// of its integration.
func assertVariableTarget(t *testing.T, name string, target variableTarget) {
	t.Helper()

	tokens := strings.Split(strings.TrimPrefix(target.path, "/"), "/")
	if target.integration == "" {
		assert.True(t, resolvesInType(reflect.TypeFor[Document](), tokens), "%s: %s is not a field of the document", name, target.path)
		return
	}

	require.Equal(t, keySource, tokens[0], "%s: the target of a source variable is under /source", name)
	integration, ok := Lookup(target.integration)
	require.True(t, ok, "%s: %s is not a registered integration", name, target.integration)
	configType := reflect.TypeOf(integration.NewConfig())
	assert.True(t, resolvesInType(configType, tokens[1:]), "%s: %s is not a field of the %s configuration", name, target.path, target.integration)
}

// resolvesInType reports whether the JSON path made of tokens names a field of a value of type t.
func resolvesInType(t reflect.Type, tokens []string) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if len(tokens) == 0 {
		return true
	}

	switch t.Kind() {
	case reflect.Struct:
		for i := range t.NumField() {
			field := t.Field(i)
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if field.Anonymous && name == "" && resolvesInType(field.Type, tokens) {
				return true
			}
			if name == tokens[0] {
				return resolvesInType(field.Type, tokens[1:])
			}
		}
		return false
	case reflect.Map:
		return resolvesInType(t.Elem(), tokens[1:])
	case reflect.Slice, reflect.Array:
		if _, err := strconv.Atoi(tokens[0]); err != nil {
			return false
		}
		return resolvesInType(t.Elem(), tokens[1:])
	default:
		return false
	}
}

func TestResolvesInType(t *testing.T) {
	t.Parallel()

	document := reflect.TypeFor[Document]()
	assert.True(t, resolvesInType(document, []string{"destination", "auth", "clientSecret"}))
	assert.True(t, resolvesInType(document, []string{"mappings", "include", "0"}))
	assert.False(t, resolvesInType(document, []string{"mappings", "include", "first"}))
	assert.False(t, resolvesInType(document, []string{"destination", "auth", "password"}))
	assert.False(t, resolvesInType(document, []string{"server", "port", "number"}))
	assert.True(t, resolvesInType(reflect.TypeFor[map[string]exampleWebhook](), []string{"any", "secret"}))
}
