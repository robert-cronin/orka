/*
Copyright (c) 2026.

MIT License - see LICENSE file for details.
*/

package taskpolicy

import (
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	corev1alpha1 "github.com/orka-agents/orka/api/v1alpha1"
	"github.com/orka-agents/orka/internal/acp"
)

func runtimeAgent(runtime corev1alpha1.AgentCLIRuntime) *corev1alpha1.Agent {
	return &corev1alpha1.Agent{Spec: corev1alpha1.AgentSpec{Runtime: &runtime}}
}

func TestRequestedAllowedToolsKeepsNilAndEmptyApart(t *testing.T) {
	t.Parallel()
	claude := corev1alpha1.AgentRuntimeClaude
	for name, tt := range map[string]struct {
		agent   *corev1alpha1.Agent
		request *corev1alpha1.AgentRuntimeSpec
		want    []string
	}{
		"no agent":                   {want: nil},
		"agent without runtime":      {agent: &corev1alpha1.Agent{}, want: nil},
		"unset default":              {agent: runtimeAgent(corev1alpha1.AgentCLIRuntime{Type: claude}), want: nil},
		"empty default denies":       {agent: runtimeAgent(corev1alpha1.AgentCLIRuntime{Type: claude, DefaultAllowedTools: []string{}}), want: []string{}},
		"opencode unset default":     {agent: runtimeAgent(corev1alpha1.AgentCLIRuntime{Type: corev1alpha1.AgentRuntimeOpencode}), want: acp.OpenCodeDefaultAllowedTools()},
		"request without agent":      {request: &corev1alpha1.AgentRuntimeSpec{AllowedTools: []string{"Read"}}, want: []string{"Read"}},
		"empty request overrides":    {agent: runtimeAgent(corev1alpha1.AgentCLIRuntime{Type: claude, DefaultAllowedTools: []string{"Read"}}), request: &corev1alpha1.AgentRuntimeSpec{AllowedTools: []string{}}, want: []string{}},
		"unset request uses default": {agent: runtimeAgent(corev1alpha1.AgentCLIRuntime{Type: claude, DefaultAllowedTools: []string{"Read"}}), request: &corev1alpha1.AgentRuntimeSpec{}, want: []string{"Read"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, RequestedAllowedTools(tt.agent, tt.request))
		})
	}
}

func TestRequestedAllowedToolsReturnsACopy(t *testing.T) {
	t.Parallel()
	agent := runtimeAgent(corev1alpha1.AgentCLIRuntime{Type: corev1alpha1.AgentRuntimeClaude, DefaultAllowedTools: []string{"Read"}})
	RequestedAllowedTools(agent, nil)[0] = "Bash"
	require.Equal(t, []string{"Read"}, agent.Spec.Runtime.DefaultAllowedTools)
}

func TestRequestedAllowBash(t *testing.T) {
	t.Parallel()
	yes, no := true, false
	denied := runtimeAgent(corev1alpha1.AgentCLIRuntime{DefaultAllowBash: &no})
	require.True(t, RequestedAllowBash(nil, nil))
	require.True(t, RequestedAllowBash(&corev1alpha1.Agent{}, &corev1alpha1.AgentRuntimeSpec{}))
	require.False(t, RequestedAllowBash(denied, nil))
	require.True(t, RequestedAllowBash(denied, &corev1alpha1.AgentRuntimeSpec{AllowBash: &yes}))
	require.False(t, RequestedAllowBash(nil, &corev1alpha1.AgentRuntimeSpec{AllowBash: &no}))
}

func TestEffectiveRuntimeTools(t *testing.T) {
	t.Parallel()
	no := false
	for name, tt := range map[string]struct {
		agent      *corev1alpha1.Agent
		request    *corev1alpha1.AgentRuntimeSpec
		readIntent bool
		want       []string
		wantBash   bool
	}{
		"no runtime passes the request through": {
			request: &corev1alpha1.AgentRuntimeSpec{AllowedTools: []string{"Read"}}, want: []string{"Read"}, wantBash: true,
		},
		"claude narrows by disallowed": {
			agent:    runtimeAgent(corev1alpha1.AgentCLIRuntime{Type: corev1alpha1.AgentRuntimeClaude}),
			request:  &corev1alpha1.AgentRuntimeSpec{DisallowedTools: []string{"Write"}},
			want:     []string{"Bash", "Edit", "Glob", "Grep", "Read", "WebFetch", "WebSearch"},
			wantBash: true,
		},
		"claude without bash": {
			agent: runtimeAgent(corev1alpha1.AgentCLIRuntime{Type: corev1alpha1.AgentRuntimeClaude, DefaultAllowedTools: []string{"Read", "Bash"}, DefaultAllowBash: &no}),
			want:  []string{"Read"},
		},
		"blank names are kept as given": {
			agent: runtimeAgent(corev1alpha1.AgentCLIRuntime{Type: corev1alpha1.AgentRuntimeClaude, DefaultAllowedTools: []string{" "}}),
			want:  []string{" "}, wantBash: true,
		},
		"opencode empty list denies": {
			agent: runtimeAgent(corev1alpha1.AgentCLIRuntime{Type: corev1alpha1.AgentRuntimeOpencode, DefaultAllowedTools: []string{}}),
			want:  []string{},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, bash := EffectiveRuntimeTools(tt.agent, tt.request, tt.readIntent)
			require.Equal(t, tt.want, got)
			require.Equal(t, tt.wantBash, bash)
		})
	}
}

func TestEffectiveProviderModel(t *testing.T) {
	t.Parallel()
	crd := &corev1alpha1.Provider{
		ObjectMeta: metav1.ObjectMeta{Name: "prod", Namespace: "team-a"},
		Spec:       corev1alpha1.ProviderSpec{Type: "openai", DefaultModel: "default-model"},
	}
	resolved := Provider{Name: "prod", Namespace: "team-a", Type: "openai"}
	unresolved := Provider{Name: "missing", Namespace: "team-a"}
	agent := &corev1alpha1.Agent{Spec: corev1alpha1.AgentSpec{Model: &corev1alpha1.ModelConfig{Provider: "anthropic", Name: "agent-model"}}}
	openCode := runtimeAgent(corev1alpha1.AgentCLIRuntime{Type: corev1alpha1.AgentRuntimeOpencode})
	openCode.Spec.Model = &corev1alpha1.ModelConfig{Name: "openai/gpt"}
	ai := &corev1alpha1.AISpec{Provider: "google", Model: "task-model"}

	for name, tt := range map[string]struct {
		taskType  corev1alpha1.TaskType
		ai        *corev1alpha1.AISpec
		agent     *corev1alpha1.Agent
		provider  *corev1alpha1.Provider
		want      Provider
		wantModel string
	}{
		"nothing set":                         {want: unresolved},
		"provider default model":              {provider: crd, want: resolved, wantModel: "default-model"},
		"agent model":                         {agent: agent, want: Provider{Type: "anthropic"}, wantModel: "agent-model"},
		"task overrides agent":                {ai: ai, agent: agent, want: Provider{Type: "google"}, wantModel: "task-model"},
		"provider object wins over names":     {ai: ai, agent: agent, provider: crd, want: resolved, wantModel: "task-model"},
		"opencode agent task ignores ai":      {taskType: corev1alpha1.TaskTypeAgent, ai: ai, agent: openCode, provider: crd, want: Provider{Type: "openai"}, wantModel: "openai/gpt"},
		"opencode with other task type":       {taskType: corev1alpha1.TaskTypeAI, ai: ai, agent: openCode, want: Provider{Type: "google"}, wantModel: "task-model"},
		"opencode agent without model config": {taskType: corev1alpha1.TaskTypeAgent, agent: runtimeAgent(corev1alpha1.AgentCLIRuntime{Type: corev1alpha1.AgentRuntimeOpencode}), provider: crd, want: unresolved},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, model := EffectiveProviderModel(tt.taskType, tt.ai, tt.agent, tt.provider, unresolved)
			require.Equal(t, tt.want, got)
			require.Equal(t, tt.wantModel, model)
		})
	}
}

func TestProviderMatching(t *testing.T) {
	t.Parallel()
	provider := Provider{Name: "prod", Namespace: "team-a", Type: "openai"}
	for _, want := range []string{"prod", "team-a/prod", "openai", " prod "} {
		require.True(t, provider.Matches(want, "", false), want)
		require.True(t, provider.Matches(want, "team-a", true), want)
		require.False(t, provider.Matches(want, "team-b", true), want)
	}
	for _, want := range []string{"", " ", "team-b/prod", "PROD"} {
		require.False(t, provider.Matches(want, "", false), want)
	}
	require.False(t, Provider{}.Matches("", "", false))
	require.False(t, provider.Allowed(nil, "", false))
	require.True(t, provider.Allowed([]string{"other", "openai"}, "", false))

	for _, want := range []string{"gpt", "prod/gpt", "team-a/prod/gpt", "openai/gpt", " gpt "} {
		require.True(t, provider.ModelAllowed("gpt", []string{want}, "team-a", true), want)
		require.False(t, provider.ModelAllowed("gpt", []string{want}, "team-b", true), want)
	}
	require.False(t, provider.ModelAllowed("", []string{""}, "", false))
	require.False(t, Provider{}.ModelAllowed("gpt", []string{"/gpt"}, "", false))
}

func TestAgentMatching(t *testing.T) {
	t.Parallel()
	require.True(t, AgentMatches("worker", "team-a", "worker"))
	require.True(t, AgentMatches("worker", "team-a", " team-a/worker "))
	require.False(t, AgentMatches("worker", "team-a", "team-b/worker"))
	require.False(t, AgentMatches("", "team-a", ""))
	require.False(t, AgentAllowed("worker", "team-a", nil))
	require.True(t, AgentAllowed("worker", "team-a", []string{"other", "worker"}))
}

func TestToolsUnrestricted(t *testing.T) {
	t.Parallel()
	require.True(t, ToolsUnrestricted(nil))
	require.False(t, ToolsUnrestricted([]string{}))
	require.True(t, ToolsUnrestricted([]string{" "}))
	require.False(t, ToolsUnrestricted([]string{" ", "Read"}))
}
