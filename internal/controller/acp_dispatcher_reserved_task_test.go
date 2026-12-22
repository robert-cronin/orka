package controller

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	corev1alpha1 "github.com/orka-agents/orka/api/v1alpha1"
	harnessv2 "github.com/orka-agents/orka/internal/harness/v2"
	"github.com/orka-agents/orka/internal/labels"
	publisherservice "github.com/orka-agents/orka/internal/publisher/service"
	"github.com/orka-agents/orka/internal/repairbudget"
	"github.com/orka-agents/orka/internal/store"
	"github.com/orka-agents/orka/internal/store/storetest"
)

type reservedDispatchOptions struct {
	sessionBound bool
	runtime      dispatcherRuntimeServerOptions
	server       func(harnessv2.RuntimeProfile, harnessv2.ProfileDigest) *httptest.Server
	intercept    func(*reservedDispatch, http.ResponseWriter, *http.Request) bool
	task         func(*corev1alpha1.Task)
}

type reservedDispatch struct {
	*taskScopedCreateConflictFixture
	t             *testing.T
	ctx           context.Context
	creates       atomic.Int32
	prompts       atomic.Int32
	deletes       atomic.Int32
	cancelRuntime atomic.Pointer[context.CancelFunc]
}

func newReservedDispatch(t *testing.T, name string, options reservedDispatchOptions) *reservedDispatch {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	s := &reservedDispatch{t: t, ctx: ctx}
	s.taskScopedCreateConflictFixture = newTaskScopedCreateConflictFixture(t, ctx, name, "77777777-7777-7777-7777-777777777777",
		func(profile harnessv2.RuntimeProfile, digest harnessv2.ProfileDigest, _ *client.Client) *httptest.Server {
			if options.server == nil {
				options.server = func(profile harnessv2.RuntimeProfile, digest harnessv2.ProfileDigest) *httptest.Server {
					return newDispatcherRuntimeServerWithOptions(t, profile, digest, options.runtime)
				}
			}
			upstream := options.server(profile, digest)
			t.Cleanup(upstream.Close)
			return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodDelete:
					s.deletes.Add(1)
				case isRuntimePromptSubmission(r):
					s.prompts.Add(1)
				case isRuntimeSessionCreate(r):
					s.creates.Add(1)
				}
				if options.intercept == nil || !options.intercept(s, w, r) {
					upstream.Config.Handler.ServeHTTP(w, r)
				}
			}))
		}, func(task *corev1alpha1.Task) {
			if options.sessionBound {
				task.Spec.SessionRef = &corev1alpha1.SessionReference{Name: name, Create: true, Append: true}
			}
			if options.task != nil {
				options.task(task)
			}
		})
	t.Cleanup(s.stop)
	continuity, err := NewACPSessionContinuity(ACPSessionContinuityConfig{
		SessionControls: s.controlStore, Transcripts: s.controlStore, Publications: s.controlStore,
		BranchClaims: s.controlStore, Lineages: s.controlStore,
	})
	require.NoError(t, err)
	s.dispatcher.Sessions = continuity
	s.dispatcher.RateLimitRetryInterval = time.Millisecond
	s.dispatcher.runtimeContextFactory = func(parent context.Context, _ *corev1alpha1.Task) (context.Context, context.CancelFunc) {
		runtimeCtx, cancelRuntime := context.WithCancel(parent)
		s.cancelRuntime.Store(&cancelRuntime)
		return runtimeCtx, cancelRuntime
	}
	return s
}

func isRuntimePromptSubmission(r *http.Request) bool {
	return r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/prompts/") && !strings.HasSuffix(r.URL.Path, "/cancel")
}

func isRuntimeSessionCreate(r *http.Request) bool {
	return r.Method == http.MethodPut && strings.Count(r.URL.Path, "/") == 3
}

func (s *reservedDispatch) useWorkspaceCredential(reference *corev1alpha1.WorkspaceCredentialReference) string {
	s.t.Helper()
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: s.task.Namespace, Name: reference.Name},
		Data:       map[string][]byte{defaultACPWorkspaceCredentialKey: []byte("test-token")},
	}
	require.NoError(s.t, s.kubeClient.Create(s.ctx, secret))
	return secret.ResourceVersion
}

func (s *reservedDispatch) execute(changeTarget ...func(*acpDispatchTarget)) error {
	s.t.Helper()
	reserved, target, err := s.dispatcher.reserveTask(s.ctx, s.currentTask(s.t, s.ctx))
	require.NoError(s.t, err)
	require.NotNil(s.t, reserved)
	for _, change := range changeTarget {
		change(&target)
	}
	return s.dispatcher.executeReservedTask(s.ctx, reserved, target)
}

func (s *reservedDispatch) requireState(attempt store.PromptExecutionState, state corev1alpha1.TaskExecutionState, creates, prompts int32) *corev1alpha1.Task {
	s.t.Helper()
	current := s.currentTask(s.t, s.ctx)
	recorded, err := s.controlStore.GetPromptAttempt(s.ctx, s.attemptID)
	require.NoError(s.t, err)
	require.Equal(s.t, attempt, recorded.ExecutionState)
	require.Equal(s.t, state, current.Status.Execution.State)
	require.Equal(s.t, creates, s.creates.Load(), "RuntimeSession creates")
	require.Equal(s.t, prompts, s.prompts.Load(), "prompt submissions")
	pool := &corev1alpha1.RuntimePool{}
	require.NoError(s.t, s.kubeClient.Get(s.ctx, client.ObjectKey{Namespace: s.task.Namespace, Name: s.task.Status.Execution.RuntimePoolName}, pool))
	require.Empty(s.t, pool.Status.Capacity.Reservations, "RuntimePool capacity must be released")
	return current
}

func newDispatchTestPublisher(t *testing.T, handler http.HandlerFunc) *publisherservice.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	publisherClient, err := publisherservice.NewClient(publisherservice.ClientConfig{
		BaseURL: server.URL, BearerToken: []byte(strings.Repeat("b", 32)),
		CapabilitySecret: []byte(strings.Repeat("c", 32)), HTTPClient: server.Client(),
	})
	require.NoError(t, err)
	return publisherClient
}

func rewriteDispatchResponse[T any](w http.ResponseWriter, r *http.Request, next http.Handler, rewrite func(*T)) {
	recorder := httptest.NewRecorder()
	next.ServeHTTP(recorder, r)
	var response T
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		http.Error(w, "decode upstream response", http.StatusBadGateway)
		return
	}
	rewrite(&response)
	writeDispatcherJSONStatus(w, recorder.Code, response)
}

func TestReservedTaskRefusesRuntimePoolImageDrift(t *testing.T) {
	t.Parallel()
	s := newReservedDispatch(t, "pool-image-drift", reservedDispatchOptions{})
	require.Error(t, s.execute(func(target *acpDispatchTarget) {
		target.pool = target.pool.DeepCopy()
		target.pool.Spec.Runtime.Image = "docker.io/example/other@sha256:" + strings.Repeat("b", 64)
	}))
	s.requireState(store.PromptExecutionReserved, corev1alpha1.TaskExecutionStateReserved, 0, 0)
}

func TestReservedTaskRefusesGatewaySession(t *testing.T) {
	t.Parallel()
	s := newReservedDispatch(t, "gateway-owned-session", reservedDispatchOptions{sessionBound: true})
	require.NoError(t, s.controlStore.CreateSession(s.ctx, &store.SessionRecord{
		Namespace: s.task.Namespace, Name: s.task.Spec.SessionRef.Name, SessionType: store.SessionTypeGateway,
	}))
	require.NoError(t, s.execute())
	current := s.requireState(store.PromptExecutionFailed, corev1alpha1.TaskExecutionStateFailed, 0, 0)
	require.Equal(t, corev1alpha1.TaskPhaseFailed, current.Status.Phase)
	require.Equal(t, gatewaySessionReason, current.Status.Execution.Reason)
}

func TestReservedTaskPublicationPreconditions(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name        string
		mergeSHA    string
		conflicts   []string
		unavailable bool
		reason      corev1alpha1.TaskExecutionReason
	}{
		{name: "comment-unsupported", reason: corev1alpha1.TaskExecutionReasonPublicationCapabilityUnavailable},
		{name: "publisher-unavailable", unavailable: true, reason: corev1alpha1.TaskExecutionReasonAtCapacity},
		{name: "merge-unsupported", mergeSHA: strings.Repeat("2", 40), reason: corev1alpha1.TaskExecutionReasonPublicationCapabilityUnavailable},
		{name: "merge-conflict-outside-allowed-paths", mergeSHA: strings.Repeat("2", 40), conflicts: []string{"docs/denied.md"},
			reason: corev1alpha1.TaskExecutionReason(repairbudget.ReasonWorkspaceMergeRejected)},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			mergeSupported := test.conflicts != nil
			s := newReservedDispatch(t, test.name, reservedDispatchOptions{
				server: func(profile harnessv2.RuntimeProfile, digest harnessv2.ProfileDigest) *httptest.Server {
					runtime := newDispatcherRuntimeServerWithOptions(t, profile, digest, dispatcherRuntimeServerOptions{supportsPublicationFinalization: true})
					upstream := runtime.Config.Handler
					runtime.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.URL.Path != harnessv2.CapabilitiesPath {
							upstream.ServeHTTP(w, r)
							return
						}
						rewriteDispatchResponse(w, r, upstream, func(response *harnessv2.CapabilitiesResponse) {
							response.SupportsWorkspaceMerge = mergeSupported
						})
					})
					return runtime
				},
				task: func(task *corev1alpha1.Task) {
					task.Spec.Workspace = publicationCapabilityTestWorkspace()
					task.Spec.Workspace.MergeSHA = test.mergeSHA
					task.Spec.Workspace.AllowedPaths = []string{"src/**"}
					if test.mergeSHA == "" {
						task.Spec.Workspace.Publication = &corev1alpha1.TaskPublicationSpec{Comment: &corev1alpha1.TaskPublicationCommentSpec{
							Source: corev1alpha1.TaskPublicationCommentSourceTaskResult, PullRequestNumber: 42,
						}}
					}
				},
			})
			publication := s.useWorkspaceCredential(s.task.Spec.Workspace.PublicationCredentialRef)
			forge := s.useWorkspaceCredential(s.task.Spec.Workspace.ForgeCredentialRef)
			current := s.currentTask(t, s.ctx)
			current.Status.Execution.PublicationCredentialResourceVersion = publication
			current.Status.Execution.ForgeCredentialResourceVersion = forge
			require.NoError(t, s.kubeClient.Status().Update(s.ctx, current))
			upstream := newDispatcherPublisherServer(t, "", "", testControlDigestForDispatcher("bundle"), dispatcherPublisherServerOptions{
				workspaceMerge: &harnessv2.WorkspaceMerge{
					Revision: test.mergeSHA, Conflicts: test.conflicts,
					Artifact: harnessv2.ArtifactReference{Digest: testControlDigestForDispatcher("merge"), SizeBytes: 64, MediaType: "application/x-tar"},
				},
			})
			t.Cleanup(upstream.Close)
			s.dispatcher.ArtifactCapabilitySecret = []byte(strings.Repeat("d", 32))
			s.dispatcher.Publisher = newDispatchTestPublisher(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case test.unavailable:
					w.WriteHeader(http.StatusServiceUnavailable)
				case r.URL.Path == publisherservice.CapabilitiesPath:
					rewriteDispatchResponse(w, r, upstream.Config.Handler, func(response *publisherservice.CapabilitiesResponse) {
						response.BaseMerge = mergeSupported
					})
				default:
					upstream.Config.Handler.ServeHTTP(w, r)
				}
			})
			require.NoError(t, s.execute())
			attempt, state := store.PromptExecutionFailed, corev1alpha1.TaskExecutionStateFailed
			if test.unavailable {
				attempt, state = store.PromptExecutionReserved, corev1alpha1.TaskExecutionStateReserved
			}
			current = s.requireState(attempt, state, 0, 0)
			require.Equal(t, test.reason, current.Status.Execution.Reason)
		})
	}
}

func TestReservedTaskCancelledDuringRuntimeSessionCreation(t *testing.T) {
	t.Parallel()
	for _, sessionBound := range []bool{false, true} {
		name := map[bool]string{false: "task", true: "session"}[sessionBound]
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newReservedDispatch(t, "cancelled-create-"+name, reservedDispatchOptions{
				sessionBound: sessionBound,
				runtime: dispatcherRuntimeServerOptions{
					rejectCreate: func(harnessv2.CreateRuntimeSessionRequest) (int, *harnessv2.ErrorResponse, bool) {
						return http.StatusConflict, digestConflictErrorResponse(), true
					},
				},
				intercept: func(s *reservedDispatch, _ http.ResponseWriter, r *http.Request) bool {
					if r.URL.Path == harnessv2.StatusPath && s.creates.Load() == 1 {
						(*s.cancelRuntime.Load())()
					}
					return false
				},
			})
			require.NoError(t, s.execute())
			current := s.requireState(store.PromptExecutionCancelled, corev1alpha1.TaskExecutionStateCancelled, 1, 0)
			require.Equal(t, corev1alpha1.TaskPhaseCancelled, current.Status.Phase)
			if !sessionBound {
				require.Equal(t, int32(1), s.deletes.Load(), "the resident RuntimeSession must be deleted")
			}
		})
	}
}

func TestReservedTaskKeepsItsSessionWhenRuntimeIsAtCapacity(t *testing.T) {
	t.Parallel()
	s := newReservedDispatch(t, "session-create-capacity", reservedDispatchOptions{
		sessionBound: true,
		runtime: dispatcherRuntimeServerOptions{
			rejectCreate: func(harnessv2.CreateRuntimeSessionRequest) (int, *harnessv2.ErrorResponse, bool) {
				return http.StatusTooManyRequests, promptRateLimitResponse(), false
			},
		},
	})
	require.NoError(t, s.execute())
	current := s.requireState(store.PromptExecutionReserved, corev1alpha1.TaskExecutionStateReserved, 1, 0)
	require.Equal(t, corev1alpha1.TaskExecutionReasonWaitingForCapacity, current.Status.Execution.Reason)
	require.NotEmpty(t, current.Status.Execution.RuntimeSessionUID)
	require.Equal(t, int64(1), current.Status.Execution.RuntimeSessionGeneration)
}

func promptRateLimitResponse() *harnessv2.ErrorResponse {
	return &harnessv2.ErrorResponse{
		Protocol: harnessv2.ProtocolVersion, Code: harnessv2.ErrorCodeRateLimited, Message: "at capacity", Retryable: true,
	}
}

func TestReservedTaskRateLimitedPrompt(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name         string
		sessionBound bool
		cancel       bool
		replace      bool
		prompts      int32
		attempt      store.PromptExecutionState
		state        corev1alpha1.TaskExecutionState
	}{
		{name: "task-admitted-on-retry", prompts: 2, attempt: store.PromptExecutionSucceeded, state: corev1alpha1.TaskExecutionStateSucceeded},
		{name: "session-admitted-on-retry", sessionBound: true, prompts: 2, attempt: store.PromptExecutionSucceeded, state: corev1alpha1.TaskExecutionStateSucceeded},
		{name: "cancelled-while-waiting", cancel: true, prompts: 1, attempt: store.PromptExecutionCancelled, state: corev1alpha1.TaskExecutionStateCancelled},
		{name: "runtime-replaced-while-waiting", replace: true, prompts: 1, attempt: store.PromptExecutionFailed, state: corev1alpha1.TaskExecutionStateFailed},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			s := newReservedDispatch(t, test.name, reservedDispatchOptions{
				sessionBound: test.sessionBound,
				intercept: func(s *reservedDispatch, w http.ResponseWriter, r *http.Request) bool {
					if !isRuntimePromptSubmission(r) || s.prompts.Load() != 1 {
						return false
					}
					if test.replace {
						s.replaceRuntimeInstance()
					}
					writeDispatcherJSONStatus(w, http.StatusTooManyRequests, promptRateLimitResponse())
					return true
				},
			})
			if test.cancel {
				s.cancelWhenWaitingForCapacity()
			}
			require.NoError(t, s.execute())
			s.requireState(test.attempt, test.state, 1, test.prompts)
			if !test.sessionBound {
				require.Equal(t, int32(1), s.deletes.Load(), "the task-scoped RuntimeSession must be deleted")
			}
		})
	}
}

func (s *reservedDispatch) cancelWhenWaitingForCapacity() {
	s.dispatcher.Client = interceptor.NewClient(s.kubeClient.(client.WithWatch), interceptor.Funcs{
		SubResourcePatch: func(ctx context.Context, c client.Client, subResource string, object client.Object, patch client.Patch, options ...client.SubResourcePatchOption) error {
			err := c.SubResource(subResource).Patch(ctx, object, patch, options...)
			task, ok := object.(*corev1alpha1.Task)
			if ok && task.Status.Execution != nil && task.Status.Execution.Reason == corev1alpha1.TaskExecutionReasonWaitingForCapacity {
				(*s.cancelRuntime.Load())()
			}
			return err
		},
	})
}

func (s *reservedDispatch) replaceRuntimeInstance() {
	pool := &corev1alpha1.RuntimePool{}
	err := s.kubeClient.Get(s.ctx, client.ObjectKey{Namespace: s.task.Namespace, Name: s.task.Status.Execution.RuntimePoolName}, pool)
	if err == nil {
		pool.Status.ActiveInstance.RuntimeInstanceID = "pod-uid.next-boot"
		pool.Status.ActiveInstance.BootID = "next-boot"
		err = s.kubeClient.Status().Update(s.ctx, pool)
	}
	if err != nil {
		s.t.Errorf("replace RuntimePool instance: %v", err)
	}
}

type unrecordedAcceptanceStore struct {
	*sealedControlTestStore
}

func (s *unrecordedAcceptanceStore) StepPromptAttemptExecution(ctx context.Context, step store.PromptAttemptExecutionStep) error {
	if step.To == store.PromptExecutionAccepted {
		return errors.New("prompt attempt store unavailable")
	}
	return s.sealedControlTestStore.StepPromptAttemptExecution(ctx, step)
}

func TestReservedTaskOutcomeIsUnknownWhenAcceptanceIsNotRecorded(t *testing.T) {
	t.Parallel()
	s := newReservedDispatch(t, "acceptance-not-recorded", reservedDispatchOptions{})
	s.dispatcher.Store = &unrecordedAcceptanceStore{sealedControlTestStore: s.controlStore}
	require.NoError(t, s.execute())
	current := s.requireState(store.PromptExecutionOutcomeUnknown, corev1alpha1.TaskExecutionStateOutcomeUnknown, 1, 1)
	require.Equal(t, corev1alpha1.TaskExecutionOutcomeOutcomeUnknown, current.Status.Execution.Outcome)
	require.Nil(t, current.Status.ResultRef)
	require.Equal(t, int32(1), s.deletes.Load(), "RuntimeSession deletes")
}

func TestReservedTaskUnpublishedWorkspaceIsSettledAndReleased(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		refuse   string
		status   int
		phase    corev1alpha1.TaskPhase
		delivery corev1alpha1.TaskDeliveryState
		terminal harnessv2.PublicationTerminalState
	}{
		{name: "credential-refused", refuse: publisherservice.PublicationPreflightPath, status: http.StatusForbidden, phase: corev1alpha1.TaskPhaseFailed,
			delivery: corev1alpha1.TaskDeliveryStateCredentialBlocked, terminal: harnessv2.PublicationTerminalCredentialBlocked},
		{name: "preparation-refused", refuse: publisherservice.PublicationPreparePath, status: http.StatusConflict, phase: corev1alpha1.TaskPhaseFailed,
			delivery: corev1alpha1.TaskDeliveryStateDeliveryConflict, terminal: harnessv2.PublicationTerminalPreparationFailed},
		{name: "cancelled-before-push", phase: corev1alpha1.TaskPhaseCancelled,
			delivery: corev1alpha1.TaskDeliveryStateCancelledBeforePublish, terminal: harnessv2.PublicationTerminalCancelledBeforePublish},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			credential := &corev1alpha1.WorkspaceCredentialReference{Name: "workspace-credential"}
			var finalized atomic.Pointer[harnessv2.FinalizeRuntimeSessionPublicationRequest]
			s := newReservedDispatch(t, test.name, reservedDispatchOptions{
				server: func(profile harnessv2.RuntimeProfile, digest harnessv2.ProfileDigest) *httptest.Server {
					return newDispatcherWriteRuntimeServer(t, profile, digest, &atomic.Bool{},
						func(request harnessv2.FinalizeRuntimeSessionPublicationRequest) { finalized.Store(&request) }, nil)
				},
				task: func(task *corev1alpha1.Task) {
					task.Spec.Workspace = &corev1alpha1.WorkspaceConfig{
						Intent: corev1alpha1.WorkspaceIntentWrite, GitRepo: "https://github.com/orka-agents/orka.git", Ref: defaultACPSourceBranch,
						ReadCredentialRef: credential, PublicationGitRepo: "https://github.com/orka-agents/orka.git",
						PublicationReadCredentialRef: credential, PublicationCredentialRef: credential,
					}
				},
			})
			version := s.useWorkspaceCredential(credential)
			current := s.currentTask(t, s.ctx)
			current.Status.Execution.ReadCredentialResourceVersion = version
			current.Status.Execution.PublicationReadCredentialResourceVersion = version
			current.Status.Execution.PublicationCredentialResourceVersion = version
			require.NoError(t, s.kubeClient.Status().Update(s.ctx, current))
			var published atomic.Bool
			upstream := newDispatcherPublisherServer(t, strings.Repeat("2", 40), strings.Repeat("3", 40), testControlDigestForDispatcher("bundle"),
				dispatcherPublisherServerOptions{
					inspectPrepare: func(publisherservice.PublicationPrepareRequest) {
						task := &corev1alpha1.Task{}
						err := s.kubeClient.Get(s.ctx, client.ObjectKeyFromObject(s.task), task)
						if err == nil {
							metav1.SetMetaDataAnnotation(&task.ObjectMeta, labels.AnnotationCancelRequested, "cancelled by the owner")
							err = s.kubeClient.Update(s.ctx, task)
						}
						if err != nil {
							t.Errorf("request cancellation: %v", err)
						}
					},
					inspectPublish: func(publisherservice.PublicationPublishRequest) { published.Store(true) },
				})
			t.Cleanup(upstream.Close)
			s.dispatcher.ArtifactCapabilitySecret = []byte(strings.Repeat("d", 32))
			s.dispatcher.ArtifactReservations = acceptingArtifactReservations{}
			s.dispatcher.Publisher = newDispatchTestPublisher(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == test.refuse {
					writeDispatcherJSONStatus(w, test.status, publisherservice.ErrorResponse{Code: "refused", Message: "refused"})
					return
				}
				upstream.Config.Handler.ServeHTTP(w, r)
			})
			require.NoError(t, s.execute())
			current = s.requireState(store.PromptExecutionSucceeded, corev1alpha1.TaskExecutionStateSucceeded, 1, 1)
			require.Equal(t, test.phase, current.Status.Phase)
			require.Equal(t, test.delivery, current.Status.Delivery.State)
			require.False(t, published.Load(), "the branch must not be pushed")
			require.NotNil(t, finalized.Load())
			require.Equal(t, test.terminal, finalized.Load().TerminalState)
			require.Equal(t, int32(1), s.deletes.Load(), "RuntimeSession deletes")
		})
	}
}

func TestReservedTaskRefusesUnprovenNativeRestoration(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		rewrite func(*harnessv2.StatusResponse)
	}{
		{name: "session-absent", rewrite: func(response *harnessv2.StatusResponse) {
			response.Sessions = nil
			response.Pressure.ResidentSessions = 0
		}},
		{name: "restoration-absent", rewrite: func(response *harnessv2.StatusResponse) {
			for index := range response.Sessions {
				response.Sessions[index].NativeRestoration = nil
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			var creates, prompts atomic.Int32
			fixture, _ := newNativeRecoveryFixture(t, ctx, "unproven-"+test.name, storetest.NativeSessionSnapshot(t, "restored conversation"), nil,
				func(next http.Handler) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if isRuntimeSessionCreate(r) {
							creates.Add(1)
						}
						if isRuntimePromptSubmission(r) {
							prompts.Add(1)
						}
						if r.URL.Path == harnessv2.StatusPath && creates.Load() == 2 {
							rewriteDispatchResponse(w, r, next, test.rewrite)
							return
						}
						next.ServeHTTP(w, r)
					})
				})
			defer fixture.stop()
			dispatchQueuedTask(ctx, t, fixture.dispatcher, fixture.task)
			require.Equal(t, corev1alpha1.TaskPhaseSucceeded, fixture.currentTask(t, ctx).Status.Phase)
			next := newNativeRecoveryContinuation(t, ctx, fixture, "unproven-next", "88888888-8888-8888-8888-888888888888", "prompt-unproven")
			reserved, target, err := fixture.dispatcher.reserveTask(ctx, next)
			require.NoError(t, err)
			require.NotNil(t, reserved)
			require.ErrorIs(t, fixture.dispatcher.executeReservedTask(ctx, reserved, target), store.ErrConflict)
			require.Equal(t, int32(2), creates.Load())
			require.Equal(t, int32(1), prompts.Load(), "an unproven restoration must not receive a prompt")
		})
	}
}
