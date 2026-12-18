// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"bufio"
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	// docsDir is the user documentation.
	docsDir = filepath.Join("..", "..", "docs")
	// upgradePage maps the environment variables of the releases configured by them to the fields
	// of the configuration document.
	upgradePage = filepath.Join(docsDir, "how-to", "005_upgrading-to-v0.21.0.md")
	// configurationPage is the reference page of the configuration document.
	configurationPage = filepath.Join(docsDir, "reference", "30_configuration.md")

	// openingFenceRegex matches the line opening a fenced code block, capturing its language.
	openingFenceRegex = regexp.MustCompile("^\\s*```\\s*([^\\s`]*)")
	// closingFenceRegex matches the line closing a fenced code block.
	closingFenceRegex = regexp.MustCompile("^\\s*```\\s*$")
	// documentVersionRegex tells a complete configuration document from a fragment of one.
	documentVersionRegex = regexp.MustCompile(`"version"\s*:\s*1\b`)
)

// docsExample is a fenced json code block of the documentation.
type docsExample struct {
	// location is the file and the line of the opening fence, as "file:line".
	location string
	// content is the text between the fences.
	content string
}

// TestDocumentationExamplesAreValidDocuments checks every complete configuration document of the
// documentation, a json code block holding "version": 1, against the schema and the Go types, so
// that the examples cannot drift from them. Fragments of a document, without a version, are not
// checked.
func TestDocumentationExamplesAreValidDocuments(t *testing.T) {
	t.Parallel()

	examples := documentExamples(t, docsDir)
	require.NotEmpty(t, examples, "no configuration document found in %s", docsDir)
	for _, example := range examples {
		_, err := Load(strings.NewReader(example.content), LoadOptions{SchemaOnly: true})
		assert.NoError(t, err, "%s: the example is not a valid configuration document", example.location)
	}
}

// TestUpgradePageListsEveryVariable checks that the upgrade page gives, for every variable of
// variableTargets, the field of the document that replaces it, on the same line.
func TestUpgradePageListsEveryVariable(t *testing.T) {
	t.Parallel()

	content, err := os.ReadFile(upgradePage)
	require.NoError(t, err)
	lines := strings.Split(string(content), "\n")

	for name, target := range variableTargets {
		variable, field := "`"+name+"`", "`"+target.path+"`"
		found := false
		for _, line := range lines {
			if strings.Contains(line, variable) && strings.Contains(line, field) {
				found = true
				break
			}
		}
		assert.True(t, found, "%s must list %s with its field %s on the same line", upgradePage, name, target.path)
	}
}

// TestConfigurationPageListsEveryIntegration checks that the reference page has a row for the
// source.type of every integration.
func TestConfigurationPageListsEveryIntegration(t *testing.T) {
	t.Parallel()

	content, err := os.ReadFile(configurationPage)
	require.NoError(t, err)

	for _, integration := range Integrations() {
		assert.Contains(t, string(content), "| `"+integration.Name+"` |", "%s must list the %s integration", configurationPage, integration.Name)
	}
}

func TestDocumentExamples(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	page := "# Page\n\n```json\n{\"version\": 1}\n```\n\n```json\n{\"type\": \"stdout\"}\n```\n\n" +
		"- item\n\n  ```json\n  {\n    \"version\":1\n  }\n  ```\n\n``` sh\necho '\"version\": 1'\n```\n\n" +
		"```markdown\n```json\n{\"version\": 1}\n```\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "page.md"), []byte(page), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("```json\n{\"version\": 1}\n```\n"), 0o600))

	examples := documentExamples(t, dir)
	pagePath := filepath.Join(dir, "page.md")
	assert.Equal(t, []docsExample{
		{location: pagePath + ":3", content: "{\"version\": 1}\n"},
		{location: pagePath + ":13", content: "  {\n    \"version\":1\n  }\n"},
	}, examples)
}

// documentExamples returns the json code blocks holding a configuration document in the Markdown
// files under dir, failing the test on a block that is never closed.
func documentExamples(t *testing.T, dir string) []docsExample {
	t.Helper()

	var examples []docsExample
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(path) != ".md" {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, block := range jsonBlocks(t, path, content) {
			if documentVersionRegex.MatchString(block.content) {
				examples = append(examples, block)
			}
		}
		return nil
	})
	require.NoError(t, err)
	return examples
}

// jsonBlocks returns the fenced json code blocks of content, the text of the file at path. Inside
// a code block, only a closing fence is recognised, so a fence quoted in a block of another
// language opens nothing.
func jsonBlocks(t *testing.T, path string, content []byte) []docsExample {
	t.Helper()

	var (
		blocks   []docsExample
		current  *docsExample
		inFence  bool
		openedAt string
		text     strings.Builder
	)
	scanner := bufio.NewScanner(bytes.NewReader(content))
	for number := 1; scanner.Scan(); number++ {
		line := scanner.Text()
		switch {
		case !inFence:
			match := openingFenceRegex.FindStringSubmatch(line)
			if match == nil {
				continue
			}
			inFence, openedAt = true, path+":"+strconv.Itoa(number)
			if match[1] == "json" {
				current = &docsExample{location: openedAt}
				text.Reset()
			}
		case closingFenceRegex.MatchString(line):
			if current != nil {
				current.content = text.String()
				blocks = append(blocks, *current)
				current = nil
			}
			inFence = false
		case current != nil:
			text.WriteString(line)
			text.WriteByte('\n')
		}
	}
	require.NoError(t, scanner.Err(), path)
	if inFence {
		require.Fail(t, openedAt+": the code block is never closed")
	}
	return blocks
}
