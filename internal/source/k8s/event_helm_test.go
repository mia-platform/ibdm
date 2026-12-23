// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/cache"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

// helmSecretName is the name Helm gives to the Secret storing revision of release.
func helmSecretName(release string, revision int) string {
	return "sh.helm.release.v1." + release + ".v" + strconv.Itoa(revision)
}

// replayHelmRevisionSwitch replays on harness the order in which Helm writes its
// release Secrets on an upgrade or a rollback of release in team-a: the target
// revision is created with pendingStatus, the current one is superseded, the target
// is marked deployed. When filtered is true the current revision leaves the deployed
// set as the label-filtered watch reports it, a delete carrying the last deployed state;
// otherwise it is updated to superseded and then removed.
func replayHelmRevisionSwitch(t *testing.T, harness *streamHarness, release string, current, target int, pendingStatus string, filtered bool) {
	t.Helper()
	harness.create(secretsGVR, helmSecret(t, "team-a", release, target, pendingStatus), "team-a")
	if filtered {
		harness.remove(secretsGVR, "team-a", helmSecretName(release, current))
	} else {
		harness.update(secretsGVR, helmSecret(t, "team-a", release, current, "superseded"), "team-a")
		harness.remove(secretsGVR, "team-a", helmSecretName(release, current))
	}
	harness.update(secretsGVR, helmSecret(t, "team-a", release, target, "deployed"), "team-a")
}

// assertOnlyRevisionUpsert checks that the next data is the upsert of revision of
// shop, and that nothing else is emitted before a sentinel release.
func assertOnlyRevisionUpsert(t *testing.T, harness *streamHarness, revision int) {
	t.Helper()
	switched := harness.next()
	assert.Equal(t, source.DataOperationUpsert, switched.Operation)
	assert.Equal(t, "shop", switched.Values[keyName])
	assert.Equal(t, revision, switched.Values["revision"])

	// the sentinel release proves nothing else was emitted for the release.
	harness.create(secretsGVR, helmSecret(t, "team-a", "sentinel", 1, "deployed"), "team-a")
	sentinel := harness.next()
	assert.Equal(t, source.DataOperationUpsert, sentinel.Operation)
	assert.Equal(t, "sentinel", sentinel.Values[keyName])
}

func TestStartEventStreamHelmUpgradeEmitsNoDelete(t *testing.T) {
	tests := map[string]struct {
		filtered bool
	}{
		"old revision updated to superseded": {},
		"old revision reported as a delete":  {filtered: true},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			harness := startStream(t, []string{helmReleaseType}, helmSecret(t, "team-a", "shop", 1, "deployed"))
			first := harness.next()
			assert.Equal(t, 1, first.Values["revision"])
			harness.waitWatches(1)

			replayHelmRevisionSwitch(t, harness, "shop", 1, 2, helmStatusPendingUpgrade, test.filtered)
			assertOnlyRevisionUpsert(t, harness, 2)
		})
	}
}

func TestStartEventStreamHelmRollbackEmitsNoDelete(t *testing.T) {
	tests := map[string]struct {
		filtered bool
	}{
		"current revision updated to superseded": {},
		"current revision reported as a delete":  {filtered: true},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			harness := startStream(t, []string{helmReleaseType},
				helmSecret(t, "team-a", "shop", 1, "superseded"),
				helmSecret(t, "team-a", "shop", 2, "deployed"),
			)
			first := harness.next()
			assert.Equal(t, 2, first.Values["revision"])
			harness.waitWatches(1)

			replayHelmRevisionSwitch(t, harness, "shop", 2, 3, helmStatusPendingRollback, test.filtered)
			assertOnlyRevisionUpsert(t, harness, 3)
		})
	}
}

func TestStartEventStreamHelmUninstallEmitsDelete(t *testing.T) {
	harness := startStream(t, []string{helmReleaseType},
		helmSecret(t, "team-a", "shop", 1, "superseded"),
		helmSecret(t, "team-a", "shop", 2, "deployed"),
		helmSecret(t, "team-a", "blog", 4, "deployed"),
	)
	harness.nextN(2)
	harness.waitWatches(1)

	// helm uninstall: the deployed revision becomes uninstalling, then every revision is deleted.
	harness.update(secretsGVR, helmSecret(t, "team-a", "shop", 2, "uninstalling"), "team-a")
	harness.remove(secretsGVR, "team-a", helmSecretName("shop", 1))
	harness.remove(secretsGVR, "team-a", helmSecretName("shop", 2))
	deleted := harness.next()
	assert.Equal(t, source.DataOperationDelete, deleted.Operation)
	assert.Equal(t, helmReleaseType, deleted.Type)
	assert.Equal(t, "shop", deleted.Values[keyName])
	assert.Equal(t, "team-a", deleted.Values[keyNamespace])
	assert.Equal(t, testAPIServer, deleted.Values[keyAPIServer])

	// uninstall that keeps the history: the Secret only leaves the deployed set.
	harness.update(secretsGVR, helmSecret(t, "team-a", "blog", 4, "uninstalled"), "team-a")
	deleted = harness.next()
	assert.Equal(t, source.DataOperationDelete, deleted.Operation)
	assert.Equal(t, "blog", deleted.Values[keyName])

	// the sentinel release proves that exactly one delete was emitted for each release.
	harness.create(secretsGVR, helmSecret(t, "team-a", "sentinel", 1, "deployed"), "team-a")
	assert.Equal(t, "sentinel", harness.next().Values[keyName])
}

func TestStartEventStreamHelmUninstallFilteredDeleteEmitsDelete(t *testing.T) {
	harness := startStream(t, []string{helmReleaseType}, helmSecret(t, "team-a", "shop", 1, "deployed"))
	harness.next()
	harness.waitWatches(1)

	// the label-filtered watch reports the deployed revision leaving the set as a delete.
	harness.remove(secretsGVR, "team-a", helmSecretName("shop", 1))
	deleted := harness.next()
	assert.Equal(t, source.DataOperationDelete, deleted.Operation)
	assert.Equal(t, "shop", deleted.Values[keyName])
}

func TestHelmGoneLookupFailureEmitsDelete(t *testing.T) {
	setupFixedTime(t)
	client := fake.NewClientset()
	client.PrependReactor("list", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("api server unavailable")
	})
	var logs bytes.Buffer
	results := make(chan source.Data, 10)
	stream := &eventStream{ctx: t.Context(), log: logger.NewLogger(&logs), apiServer: testAPIServer, clientset: client, results: results}

	stream.helmGone(newSecretIndexer(t), helmSecret(t, "team-a", "shop", 1, "deployed"))

	close(results)
	items := collectData(results)
	require.Len(t, items, 1)
	assert.Equal(t, source.DataOperationDelete, items[0].Operation)
	assert.Equal(t, "shop", items[0].Values[keyName])
	assert.Contains(t, logs.String(), `"@level":"warn"`)
	assert.Contains(t, logs.String(), "error checking helm release revisions")
	assert.Contains(t, logs.String(), "sh.helm.release.v1.shop.v1")
	assert.NotContains(t, logs.String(), "web-chart")
}

func TestHelmGoneLookupFailsWhileStopping(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	client := fake.NewClientset()
	client.PrependReactor("list", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.Canceled
	})
	var logs bytes.Buffer
	results := make(chan source.Data)
	stream := &eventStream{ctx: ctx, log: logger.NewLogger(&logs), apiServer: testAPIServer, clientset: client, results: results}

	stream.helmGone(newSecretIndexer(t), helmSecret(t, "team-a", "shop", 1, "deployed"))
	assert.NotContains(t, logs.String(), "error checking helm release revisions")
}

func TestHelmReleaseAlive(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		live []runtime.Object
		want bool
	}{
		"no other revision": {
			live: []runtime.Object{helmSecret(t, "team-a", "shop", 1, "superseded")},
		},
		"only superseded, failed and uninstalling revisions": {
			live: []runtime.Object{
				helmSecret(t, "team-a", "shop", 1, "superseded"),
				helmSecret(t, "team-a", "shop", 2, "failed"),
				helmSecret(t, "team-a", "shop", 3, "uninstalling"),
			},
		},
		"live revisions of other releases and namespaces": {
			live: []runtime.Object{
				helmSecret(t, "team-a", "blog", 2, "deployed"),
				helmSecret(t, "team-b", "shop", 2, "pending-upgrade"),
			},
		},
		"pending upgrade": {
			live: []runtime.Object{helmSecret(t, "team-a", "shop", 2, "pending-upgrade")},
			want: true,
		},
		"pending rollback": {
			live: []runtime.Object{helmSecret(t, "team-a", "shop", 2, "pending-rollback")},
			want: true,
		},
		"pending install": {
			live: []runtime.Object{helmSecret(t, "team-a", "shop", 2, "pending-install")},
			want: true,
		},
		"deployed": {
			live: []runtime.Object{helmSecret(t, "team-a", "shop", 2, "deployed")},
			want: true,
		},
		"the gone revision itself does not count": {
			live: []runtime.Object{helmSecret(t, "team-a", "shop", 1, "deployed")},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			stream := &eventStream{ctx: t.Context(), log: nilLogger(t), clientset: fake.NewClientset(test.live...)}
			assert.Equal(t, test.want, stream.helmReleaseAlive(helmSecret(t, "team-a", "shop", 1, "deployed")))
		})
	}
}

func TestStartEventStreamHelmIgnoresNonHelmSecrets(t *testing.T) {
	harness := startStream(t, []string{helmReleaseType},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "plain"}},
	)
	harness.waitWatches(1)

	harness.create(secretsGVR, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "other"}}, "team-a")
	failed := helmSecret(t, "team-a", "broken", 1, "failed")
	harness.create(secretsGVR, failed, "team-a")
	harness.update(secretsGVR, failed, "team-a")
	harness.remove(secretsGVR, "team-a", "plain")
	harness.remove(secretsGVR, "team-a", "other")
	harness.create(secretsGVR, helmSecret(t, "team-a", "sentinel", 1, "deployed"), "team-a")

	data := harness.next()
	assert.Equal(t, source.DataOperationUpsert, data.Operation)
	assert.Equal(t, "sentinel", data.Values[keyName])
}

func TestStartEventStreamHelmUndecodableSecretIgnored(t *testing.T) {
	broken := newHelmSecret("team-a", "broken", 1, "deployed", []byte("not base64 !!"))
	harness := startStream(t, []string{helmReleaseType}, broken)
	harness.waitWatches(1)

	harness.remove(secretsGVR, "team-a", broken.Name)
	harness.create(secretsGVR, helmSecret(t, "team-a", "sentinel", 1, "deployed"), "team-a")
	assert.Equal(t, "sentinel", harness.next().Values[keyName])
}

func TestEventHandlersHelmTombstoneDelete(t *testing.T) {
	results := make(chan source.Data, 10)
	client := fake.NewClientset()
	stream := &eventStream{ctx: t.Context(), log: nilLogger(t), apiServer: testAPIServer, clientset: client, results: results}
	informer := informers.NewSharedInformerFactory(client, 0).Core().V1().Secrets().Informer()
	handler := stream.helmHandlers(informer)

	handler.OnDelete(cache.DeletedFinalStateUnknown{Key: "team-a/x", Obj: helmSecret(t, "team-a", "shop", 1, "deployed")})
	require.Len(t, results, 1)
	data := <-results
	assert.Equal(t, source.DataOperationDelete, data.Operation)
	assert.Equal(t, "shop", data.Values[keyName])

	handler.OnDelete(cache.DeletedFinalStateUnknown{Key: "team-a/x", Obj: "garbage"})
	handler.OnAdd("garbage", false)
	handler.OnUpdate("garbage", "garbage")
	assert.Empty(t, results)
}

// newSecretIndexer builds the indexer of a Secrets informer holding secrets.
func newSecretIndexer(t *testing.T, secrets ...*corev1.Secret) cache.Indexer {
	t.Helper()
	indexer := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	for _, secret := range secrets {
		require.NoError(t, indexer.Add(secret))
	}
	return indexer
}

func TestHelmReleaseRevisionSelection(t *testing.T) {
	tests := map[string]struct {
		cached    []*corev1.Secret
		gone      *corev1.Secret
		upsert    *corev1.Secret
		wantOps   []source.DataOperation
		wantRevOf int
	}{
		"deleted lower revision while a higher one remains emits nothing": {
			cached: []*corev1.Secret{helmSecret(t, "team-a", "shop", 3, "deployed")},
			gone:   helmSecret(t, "team-a", "shop", 2, "superseded"),
		},
		"deleted highest revision while a lower one remains upserts the remaining": {
			cached:    []*corev1.Secret{helmSecret(t, "team-a", "shop", 1, "deployed"), helmSecret(t, "team-a", "shop", 2, "deployed")},
			gone:      helmSecret(t, "team-a", "shop", 3, "superseded"),
			wantOps:   []source.DataOperation{source.DataOperationUpsert},
			wantRevOf: 2,
		},
		"other releases and namespaces do not keep the release alive": {
			cached: []*corev1.Secret{
				helmSecret(t, "team-a", "blog", 5, "deployed"),
				helmSecret(t, "team-b", "shop", 5, "deployed"),
				helmSecret(t, "team-a", "shop", 6, "superseded"),
			},
			gone:      helmSecret(t, "team-a", "shop", 2, "deployed"),
			wantOps:   []source.DataOperation{source.DataOperationDelete},
			wantRevOf: 2,
		},
		"upsert is skipped when a higher deployed revision exists": {
			cached: []*corev1.Secret{helmSecret(t, "team-a", "shop", 2, "deployed")},
			upsert: helmSecret(t, "team-a", "shop", 1, "deployed"),
		},
		"upsert of the highest revision is emitted": {
			cached:    []*corev1.Secret{helmSecret(t, "team-a", "shop", 1, "deployed")},
			upsert:    helmSecret(t, "team-a", "shop", 2, "deployed"),
			wantOps:   []source.DataOperation{source.DataOperationUpsert},
			wantRevOf: 2,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			setupFixedTime(t)
			results := make(chan source.Data, 10)
			stream := &eventStream{ctx: t.Context(), log: nilLogger(t), apiServer: testAPIServer, clientset: fake.NewClientset(), results: results}
			indexer := newSecretIndexer(t, test.cached...)

			if test.gone != nil {
				stream.helmGone(indexer, test.gone)
			}
			if test.upsert != nil {
				stream.helmUpsert(indexer, test.upsert)
			}

			close(results)
			items := collectData(results)
			require.Len(t, items, len(test.wantOps))
			for i, item := range items {
				assert.Equal(t, test.wantOps[i], item.Operation)
				assert.Equal(t, test.wantRevOf, item.Values["revision"])
			}
		})
	}
}

func TestHelmSecretRevision(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 12, helmSecretRevision(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{helmVersionLabel: strconv.Itoa(12)}}}))
	assert.Equal(t, 0, helmSecretRevision(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{helmVersionLabel: "x"}}}))
	assert.Equal(t, 0, helmSecretRevision(&corev1.Secret{}))
}

func TestEventHandlersHelmNoOpUpdates(t *testing.T) {
	setupFixedTime(t)
	results := make(chan source.Data, 10)
	client := fake.NewClientset()
	stream := &eventStream{ctx: t.Context(), log: nilLogger(t), apiServer: testAPIServer, clientset: client, results: results}
	informer := informers.NewSharedInformerFactory(client, 0).Core().V1().Secrets().Informer()
	handler := stream.helmHandlers(informer)

	old := versioned(helmSecret(t, "team-a", "shop", 1, "deployed"), "1")

	// same release content, only metadata churn.
	same := helmSecret(t, "team-a", "shop", 1, "deployed")
	same.Annotations = map[string]string{"note": "churn"}
	handler.OnUpdate(old, versioned(same, "2"))
	assert.Empty(t, results)

	// a different release content is emitted.
	handler.OnUpdate(old, versioned(helmSecret(t, "team-a", "shop", 2, "deployed"), "3"))
	require.Len(t, results, 1)
	assert.Equal(t, 2, (<-results).Values["revision"])

	// an undecodable side never counts as unchanged.
	broken := newHelmSecret("team-a", "shop", 1, "deployed", []byte("not base64 !!"))
	handler.OnUpdate(versioned(broken, "1"), versioned(helmSecret(t, "team-a", "shop", 1, "deployed"), "2"))
	require.Len(t, results, 1)
	<-results
	handler.OnUpdate(old, versioned(newHelmSecret("team-a", "shop", 1, "deployed", []byte("not base64 !!")), "4"))
	assert.Empty(t, results)

	// a Secret entering the deployed set is emitted even with the same content.
	handler.OnUpdate(versioned(helmSecret(t, "team-a", "shop", 1, "pending-upgrade"), "1"), versioned(helmSecret(t, "team-a", "shop", 1, "deployed"), "2"))
	assert.Len(t, results, 1)
}
