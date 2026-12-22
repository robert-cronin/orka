/*
Copyright (c) 2026.

MIT License - see LICENSE file for details.
*/

package taskpolicy

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	corev1alpha1 "github.com/orka-agents/orka/api/v1alpha1"
	"github.com/orka-agents/orka/internal/acp"
)

type ProviderModel struct {
	Provider Provider
	Model    string
}

func ProviderReference(taskType corev1alpha1.TaskType, ai *corev1alpha1.AISpec, agent *corev1alpha1.Agent) *corev1alpha1.ProviderReference {
	if taskType == corev1alpha1.TaskTypeAgent && IsOpenCodeAgent(agent) {
		return nil
	}
	if ai != nil && ai.ProviderRef != nil {
		return ai.ProviderRef
	}
	if agent != nil {
		return agent.Spec.ProviderRef
	}
	return nil
}

func EffectiveProviderModel(
	taskType corev1alpha1.TaskType,
	ai *corev1alpha1.AISpec,
	agent *corev1alpha1.Agent,
	provider *corev1alpha1.Provider,
	unresolved Provider,
) (Provider, string) {
	effective := unresolved
	model := ""
	openCode := IsOpenCodeAgent(agent)
	if provider != nil && !openCode {
		model = provider.Spec.DefaultModel
	}
	if agent != nil && agent.Spec.Model != nil {
		if openCode {
			effective = Provider{Type: openCodeModelProvider(agent.Spec.Model.Name)}
		} else if strings.TrimSpace(agent.Spec.Model.Provider) != "" {
			effective = Provider{Type: agent.Spec.Model.Provider}
		}
		if strings.TrimSpace(agent.Spec.Model.Name) != "" {
			model = agent.Spec.Model.Name
		}
	}
	if ai != nil && (taskType != corev1alpha1.TaskTypeAgent || !openCode) {
		if strings.TrimSpace(ai.Provider) != "" {
			effective = Provider{Type: ai.Provider}
		}
		if strings.TrimSpace(ai.Model) != "" {
			model = ai.Model
		}
	}
	if provider != nil && !openCode {
		effective = ProviderFor(provider)
	}
	return effective, model
}

func FallbackProviderModels(ctx context.Context, reader client.Reader, namespace string, agent *corev1alpha1.Agent) ([]ProviderModel, error) {
	if reader == nil || agent == nil || agent.Spec.Model == nil || len(agent.Spec.Model.Fallbacks) == 0 {
		return nil, nil
	}
	fallbacks := make([]ProviderModel, 0, len(agent.Spec.Model.Fallbacks))
	for _, fallback := range agent.Spec.Model.Fallbacks {
		if strings.TrimSpace(fallback.ProviderRef) == "" {
			continue
		}
		provider := &corev1alpha1.Provider{}
		if err := reader.Get(ctx, types.NamespacedName{Name: fallback.ProviderRef, Namespace: namespace}, provider); err != nil {
			return nil, fmt.Errorf("fallback provider %q in namespace %q: %w", fallback.ProviderRef, namespace, err)
		}
		model := strings.TrimSpace(fallback.Model)
		if model == "" {
			model = provider.Spec.DefaultModel
		}
		fallbacks = append(fallbacks, ProviderModel{Provider: ProviderFor(provider), Model: model})
	}
	return fallbacks, nil
}

func IsOpenCodeAgent(agent *corev1alpha1.Agent) bool {
	return agent != nil && agent.Spec.Runtime != nil && agent.Spec.Runtime.Type == corev1alpha1.AgentRuntimeOpencode
}

func openCodeModelProvider(name string) string {
	provider, model, ok := strings.Cut(strings.TrimSpace(name), "/")
	if !ok || strings.TrimSpace(model) == "" {
		return ""
	}
	return strings.TrimSpace(provider)
}

func RequestedAllowBash(agent *corev1alpha1.Agent, request *corev1alpha1.AgentRuntimeSpec) bool {
	if request != nil && request.AllowBash != nil {
		return *request.AllowBash
	}
	if agent != nil && agent.Spec.Runtime != nil && agent.Spec.Runtime.DefaultAllowBash != nil {
		return *agent.Spec.Runtime.DefaultAllowBash
	}
	return true
}

func RequestedAllowedTools(agent *corev1alpha1.Agent, request *corev1alpha1.AgentRuntimeSpec) []string {
	if request != nil && request.AllowedTools != nil {
		return append([]string{}, request.AllowedTools...)
	}
	if agent != nil && agent.Spec.Runtime != nil && agent.Spec.Runtime.DefaultAllowedTools != nil {
		return append([]string{}, agent.Spec.Runtime.DefaultAllowedTools...)
	}
	if IsOpenCodeAgent(agent) {
		return acp.OpenCodeDefaultAllowedTools()
	}
	return nil
}

func EffectiveRuntimeTools(agent *corev1alpha1.Agent, request *corev1alpha1.AgentRuntimeSpec, readIntent bool) ([]string, bool) {
	allowed := RequestedAllowedTools(agent, request)
	allowBash := RequestedAllowBash(agent, request)
	if agent == nil || agent.Spec.Runtime == nil {
		return allowed, allowBash
	}
	var disallowed []string
	if request != nil {
		disallowed = append(disallowed, request.DisallowedTools...)
	}
	if IsOpenCodeAgent(agent) {
		allowed, disallowed, allowBash = acp.NormalizeOpenCodeToolPolicy(readIntent, allowed, disallowed, allowBash)
		allowed = acp.OpenCodeEffectiveAllowedTools(allowed, disallowed, allowBash)
		return allowed, allowBash && slices.Contains(allowed, "bash")
	}
	if len(allowed) > 0 && !HasToolNames(allowed) {
		return allowed, allowBash
	}
	allowed, disallowed, allowBash = acp.NormalizeBuiltInRuntimeToolPolicy(
		string(agent.Spec.Runtime.Type), allowed, disallowed, allowBash,
	)
	allowed = acp.BuiltInRuntimeEffectiveAllowedTools(allowed, disallowed, allowBash)
	return allowed, acp.BuiltInRuntimeEffectiveAllowBash(allowed, disallowed, allowBash)
}

func ReadIntent(workspace *corev1alpha1.WorkspaceConfig) bool {
	return workspace == nil || workspace.Intent == "" || workspace.Intent == corev1alpha1.WorkspaceIntentRead
}

func HasToolNames(tools []string) bool {
	return slices.ContainsFunc(tools, func(tool string) bool { return strings.TrimSpace(tool) != "" })
}

func ToolsUnrestricted(tools []string) bool {
	return tools == nil || (len(tools) > 0 && !HasToolNames(tools))
}

func OutboundAccessPolicyReady(policy *corev1alpha1.OutboundAccessPolicy) bool {
	if policy == nil || !policy.DeletionTimestamp.IsZero() || policy.Status.ObservedGeneration != policy.Generation {
		return false
	}
	for _, conditionType := range []string{
		corev1alpha1.OutboundAccessPolicyConditionAccepted,
		corev1alpha1.OutboundAccessPolicyConditionResolvedRefs,
	} {
		condition := meta.FindStatusCondition(policy.Status.Conditions, conditionType)
		if condition == nil || condition.Status != metav1.ConditionTrue || condition.ObservedGeneration != policy.Generation {
			return false
		}
	}
	return true
}
