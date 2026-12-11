// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azuredevops

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	gitRepositoryType = "gitrepository"
	teamType          = "team"

	continuationHeader = "X-MS-ContinuationToken"

	// maxErrorBodySize limits how many bytes are read from the body of an error answer.
	maxErrorBodySize = 1024
)

var timeSource = time.Now

// syncResources lists every requested type in lexical order and emits its items, returning the
// failures it met. A failing request skips only its type: the pages read before the failure are
// kept, the remaining pages are not read, and the next type runs. Every failure is logged. When
// ctx is done it stops and returns the failures met so far, without counting the interrupted
// request as one.
func syncResources(ctx context.Context, log logger.Logger, client *client, typesToFilter map[string]source.MappingExtras, dataChannel chan<- source.Data) []error {
	var errs []error
	for _, typeString := range slices.Sorted(maps.Keys(typesToFilter)) {
		segments, queryParam, ok := listRequest(typeString)
		if !ok {
			log.Debug("skipping unknown type", "type", typeString)
			continue
		}

		if err := syncType(ctx, client, typeString, segments, queryParam, dataChannel); err != nil {
			err = fmt.Errorf("type %s: %w", typeString, err)
			log.Error("error listing type, skipping its remaining items", "type", typeString, "error", err.Error())
			errs = append(errs, err)
		}
		if ctx.Err() != nil {
			log.Debug("stopping sync process due to context cancellation")
			return errs
		}
	}

	return errs
}

// listRequest returns the path segments and the query parameters of the request listing
// typeString, and false when the type is not one the source can list.
func listRequest(typeString string) ([]string, url.Values, bool) {
	queryParam := url.Values{}
	switch typeString {
	case gitRepositoryType:
		queryParam.Set("includeLinks", "true")
		queryParam.Set("includeAllUrls", "true")
		queryParam.Set("includeHidden", "true")
		return []string{"_apis", "git", "repositories"}, queryParam, true
	case teamType:
		queryParam.Set("$expandIdentity", "true")
		return []string{"_apis", "teams"}, queryParam, true
	default:
		return nil, nil, false
	}
}

// syncType pages through every item of typeString, following the continuation token, and emits
// each of them. A failed page ends the type and is returned; the items of the earlier pages are
// kept. It returns nil when ctx is done.
func syncType(ctx context.Context, client *client, typeString string, segments []string, queryParam url.Values, dataChannel chan<- source.Data) error {
	for {
		items, continuationToken, err := readPage(ctx, client, segments, queryParam)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}

		for _, item := range items {
			if err := send(ctx, dataChannel, source.Data{
				Type:      typeString,
				Operation: source.DataOperationUpsert,
				Time:      timeSource(),
				Values:    item,
			}); err != nil {
				return nil
			}
		}

		if continuationToken == "" {
			return nil
		}
		queryParam.Set("continuationToken", continuationToken)
	}
}

// readPage requests one page of a listing and returns its items and the continuation token of the
// next page, empty on the last one. An answer with a status other than 2xx is an error carrying
// the status and the message of the API.
func readPage(ctx context.Context, client *client, segments []string, queryParam url.Values) ([]map[string]any, string, error) {
	resp, err := client.doRequest(ctx, http.MethodGet, segments, queryParam)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, "", readErrorResponse(resp)
	}

	items, err := unmarshalResponse(resp.Body)
	if err != nil {
		return nil, "", fmt.Errorf("failed to decode response: %w", err)
	}

	return items, resp.Header.Get(continuationHeader), nil
}

// readErrorResponse builds the error of an answer with a status other than 2xx, reading at most
// maxErrorBodySize bytes of its body: the message field of the API error when there is one, the
// body as it is otherwise.
func readErrorResponse(resp *http.Response) error {
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
	if err != nil {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	var apiError struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &apiError) == nil && apiError.Message != "" {
		return fmt.Errorf("unexpected status %d: %s", resp.StatusCode, apiError.Message)
	}

	return fmt.Errorf("unexpected status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
}

// send writes data on dataChannel, or returns the context error when ctx is done before anyone
// reads it.
func send(ctx context.Context, dataChannel chan<- source.Data, data source.Data) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case dataChannel <- data:
		return nil
	}
}

func unmarshalResponse(body io.Reader) ([]map[string]any, error) {
	var results struct {
		Count int              `json:"count"`
		Value []map[string]any `json:"value"`
	}

	if err := json.NewDecoder(body).Decode(&results); err != nil {
		return nil, err
	}

	return results.Value, nil
}
