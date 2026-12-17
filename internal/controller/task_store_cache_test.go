package controller

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	corev1alpha1 "github.com/orka-agents/orka/api/v1alpha1"
	"github.com/orka-agents/orka/internal/labels"
	"github.com/orka-agents/orka/internal/store"
)

func signalStorageChange(m *ControllerEpochManager) {
	m.storageMu.Lock()
	m.notifyStorageLocked()
	m.storageMu.Unlock()
}

func settledTaskForStoreCache() *corev1alpha1.Task {
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	return &corev1alpha1.Task{
		ObjectMeta: metav1.ObjectMeta{Name: "settled", Namespace: "default", UID: "settled-uid", CreationTimestamp: metav1.NewTime(start)},
		Spec:       corev1alpha1.TaskSpec{Type: corev1alpha1.TaskTypeContainer},
		Status: corev1alpha1.TaskStatus{Phase: corev1alpha1.TaskPhaseSucceeded, Message: "done",
			StartTime: new(metav1.NewTime(start)), CompletionTime: new(metav1.NewTime(start.Add(time.Minute)))},
	}
}

func TestTaskStoreCachesRewriteAfterStorageChange(t *testing.T) {
	t.Parallel()
	task := settledTaskForStoreCache()
	r := newUnitReconciler(newTestScheme(), task, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default", UID: "namespace-uid"}})
	epochs := &ControllerEpochManager{}
	r.ControllerEpochManager = epochs
	first := setupControllerSQLiteStore(t)
	r.ExecutionEventStore = first

	require.NoError(t, r.retainUsageTask(t.Context(), task))
	require.True(t, r.recordTerminalTaskLifecycleEventIfMissing(t.Context(), task))

	second := setupControllerSQLiteStore(t)
	r.ExecutionEventStore = second
	require.NoError(t, r.retainUsageTask(t.Context(), task))
	require.True(t, r.recordTerminalTaskLifecycleEventIfMissing(t.Context(), task))
	requireStoreCacheWrites(t, second, task, 0)

	signalStorageChange(epochs)
	require.NoError(t, r.retainUsageTask(t.Context(), task))
	require.True(t, r.recordTerminalTaskLifecycleEventIfMissing(t.Context(), task))
	requireStoreCacheWrites(t, second, task, 1)
}

func requireStoreCacheWrites(t *testing.T, backend interface {
	store.ExecutionEventStore
	store.UsageStore
}, task *corev1alpha1.Task, want int) {
	t.Helper()
	events, err := backend.ListExecutionEvents(t.Context(), store.ExecutionEventFilter{
		Namespace: task.Namespace, StreamType: store.ExecutionEventStreamTypeTask, StreamID: task.Name,
		EventTypes: []string{executionEventTypeForTaskPhase(task.Status.Phase)},
	})
	require.NoError(t, err)
	require.Len(t, events, want)
	filter := store.UsageFilter{Namespaces: []string{task.Namespace}, From: task.CreationTimestamp.Add(-time.Minute),
		Until: time.Now().Add(time.Hour), AsOf: time.Now().UTC()}
	data, err := backend.LoadUsage(t.Context(), filter)
	require.NoError(t, err)
	require.Len(t, data.Tasks, want)
}

func TestTaskStoreCacheDropsWritesThatRacedAStorageChange(t *testing.T) {
	t.Parallel()
	epochs := &ControllerEpochManager{}
	var cache taskStoreCache[types.UID, int]
	observed := epochs.StorageChanged()
	signalStorageChange(epochs)
	cache.store(epochs, observed, "uid", 1)
	require.False(t, cache.contains(epochs, epochs.StorageChanged(), "uid", 1))

	cache.store(epochs, epochs.StorageChanged(), "uid", 1)
	require.True(t, cache.contains(epochs, epochs.StorageChanged(), "uid", 1))
	require.False(t, cache.contains(epochs, epochs.StorageChanged(), "uid", 2))
	signalStorageChange(epochs)
	require.False(t, cache.contains(epochs, epochs.StorageChanged(), "uid", 1))
}

func TestTaskStoreCacheMissesWhenStorageChangesAfterTheCallerSampled(t *testing.T) {
	t.Parallel()
	epochs := &ControllerEpochManager{}
	var cache taskStoreCache[types.UID, int]
	observed := epochs.StorageChanged()
	cache.store(epochs, observed, "uid", 1)
	require.True(t, cache.contains(epochs, observed, "uid", 1))
	signalStorageChange(epochs)
	require.False(t, cache.contains(epochs, observed, "uid", 1))
	require.Empty(t, cache.entries)
}

func TestTaskStoreCacheStaysBounded(t *testing.T) {
	t.Parallel()
	var cache taskStoreCache[types.UID, struct{}]
	for i := range maxTaskStoreCacheEntries + 10 {
		cache.store(nil, nil, types.UID(fmt.Sprintf("uid-%d", i)), struct{}{})
		require.LessOrEqual(t, len(cache.entries), maxTaskStoreCacheEntries)
	}
	cache.store(nil, nil, "uid-last", struct{}{})
	cache.store(nil, nil, "uid-last", struct{}{})
	require.True(t, cache.contains(nil, nil, "uid-last", struct{}{}))
}

func TestDelegatedTaskUsageIsRegisteredOnEveryReconcile(t *testing.T) {
	t.Parallel()
	task := settledTaskForStoreCache()
	task.OwnerReferences = []metav1.OwnerReference{{APIVersion: corev1alpha1.GroupVersion.String(), Kind: taskResourceKind,
		Name: "parent", UID: "parent-uid", Controller: new(true)}}
	r := newUnitReconciler(newTestScheme(), task, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default", UID: "namespace-uid"}})
	first := setupControllerSQLiteStore(t)
	r.ExecutionEventStore = first
	require.NoError(t, r.retainUsageTask(t.Context(), task))
	second := setupControllerSQLiteStore(t)
	r.ExecutionEventStore = second
	require.NoError(t, r.retainUsageTask(t.Context(), task))
	data, err := second.LoadUsage(t.Context(), store.UsageFilter{Namespaces: []string{task.Namespace},
		From: task.CreationTimestamp.Add(-time.Minute), Until: time.Now().Add(time.Hour), AsOf: time.Now().UTC()})
	require.NoError(t, err)
	require.Len(t, data.Tasks, 1)
}

func TestCachedUsageTaskStillVerifiesLiveIdentity(t *testing.T) {
	t.Parallel()
	task := settledTaskForStoreCache()
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default", UID: "namespace-uid"}}
	r := newUnitReconciler(newTestScheme(), task, namespace)
	r.ExecutionEventStore = setupControllerSQLiteStore(t)
	require.NoError(t, r.retainUsageTask(t.Context(), task))
	require.NoError(t, r.retainUsageTask(t.Context(), task))

	replacement := task.DeepCopy()
	replacement.ResourceVersion = ""
	replacement.UID = "replacement-uid"
	r.APIReader = fake.NewClientBuilder().WithScheme(newTestScheme()).WithObjects(namespace.DeepCopy(), replacement).Build()
	require.ErrorContains(t, r.retainUsageTask(t.Context(), task), "usage source identity changed")
}

type childResultReadStore struct {
	store.ResultStore
	gets map[string]int
	fail error
}

func (s *childResultReadStore) GetResult(ctx context.Context, namespace, taskName string) ([]byte, error) {
	s.gets[taskName]++
	if s.fail != nil {
		return nil, s.fail
	}
	return s.ResultStore.GetResult(ctx, namespace, taskName)
}

func TestRunningParentReadsASettledChildResultOncePerChildVersion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "parent-job", Namespace: "default"}, Status: batchv1.JobStatus{Active: 1}}
	settled := &corev1alpha1.Task{
		ObjectMeta: metav1.ObjectMeta{Name: "child-settled", Namespace: "default", UID: "child-settled-uid",
			Labels: map[string]string{labels.LabelParentTask: "parent"}},
		Spec: corev1alpha1.TaskSpec{Type: corev1alpha1.TaskTypeAI},
		Status: corev1alpha1.TaskStatus{Phase: corev1alpha1.TaskPhaseSucceeded,
			ResultRef: &corev1alpha1.ResultReference{Available: true}},
	}
	working := settled.DeepCopy()
	working.Name, working.UID, working.Status.Phase = "child-working", "child-working-uid", corev1alpha1.TaskPhaseRunning
	parent := &corev1alpha1.Task{
		ObjectMeta: metav1.ObjectMeta{Name: "parent", Namespace: "default"},
		Spec:       corev1alpha1.TaskSpec{Type: corev1alpha1.TaskTypeAI},
		Status:     corev1alpha1.TaskStatus{Phase: corev1alpha1.TaskPhaseRunning, JobName: "parent-job"},
	}
	r := newUnitReconciler(newTestScheme(), parent, job, settled, working)
	epochs := &ControllerEpochManager{}
	r.ControllerEpochManager = epochs
	results := &childResultReadStore{ResultStore: r.ResultStore, gets: map[string]int{}}
	r.ResultStore = results
	require.NoError(t, results.SaveResult(ctx, "default", settled.Name, []byte("first")))
	require.NoError(t, results.SaveResult(ctx, "default", working.Name, []byte("partial")))
	reconcile := func() []corev1alpha1.ChildTaskStatus {
		t.Helper()
		_, err := r.handleRunning(ctx, parent)
		require.NoError(t, err)
		require.Len(t, parent.Status.ChildTasks, 2)
		return parent.Status.ChildTasks
	}

	results.fail = errors.New("storage is away")
	require.Equal(t, "(result fetch error)", reconcile()[0].Result)
	results.fail = nil
	for range 3 {
		children := reconcile()
		require.Equal(t, "first", children[0].Result)
		require.Equal(t, "partial", children[1].Result)
	}
	require.Equal(t, map[string]int{settled.Name: 2, working.Name: 4}, results.gets,
		"a failed read is not kept, a settled child is read once, and a working child is read every pass")

	require.NoError(t, results.SaveResult(ctx, "default", settled.Name, []byte("second")))
	current := &corev1alpha1.Task{}
	require.NoError(t, r.Get(ctx, client.ObjectKeyFromObject(settled), current))
	current.Status.Message = "republished"
	require.NoError(t, r.Status().Update(ctx, current))
	require.Equal(t, "second", reconcile()[0].Result, "a new child version is read again")
	require.Equal(t, 3, results.gets[settled.Name])

	signalStorageChange(epochs)
	require.Equal(t, "second", reconcile()[0].Result)
	require.Equal(t, 4, results.gets[settled.Name], "a storage change drops the kept result")
	reconcile()
	require.Equal(t, 4, results.gets[settled.Name])

	require.NoError(t, r.Get(ctx, client.ObjectKeyFromObject(settled), current))
	current.Finalizers = []string{labels.TaskFinalizer}
	require.NoError(t, r.Update(ctx, current))
	require.NoError(t, r.Delete(ctx, current))
	reconcile()
	require.NoError(t, results.DeleteResult(ctx, "default", settled.Name))
	require.Equal(t, "(result fetch error)", reconcile()[0].Result, "a child that is being deleted is read on every pass")
	require.Equal(t, 6, results.gets[settled.Name])
}

type usageIdentityReads struct {
	client.Reader
	namespaces int
	tasks      int
}

func (r *usageIdentityReads) Get(ctx context.Context, key client.ObjectKey, object client.Object, options ...client.GetOption) error {
	switch object.(type) {
	case *corev1.Namespace:
		r.namespaces++
	case *corev1alpha1.Task:
		r.tasks++
	}
	return r.Reader.Get(ctx, key, object, options...)
}

func TestUsageNamespaceIdentityIsReadOncePerTaskAndTheTaskIsVerifiedEveryPass(t *testing.T) {
	t.Parallel()
	task := settledTaskForStoreCache()
	r := newUnitReconciler(newTestScheme(), task, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default", UID: "namespace-uid"}})
	epochs := &ControllerEpochManager{}
	r.ControllerEpochManager = epochs
	backend := setupControllerSQLiteStore(t)
	r.ExecutionEventStore = backend
	reads := &usageIdentityReads{Reader: r.Client}
	r.APIReader = reads

	for range 3 {
		require.NoError(t, r.retainUsageTask(t.Context(), task))
	}
	require.Equal(t, 1, reads.namespaces)
	require.Equal(t, 3, reads.tasks)
	data, err := backend.LoadUsage(t.Context(), store.UsageFilter{Namespaces: []string{task.Namespace},
		From: task.CreationTimestamp.Add(-time.Minute), Until: time.Now().Add(time.Hour), AsOf: time.Now().UTC()})
	require.NoError(t, err)
	require.Len(t, data.Tasks, 1)
	require.Equal(t, "namespace-uid", data.Tasks[0].NamespaceUID)

	other := task.DeepCopy()
	other.Name, other.UID, other.ResourceVersion = "other", "other-uid", ""
	require.NoError(t, r.Create(t.Context(), other))
	require.NoError(t, r.retainUsageTask(t.Context(), other))
	require.Equal(t, 2, reads.namespaces, "another Task reads the namespace for itself")

	signalStorageChange(epochs)
	require.NoError(t, r.retainUsageTask(t.Context(), task))
	require.Equal(t, 3, reads.namespaces, "a storage change drops the kept namespace identity")
}
