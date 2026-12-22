// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const projectsPath = apiPrefix + "/projects"

// newTestClient returns a client of fake that retries without waiting.
func newTestClient(fake *fakeP4SaMD) *client {
	return newTestSource(testConfig(fake.server.URL)).client
}

func TestClientAuthentication(t *testing.T) {
	t.Parallel()

	t.Run("the credentials go in the form body and the token is reused", func(t *testing.T) {
		t.Parallel()

		var form, authorization, agent atomic.Value
		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{
			tokenPath: func(w http.ResponseWriter, r *http.Request) {
				authorization.Store(r.Header.Get("Authorization"))
				agent.Store(r.UserAgent())
				form.Store(r.Method)
				answer(http.StatusOK, `{"access_token":"test-token","token_type":"Bearer","expires_in":300}`)(w, r)
			},
		})
		c := newTestClient(fake)

		for range 3 {
			_, err := c.getProject(t.Context(), cardioID)
			require.NoError(t, err)
		}
		assert.Equal(t, 1, fake.calls(tokenPath))
		assert.Equal(t, http.MethodPost, form.Load())
		assert.Empty(t, authorization.Load(), "the gateway removes this header")
		assert.True(t, strings.HasPrefix(agent.Load().(string), "ibdm/"))
	})

	t.Run("an expired token is renewed", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{
			tokenPath: answer(http.StatusOK, `{"access_token":"test-token","token_type":"Bearer","expires_in":1}`),
		})
		c := newTestClient(fake)

		for range 2 {
			_, err := c.getProject(t.Context(), cardioID)
			require.NoError(t, err)
		}
		assert.Equal(t, 2, fake.calls(tokenPath))
	})

	t.Run("refused credentials are not retried nor reported", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{
			tokenPath: answer(http.StatusUnauthorized, `{"error":"invalid_client","error_description":"`+regulatedMarker+`"}`),
		})
		_, err := newTestClient(fake).getProject(t.Context(), cardioID)
		require.EqualError(t, err, "P4SaMD API /oauth/token returned status 401 (invalid_client)")
		assert.Equal(t, 1, fake.calls(tokenPath))
	})

	t.Run("an unavailable token endpoint is retried", func(t *testing.T) {
		t.Parallel()

		var calls atomic.Int32
		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{
			tokenPath: func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				answer(http.StatusOK, `{"access_token":"test-token","token_type":"Bearer","expires_in":300}`)(w, r)
			},
		})
		_, err := newTestClient(fake).getProject(t.Context(), cardioID)
		require.NoError(t, err)
	})
}

func TestClientTokenEndpointHangs(t *testing.T) {
	t.Parallel()

	arrived := make(chan struct{}, 10)
	hang := func(_ http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-r.Context().Done()
	}

	t.Run("a cancellation ends every request at once", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{tokenPath: hang})
		cfg := testConfig(fake.server.URL)
		cfg.HTTPTimeout = time.Hour
		c := newTestSource(cfg).client

		done := make(chan error)
		for range 10 {
			go func() {
				_, err := c.getProject(ctx, cardioID)
				done <- err
			}()
		}
		<-arrived
		cancel()
		for range 10 {
			require.ErrorIs(t, <-done, context.Canceled)
		}
		assert.Equal(t, 1, fake.calls(tokenPath))
		assert.NoError(t, c.tokens.failure, "a cancellation is not a failure of the endpoint")
	})

	t.Run("the requests that wait share the failure", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{tokenPath: func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }})
		cfg := testConfig(fake.server.URL)
		cfg.HTTPTimeout = 100 * time.Millisecond
		c := newTestSource(cfg).client

		done := make(chan error)
		for range 10 {
			go func() {
				_, err := c.getProject(t.Context(), cardioID)
				done <- err
			}()
		}
		for range 10 {
			require.ErrorContains(t, <-done, "calling /oauth/token")
		}
		assert.Equal(t, 1, fake.calls(tokenPath))

		c.tokens.failedUntil = time.Time{}
		_, err := c.getProject(t.Context(), cardioID)
		require.Error(t, err)
		assert.Equal(t, 2, fake.calls(tokenPath), "the endpoint is called again later")
	})
}

func TestClientDoesNotFollowRedirects(t *testing.T) {
	t.Parallel()

	other := newFakeP4SaMD(t, nil)
	redirect := func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.server.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}

	for name, path := range map[string]string{"token request": tokenPath, "API request": projectsPath + "/" + cardioID} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{path: redirect})
			_, err := newTestClient(fake).getProject(t.Context(), cardioID)
			require.ErrorContains(t, err, "307")
			assert.Zero(t, other.calls(path), "neither the credentials nor the token leave the configured address")
		})
	}
}

func TestClientRetries(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		status        int
		retryAfter    string
		failures      int
		expectedCalls int
		expectedWaits []time.Duration
		expectedError string
	}{
		"rate limiting waits as asked": {
			status: http.StatusTooManyRequests, retryAfter: "7", failures: 1,
			expectedCalls: 2, expectedWaits: []time.Duration{7 * time.Second},
		},
		"without a wait the backoff doubles": {
			status: http.StatusBadGateway, failures: 3,
			expectedCalls: 4, expectedWaits: []time.Duration{time.Second, 2 * time.Second, 4 * time.Second},
		},
		"a wait shorter than the backoff is not shortened": {
			status: http.StatusServiceUnavailable, retryAfter: "0", failures: 1,
			expectedCalls: 2, expectedWaits: []time.Duration{time.Second},
		},
		"it gives up after the last attempt": {
			status: http.StatusGatewayTimeout, failures: 100,
			expectedCalls: maxAttempts, expectedWaits: []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second},
			expectedError: "giving up after 5 attempts",
		},
		"a long wait is refused": {
			status: http.StatusTooManyRequests, retryAfter: "3600", failures: 1,
			expectedCalls: 1, expectedError: "longer than the maximum",
		},
		"an internal error is not retried": {
			status: http.StatusInternalServerError, failures: 1,
			expectedCalls: 1, expectedError: "returned status 500 (internal_error)",
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var calls atomic.Int32
			path := projectsPath + "/" + cardioID
			fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{
				path: func(w http.ResponseWriter, r *http.Request) {
					if int(calls.Add(1)) <= test.failures {
						if test.retryAfter != "" {
							w.Header().Set("Retry-After", test.retryAfter)
						}
						answer(test.status, `{"error":{"code":"internal_error","message":"`+regulatedMarker+`"}}`)(w, r)
						return
					}
					answer(http.StatusOK, `{"data":{"id":"`+cardioID+`"}}`)(w, r)
				},
			})

			var waits []time.Duration
			c := newTestClient(fake)
			c.retry = instantRetries(&waits)
			_, err := c.getProject(t.Context(), cardioID)

			if test.expectedError == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, test.expectedError)
				assert.NotContains(t, err.Error(), regulatedMarker)
			}
			assert.Equal(t, test.expectedCalls, fake.calls(path))
			assert.Equal(t, test.expectedWaits, waits)
		})
	}

	t.Run("a cancellation ends the wait", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{
			projectsPath + "/" + cardioID: answer(http.StatusServiceUnavailable, ""),
		})
		c := newTestClient(fake)
		c.retry.sleep = func(ctx context.Context, _ time.Duration) error {
			cancel()
			return sleepContext(ctx, time.Hour)
		}
		_, err := c.getProject(ctx, cardioID)
		require.ErrorIs(t, err, context.Canceled)
	})
}

func TestClientFailures(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		body     string
		expected string
	}{
		"not JSON":     {body: "<html>", expected: "unexpected response body"},
		"no data":      {body: `{}`, expected: "no data"},
		"no total":     {body: `{"data":{"items":[]}}`, expected: "no total"},
		"wrong fields": {body: `{"data":{"items":"none","total":0}}`, expected: "unexpected response body"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{projectsPath: answer(http.StatusOK, test.body)})
			_, err := newTestClient(fake).listProjectIDs(t.Context())
			require.ErrorIs(t, err, errUndecodableResponse)
			require.ErrorContains(t, err, test.expected)
		})
	}

	t.Run("an error code that is not a code is not reported", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{
			projectsPath: answer(http.StatusBadRequest, `{"error":{"code":"some free text"}}`),
		})
		_, err := newTestClient(fake).listProjectIDs(t.Context())
		require.EqualError(t, err, "P4SaMD API /projects returned status 400")
	})

	t.Run("an unreachable P4SaMD, without its address", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, nil)
		c := newTestClient(fake)
		_, err := c.getProject(t.Context(), cardioID)
		require.NoError(t, err)
		fake.server.Close()

		_, err = c.getProject(t.Context(), cardioID)
		require.ErrorContains(t, err, "calling /projects/"+cardioID)
		assert.NotContains(t, err.Error(), "http://")
	})

	t.Run("an address no request can be built for", func(t *testing.T) {
		t.Parallel()

		c := newTestSource(testConfig("http://p4samd\x7f")).client
		_, err := c.listProjectIDs(t.Context())
		require.ErrorContains(t, err, "creating the request for /projects")
	})

	t.Run("a cancellation while waiting for a slot", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		c := newTestClient(newFakeP4SaMD(t, nil))
		c.slots = make(chan struct{})
		_, err := c.listProjectIDs(ctx)
		require.ErrorIs(t, err, context.Canceled)
	})
}

func TestClientPagination(t *testing.T) {
	t.Parallel()

	// pages answers a list of total requirements with ids from 0. Every page starts one item
	// early, as when an item is added while the list is read.
	pages := func(total int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			number, _ := strconv.Atoi(r.URL.Query().Get("page"))
			size, _ := strconv.Atoi(r.URL.Query().Get(pageSizeCamel))
			items := make([]string, 0, size)
			for i := max((number-1)*size-1, 0); i < min(number*size-1, total); i++ {
				items = append(items, fmt.Sprintf(`{"id":"%d","itemType":"requirement"}`, i))
			}
			answer(http.StatusOK, fmt.Sprintf(`{"data":{"items":[%s],"total":%d}}`, strings.Join(items, ","), total))(w, r)
		}
	}

	path := cardioPath + "/requirements"
	fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{path: pages(250)})
	items, err := newTestClient(fake).listRequirements(t.Context(), cardioID, versionID)
	require.NoError(t, err)

	ids := make(map[string]struct{}, len(items))
	for _, item := range items {
		ids[item.ID] = struct{}{}
	}
	assert.Len(t, items, 250, "nothing is read twice")
	assert.Len(t, ids, 250, "nothing is missed")
	assert.Equal(t, 3, fake.calls(path))

	t.Run("a list that gets shorter while it is read", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{path: func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") == "1" {
				answer(http.StatusOK, `{"data":{"items":[{"id":"1","itemType":"requirement"}],"total":101}}`)(w, r)
				return
			}
			answer(http.StatusOK, `{"data":{"items":[],"total":1}}`)(w, r)
		}})
		items, err := newTestClient(fake).listRequirements(t.Context(), cardioID, versionID)
		require.NoError(t, err)
		assert.Len(t, items, 1)
	})

	t.Run("an item pushed to a page already read is found by reading again", func(t *testing.T) {
		t.Parallel()

		// While the first page is read an item moves from the first page to the end, so the item
		// after it moves to the first page.
		var calls atomic.Int32
		rows := func(ids ...string) http.HandlerFunc {
			items := make([]string, 0, len(ids))
			for _, id := range ids {
				items = append(items, `{"id":"`+id+`","softwareItemId":"item"}`)
			}
			return answer(http.StatusOK, `{"data":{"items":[`+strings.Join(items, ",")+`],"total":3}}`)
		}
		answers := []http.HandlerFunc{rows("a", "b"), rows("a"), rows("b", "c"), rows("a")}
		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{
			cardioPath + "/security/vulnerabilities": func(w http.ResponseWriter, r *http.Request) {
				answers[calls.Add(1)-1](w, r)
			},
		})
		findings, err := newTestClient(fake).listFindings(t.Context(), cardioID, versionID)
		require.NoError(t, err)

		ids := make([]string, 0, len(findings))
		for _, item := range findings {
			ids = append(ids, item.ID)
		}
		assert.Equal(t, []string{"a", "b", "c"}, ids)
	})

	t.Run("a list that stays short is an error", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{path: answer(http.StatusOK, `{"data":{"items":[],"total":10}}`)})
		_, err := newTestClient(fake).listRequirements(t.Context(), cardioID, versionID)
		require.ErrorIs(t, err, errIncompleteList)
		require.ErrorContains(t, err, "0 of 10")
		assert.Equal(t, maxListReads, fake.calls(path))
	})

	t.Run("a link cursor that does not advance is an error", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{
			cardioPath + "/traceability-links/export": answer(http.StatusOK, `{"data":{"items":[],"nextCursor":"same"}}`),
		})
		_, err := newTestClient(fake).listLinks(t.Context(), cardioID, versionID)
		require.ErrorIs(t, err, errUndecodableResponse)
	})
}

func TestClientBoundsItsConcurrency(t *testing.T) {
	t.Parallel()

	var inFlight, highest atomic.Int32
	fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{
		cardioPath: func(w http.ResponseWriter, _ *http.Request) {
			current := inFlight.Add(1)
			defer inFlight.Add(-1)
			for seen := highest.Load(); current > seen && !highest.CompareAndSwap(seen, current); seen = highest.Load() {
			}
			time.Sleep(10 * time.Millisecond)
			_, _ = io.WriteString(w, `{"data":{}}`)
		},
	})
	cfg := testConfig(fake.server.URL)
	cfg.MaxConcurrency = 2
	c := newClient(cfg)

	done := make(chan error)
	for range 10 {
		go func() {
			_, err := c.getProject(t.Context(), cardioID)
			done <- err
		}()
	}
	for range 10 {
		require.NoError(t, <-done)
	}
	assert.Equal(t, int32(2), highest.Load())
}

func TestParseRetryAfter(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 5*time.Second, parseRetryAfter(" 5 "))
	assert.Zero(t, parseRetryAfter("-5"))
	assert.Zero(t, parseRetryAfter(""))
	assert.Zero(t, parseRetryAfter("soon"))
	assert.Zero(t, parseRetryAfter("Mon, 02 Jan 2006 15:04:05 GMT"))
	assert.InDelta(t, time.Minute, parseRetryAfter(time.Now().Add(time.Minute).UTC().Format(http.TimeFormat)), float64(5*time.Second))
}

func TestRetryPolicy(t *testing.T) {
	t.Parallel()

	policy := newRetryPolicy()
	for attempt := 1; attempt < 20; attempt++ {
		wait := policy.backoff(attempt)
		assert.GreaterOrEqual(t, wait, 700*time.Millisecond)
		assert.LessOrEqual(t, wait, 39*time.Second)
	}
	require.NoError(t, policy.sleep(t.Context(), time.Nanosecond))
}
