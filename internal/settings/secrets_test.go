// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package settings

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mia-platform/secret-go/secret"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testSecretValue = "my-secret-value"
	testEnvName     = "IBDM_SETTINGS_TEST_TOKEN"
)

type testConnection struct {
	AuthMethod string            `json:"authMethod"`
	Secrets    testConnectionKey `json:"secrets"`
}

type testConnectionKey struct {
	Token    secret.Ref  `json:"token"`
	Password *secret.Ref `json:"password,omitempty"`
	Optional secret.Ref  `json:"optional"`
}

type TestEmbedded struct {
	Shared secret.Ref `json:"shared"`
}

type testWebhook struct {
	Secret secret.Ref `json:"secret"`
}

type testConfig struct {
	TestEmbedded

	Connection testConnection          `json:"connection"`
	Webhooks   []testWebhook           `json:"webhooks"`
	ByName     map[string]secret.Ref   `json:"byName"`
	Nested     map[string]*testWebhook `json:"nested"`
	Pointer    *testWebhook            `json:"pointer"`
	Any        any                     `json:"any"`
	Ignored    secret.Ref              `json:"-"`
	NoTag      secret.Ref
	unexported secret.Ref
}

// writeFile writes content to a new file in a temporary directory and returns its path.
func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

// envRef returns a Ref decoded from an env reference to name.
func envRef(t *testing.T, name string) secret.Ref {
	t.Helper()
	return decodeRef(t, fmt.Sprintf(`{"type": "env", "key": %q}`, name))
}

// fileRef returns a Ref decoded from a file reference to path.
func fileRef(t *testing.T, path string) secret.Ref {
	t.Helper()
	return decodeRef(t, fmt.Sprintf(`{"type": "file", "path": %q}`, path))
}

// decodeRef decodes a Ref from its JSON text.
func decodeRef(t *testing.T, text string) secret.Ref {
	t.Helper()
	var ref secret.Ref
	require.NoError(t, json.Unmarshal([]byte(text), &ref))
	return ref
}

func TestResolveSecretsWalksEveryContainer(t *testing.T) {
	t.Setenv(testEnvName, "value-from-env")

	filePath := writeFile(t, "token", "value-from-file\n")
	password := fileRef(t, filePath)
	config := &testConfig{
		TestEmbedded: TestEmbedded{Shared: envRef(t, testEnvName)},
		Connection: testConnection{
			AuthMethod: "pat",
			Secrets: testConnectionKey{
				Token:    fileRef(t, filePath),
				Password: &password,
			},
		},
		Webhooks: []testWebhook{{Secret: decodeRef(t, `"literal-one"`)}, {Secret: envRef(t, testEnvName)}},
		ByName:   map[string]secret.Ref{"first": envRef(t, testEnvName)},
		Nested:   map[string]*testWebhook{"second": {Secret: fileRef(t, filePath)}, "absent": nil},
		Pointer:  &testWebhook{Secret: envRef(t, testEnvName)},
		Any:      &testWebhook{Secret: envRef(t, testEnvName)},
		NoTag:    envRef(t, testEnvName),
	}

	require.NoError(t, ResolveSecrets(config))

	assert.Equal(t, "value-from-env", config.Shared.Read())
	assert.Equal(t, "value-from-file", config.Connection.Secrets.Token.Read(), "one trailing newline is removed from files")
	assert.Equal(t, "value-from-file", config.Connection.Secrets.Password.Read())
	assert.True(t, config.Connection.Secrets.Optional.IsZero(), "an optional secret that is not set is skipped")
	assert.Equal(t, "literal-one", config.Webhooks[0].Secret.Read())
	assert.Equal(t, "value-from-env", config.Webhooks[1].Secret.Read())
	assert.Equal(t, "value-from-env", config.ByName["first"].Read(), "a secret in a map is written back")
	assert.Equal(t, "value-from-file", config.Nested["second"].Secret.Read())
	assert.Equal(t, "value-from-env", config.Pointer.Secret.Read())
	webhook, ok := config.Any.(*testWebhook)
	require.True(t, ok)
	assert.Equal(t, "value-from-env", webhook.Secret.Read())
	assert.Equal(t, "value-from-env", config.NoTag.Read())
}

func TestWalkSecretsPaths(t *testing.T) {
	t.Parallel()

	ref := decodeRef(t, `"value"`)
	config := &testConfig{
		TestEmbedded: TestEmbedded{Shared: ref},
		Connection:   testConnection{Secrets: testConnectionKey{Token: ref, Password: &ref}},
		Webhooks:     []testWebhook{{}, {Secret: ref}},
		ByName:       map[string]secret.Ref{"a/b~c": ref},
		Pointer:      &testWebhook{Secret: ref},
		Any:          map[string]any{"inner": testWebhook{Secret: ref}},
		Ignored:      ref,
		NoTag:        ref,
		unexported:   ref,
	}

	var paths []string
	err := WalkSecrets(config, func(path string, _ *secret.Ref) error {
		paths = append(paths, path)
		return nil
	})
	require.NoError(t, err)

	assert.ElementsMatch(t, []string{
		"/shared",
		"/connection/secrets/token",
		"/connection/secrets/password",
		"/webhooks/1/secret",
		"/byName/a~1b~0c",
		"/pointer/secret",
		"/any/inner/secret",
		"/NoTag",
	}, paths)
}

func TestWalkSecretsErrors(t *testing.T) {
	t.Parallel()

	type embedded struct {
		Secret secret.Ref `json:"secret"`
	}
	type unexportedEmbedding struct {
		embedded
	}

	ref := decodeRef(t, `"value"`)
	visit := func(string, *secret.Ref) error { return nil }

	t.Run("not a pointer", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, WalkSecrets(testWebhook{Secret: ref}, visit), errNotPointer)
	})

	t.Run("nil pointer", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, WalkSecrets((*testWebhook)(nil), visit), errNotPointer)
	})

	t.Run("embedded struct of an unexported type", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, WalkSecrets(&unexportedEmbedding{embedded: embedded{Secret: ref}}, visit), errUnexportedEmbedded)
	})

	t.Run("visitor error stops the walk", func(t *testing.T) {
		t.Parallel()
		stop := assert.AnError
		calls := 0
		err := WalkSecrets(&testConfig{Webhooks: []testWebhook{{Secret: ref}, {Secret: ref}}}, func(string, *secret.Ref) error {
			calls++
			return stop
		})
		require.ErrorIs(t, err, stop)
		assert.Equal(t, 1, calls)
	})
}

func TestResolveSecretsErrors(t *testing.T) {
	directory := t.TempDir()
	large := writeFile(t, "large", strings.Repeat("x", int(secret.DefaultMaxFileSize)+1))
	keyed := writeFile(t, "keyed.json", `{"other": "value"}`)
	notBase64 := writeFile(t, "encoded", "%%%")
	missing := filepath.Join(directory, "missing-token")
	t.Setenv(testEnvName, "!not base64!")

	testCases := map[string]struct {
		ref      string
		expected string
	}{
		"file not found":     {ref: fmt.Sprintf(`{"type": "file", "path": %q}`, missing), expected: "file not found"},
		"not a regular file": {ref: fmt.Sprintf(`{"type": "file", "path": %q}`, directory), expected: "not a regular file"},
		"file too large":     {ref: fmt.Sprintf(`{"type": "file", "path": %q}`, large), expected: "file too large"},
		"key not found":      {ref: fmt.Sprintf(`{"type": "file", "path": %q, "key": "token"}`, keyed), expected: "key not found"},
		"file cannot decode": {ref: fmt.Sprintf(`{"type": "file", "path": %q, "encoding": "base64"}`, notBase64), expected: "cannot decode"},
		"variable not set":   {ref: `{"type": "env", "key": "IBDM_SETTINGS_TEST_UNSET_VARIABLE"}`, expected: "variable not set"},
		"env cannot decode":  {ref: fmt.Sprintf(`{"type": "env", "key": %q, "encoding": "base64"}`, testEnvName), expected: "cannot decode"},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			config := &testConfig{Connection: testConnection{Secrets: testConnectionKey{Token: decodeRef(t, tc.ref)}}}

			err := ResolveSecrets(config)
			require.Error(t, err)
			assert.Equal(t, "/connection/secrets/token: "+tc.expected, err.Error())
			assert.Equal(t, []FieldError{{Path: "/connection/secrets/token", Message: tc.expected}}, FieldErrors(err))
			assert.NotContains(t, err.Error(), directory, "the error never names the file")
			assert.NotContains(t, err.Error(), "IBDM_SETTINGS_TEST", "the error never names the variable")
		})
	}
}

func TestResolveSecretsPermissionDenied(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("file permissions do not apply to root")
	}

	path := writeFile(t, "token", testSecretValue)
	require.NoError(t, os.Chmod(path, 0o000))

	config := &testWebhook{Secret: fileRef(t, path)}
	err := ResolveSecrets(config)
	require.Error(t, err)
	assert.Equal(t, "/secret: permission denied", err.Error())
}

func TestResolveSecretsJoinsEveryFailure(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "missing")
	config := &testConfig{
		Connection: testConnection{Secrets: testConnectionKey{Token: fileRef(t, missing)}},
		Webhooks:   []testWebhook{{Secret: envRef(t, "IBDM_SETTINGS_TEST_UNSET_VARIABLE")}},
	}

	err := ResolveSecrets(config)
	require.Error(t, err)
	assert.ElementsMatch(t, []FieldError{
		{Path: "/connection/secrets/token", Message: "file not found"},
		{Path: "/webhooks/0/secret", Message: "variable not set"},
	}, FieldErrors(err))
}

func TestResolveSecretsTrimsOnlyFiles(t *testing.T) {
	t.Setenv(testEnvName, "value-from-env\n")
	crlf := writeFile(t, "crlf", "value-from-file\r\n")
	twoLines := writeFile(t, "two-lines", "value-from-file\n\n")

	config := &testConfig{
		Webhooks: []testWebhook{
			{Secret: envRef(t, testEnvName)},
			{Secret: fileRef(t, crlf)},
			{Secret: fileRef(t, twoLines)},
			{Secret: decodeRef(t, `"literal\n"`)},
		},
	}
	require.NoError(t, ResolveSecrets(config))

	assert.Equal(t, "value-from-env\n", config.Webhooks[0].Secret.Read(), "variables are kept as they are")
	assert.Equal(t, "value-from-file", config.Webhooks[1].Secret.Read())
	assert.Equal(t, "value-from-file\n", config.Webhooks[2].Secret.Read(), "only one newline is removed")
	assert.Equal(t, "literal\n", config.Webhooks[3].Secret.Read(), "literals are kept as they are")
}

func TestResolveSecretsInterfaceHeldByValue(t *testing.T) {
	t.Setenv(testEnvName, "value-from-env")

	type holder struct {
		Any any `json:"any"`
	}

	config := &holder{Any: map[string]any{"inner": testWebhook{Secret: envRef(t, testEnvName)}}}
	require.NoError(t, ResolveSecrets(config))

	inner, ok := config.Any.(map[string]any)["inner"].(testWebhook)
	require.True(t, ok)
	assert.Equal(t, "value-from-env", inner.Secret.Read(), "a value held in an interface is written back")
}

func TestLiteralSecretPaths(t *testing.T) {
	t.Parallel()

	config := &testConfig{
		Connection: testConnection{Secrets: testConnectionKey{Token: decodeRef(t, `"value"`)}},
		Webhooks:   []testWebhook{{Secret: envRef(t, testEnvName)}, {Secret: decodeRef(t, `"value"`)}},
	}

	paths, err := LiteralSecretPaths(config)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"/connection/secrets/token", "/webhooks/1/secret"}, paths)
}

func TestSecretShapesDecode(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		input        string
		expectedType secret.SecretType
		literal      bool
		expectErr    bool
	}{
		"literal":         {input: `{"secret": "value"}`, expectedType: secret.SecretTypePlain, literal: true},
		"env":             {input: `{"secret": {"type": "env", "key": "EXAMPLE_TOKEN"}}`, expectedType: secret.SecretTypeEnv},
		"file":            {input: `{"secret": {"type": "file", "path": "/var/run/secrets/example/token"}}`, expectedType: secret.SecretTypeFile},
		"file with key":   {input: `{"secret": {"type": "file", "path": "/var/run/secrets/example.json", "key": "token", "encoding": "base64"}}`, expectedType: secret.SecretTypeFile},
		"unknown key":     {input: `{"secret": {"type": "file", "pth": "/var/run/secrets/example/token"}}`, expectErr: true},
		"unknown type":    {input: `{"secret": {"type": "vault", "key": "token"}}`, expectErr: true},
		"absent is empty": {input: `{}`},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var target testWebhook
			err := DecodeStrict([]byte(tc.input), &target)
			if tc.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expectedType, target.Secret.Type())
			assert.Equal(t, tc.literal, target.Secret.IsLiteral())
		})
	}
}

func TestSecretsAreNeverPrinted(t *testing.T) {
	t.Setenv(testEnvName, testSecretValue)
	filePath := writeFile(t, "example-token", testSecretValue)

	config := &testConfig{
		TestEmbedded: TestEmbedded{Shared: decodeRef(t, fmt.Sprintf("%q", testSecretValue))},
		Connection:   testConnection{AuthMethod: "pat", Secrets: testConnectionKey{Token: envRef(t, testEnvName)}},
		Webhooks:     []testWebhook{{Secret: fileRef(t, filePath)}},
		ByName:       map[string]secret.Ref{"first": decodeRef(t, fmt.Sprintf("%q", testSecretValue))},
		Pointer:      &testWebhook{Secret: envRef(t, testEnvName)},
	}
	require.NoError(t, ResolveSecrets(config))
	require.Equal(t, testSecretValue, config.Connection.Secrets.Token.Read())

	forbidden := []string{testSecretValue, testEnvName, filePath, filepath.Base(filePath)}
	// Verbs that fmt does not support for a struct, such as %s, print nested pointers through
	// reflection without calling the Format method of the secrets: only the verbs meant for
	// structs are covered.
	for _, format := range []string{"%v", "%+v", "%#v"} {
		for name, value := range map[string]any{"value": *config, "pointer": config, "nested": config.Pointer, "slice": config.Webhooks, "map": config.ByName} {
			printed := fmt.Sprintf(format, value)
			for _, text := range forbidden {
				assert.NotContains(t, printed, text, "%s of the %s", format, name)
			}
		}
	}

	_, err := json.Marshal(config)
	require.ErrorIs(t, err, secret.ErrMarshalLiteral, "a literal secret is never written as JSON")
	assert.NotContains(t, err.Error(), testSecretValue)
}
