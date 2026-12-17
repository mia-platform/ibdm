// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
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

// variableTargets maps every environment variable ibdm reads to its field in the configuration
// document. TestEveryVariableHasADocumentTarget keeps it in step with the env tags of the code.
var variableTargets = map[string]variableTarget{
	// destination
	"MIA_CATALOG_ENDPOINT":         {path: "/destination/endpoint"},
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
	"GITHUB_URL":            {integration: "github", path: "/source/connection/parameters/base-url", note: "the web root: ibdm derives the API root from it; api-url sets the API root directly"},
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

	// k8s
	"K8S_API_SERVER":           {integration: "k8s", path: "/source/connection/parameters/api-server", note: "authMethod service-account-token"},
	"K8S_BEARER_TOKEN":         {integration: "k8s", path: "/source/connection/secrets/bearer-token", note: "authMethod service-account-token"},
	"K8S_CA_CERT":              {integration: "k8s", path: "/source/connection/parameters/ca-cert", note: "PEM instead of base64"},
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

// sourceRoot is the directory scanned for the environment variables ibdm reads.
const sourceRoot = ".."

// readVariables returns every environment variable named by an env struct tag in the non-test Go
// files under root, with the file that reads it.
func readVariables(t *testing.T, root string) map[string]string {
	t.Helper()

	variables := make(map[string]string)
	fileSet := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		file, err := parser.ParseFile(fileSet, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(node ast.Node) bool {
			field, ok := node.(*ast.Field)
			if !ok || field.Tag == nil {
				return true
			}
			tag, err := strconv.Unquote(field.Tag.Value)
			if err != nil {
				return true
			}
			name, _, _ := strings.Cut(reflect.StructTag(tag).Get("env"), ",")
			if name != "" {
				variables[name] = filepath.ToSlash(path)
			}
			return true
		})
		return nil
	})
	require.NoError(t, err)
	return variables
}

// TestEveryVariableHasADocumentTarget checks that variableTargets names every environment
// variable ibdm reads, and only those, and that the targets in blocks and integrations that are
// already configured from documents exist in their Go types.
func TestEveryVariableHasADocumentTarget(t *testing.T) {
	t.Parallel()

	variables := readVariables(t, sourceRoot)
	require.NotEmpty(t, variables, "no env tag found under %s", sourceRoot)
	t.Logf("%d environment variables read through env tags", len(variables))

	names := make([]string, 0, len(variables))
	for name := range variables {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if _, ok := variableTargets[name]; !ok {
			t.Errorf("unmapped variable %s (read in %s): add it to variableTargets with the field of the document that replaces it", name, variables[name])
		}
	}

	for name, target := range variableTargets {
		if _, ok := variables[name]; !ok {
			t.Errorf("variableTargets maps %s, which ibdm no longer reads: remove its row", name)
		}
		assertVariableTarget(t, name, target)
	}
}

// assertVariableTarget checks that the target of a variable exists in the Go type of its block or
// of its integration, when the integration is registered.
func assertVariableTarget(t *testing.T, name string, target variableTarget) {
	t.Helper()

	tokens := strings.Split(strings.TrimPrefix(target.path, "/"), "/")
	if target.integration == "" {
		assert.True(t, resolvesInType(reflect.TypeFor[Document](), tokens), "%s: %s is not a field of the document", name, target.path)
		return
	}

	require.Equal(t, keySource, tokens[0], "%s: the target of a source variable is under /source", name)
	integration, ok := Lookup(target.integration)
	if !ok {
		return
	}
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

func TestReadVariables(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	write := func(path, content string) {
		full := filepath.Join(root, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o700))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	}
	write("example/config.go", "package example\n\ntype config struct {\n\tURL string `env:\"EXAMPLE_URL,required\"`\n\tWebhook struct {\n\t\tPath string `env:\"EXAMPLE_WEBHOOK_PATH\" envDefault:\"/example/webhook\"`\n\t}\n\tName string `json:\"name\"`\n}\n")
	write("example/config_test.go", "package example\n\ntype testConfig struct {\n\tToken string `env:\"EXAMPLE_TEST_ONLY\"`\n}\n")
	write("example/testdata/fixture.go", "package fixture\n\ntype fixture struct {\n\tToken string `env:\"EXAMPLE_FIXTURE\"`\n}\n")
	write("example/README.md", "`env:\"EXAMPLE_DOCS\"`\n")

	variables := readVariables(t, root)
	assert.Equal(t, map[string]string{
		"EXAMPLE_URL":          filepath.ToSlash(filepath.Join(root, "example/config.go")),
		"EXAMPLE_WEBHOOK_PATH": filepath.ToSlash(filepath.Join(root, "example/config.go")),
	}, variables)
}
