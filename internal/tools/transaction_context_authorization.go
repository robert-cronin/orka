package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	corev1alpha1 "github.com/orka-agents/orka/api/v1alpha1"
	"github.com/orka-agents/orka/internal/acp"
	"github.com/orka-agents/orka/internal/agentruntimepolicy"
	"github.com/orka-agents/orka/internal/aitools"
	"github.com/orka-agents/orka/internal/taskpolicy"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const transactionSecretCredentialReadScope = "orka:secrets:credentials:read"

type childTransactionContext struct {
	agentName           string
	agentNamespace      string
	childType           corev1alpha1.TaskType
	agent               *corev1alpha1.Agent
	provider            *corev1alpha1.Provider
	providerInfo        taskpolicy.Provider
	model               string
	fallbacks           []taskpolicy.ProviderModel
	aiTools             []string
	runtimeTools        []string
	runtimeBash         bool
	runtimeProviderKind string
}

func validateChildTaskAgainstParentTransaction(ctx context.Context, k8sClient client.Reader, parent, child *corev1alpha1.Task, agentName string) error {
	if parent == nil || parent.Spec.Transaction == nil || child == nil {
		return nil
	}
	txCtx := parent.Spec.Transaction.Context
	childCtx, err := resolveChildTransactionContext(ctx, k8sClient, child, agentName)
	if err != nil {
		return err
	}
	agentName = childCtx.agentName
	agentNamespace := childCtx.agentNamespace

	if agentName == "" && child.Spec.AgentRef != nil {
		agentName = child.Spec.AgentRef.Name
	}

	if err := validateChildDependencyNamespaces(txCtx, child, agentNamespace, childCtx); err != nil {
		return err
	}
	if want := strings.TrimSpace(txCtx["taskType"]); want != "" && string(child.Spec.Type) != want {
		return fmt.Errorf("child task type %q does not match transaction context %q", child.Spec.Type, want)
	}
	if allowed, ok := transactionContextStringList(txCtx["allowedAgents"]); ok && !taskpolicy.AgentAllowed(agentName, agentNamespace, allowed) {
		return fmt.Errorf("child task agent %q is not allowed by transaction context", taskpolicy.QualifiedName(agentNamespace, agentName))
	} else if !ok {
		if want := strings.TrimSpace(txCtx["agent"]); want != "" && !taskpolicy.AgentMatches(agentName, agentNamespace, want) {
			return fmt.Errorf("child task agent %q does not match transaction context %q", taskpolicy.QualifiedName(agentNamespace, agentName), want)
		}
	}

	workspace := taskWorkspace(child)
	if workspace != nil {
		for _, credential := range []struct {
			role string
			ref  *corev1alpha1.WorkspaceCredentialReference
		}{
			{role: "source-read", ref: workspace.ReadCredentialRef},
			{role: "target-read", ref: workspace.PublicationReadCredentialRef},
			{role: "target-write", ref: workspace.PublicationWriteCredential()},
			{role: "forge", ref: workspace.ForgeCredentialRef},
			{role: "commit-sign", ref: workspace.CommitSigningCredentialRef},
		} {
			if credential.ref == nil || strings.TrimSpace(credential.ref.Name) == "" {
				continue
			}
			if !TransactionHasScope(parent.Spec.Transaction, transactionSecretCredentialReadScope) {
				return fmt.Errorf("child task %s credential %q requires transaction scope %q", credential.role, credential.ref.Name, transactionSecretCredentialReadScope)
			}
			if want := strings.TrimSpace(txCtx["secret"]); want != "" && credential.ref.Name != want {
				return fmt.Errorf("child task %s credential %q does not match transaction context %q", credential.role, credential.ref.Name, want)
			}
		}
	}
	if len(txCtx) == 0 {
		return validateChildToolCredentialConstraints(ctx, k8sClient, parent, child, childCtx)
	}
	if err := validateChildWorkspaceSelectorConstraints(txCtx, workspace); err != nil {
		return err
	}
	if err := validateChildProviderModelConstraints(txCtx, childCtx); err != nil {
		return err
	}
	if err := validateChildToolConstraints(txCtx, childCtx); err != nil {
		return err
	}
	return validateChildToolCredentialConstraints(ctx, k8sClient, parent, child, childCtx)
}

func TransactionHasScope(tx *corev1alpha1.TaskTransaction, want string) bool {
	if tx == nil || strings.TrimSpace(want) == "" {
		return false
	}
	if slices.Contains(tx.Scopes, want) {
		return true
	}
	for _, scope := range strings.FieldsFunc(tx.Scope, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' }) {
		if strings.TrimSpace(scope) == want {
			return true
		}
	}
	return false
}

func resolveChildTransactionContext(ctx context.Context, k8sClient client.Reader, child *corev1alpha1.Task, agentName string) (childTransactionContext, error) {
	childCtx := childTransactionContext{
		agentName:      agentName,
		agentNamespace: child.Namespace,
		childType:      child.Spec.Type,
	}
	if child.Spec.AgentRef != nil {
		if childCtx.agentName == "" {
			childCtx.agentName = child.Spec.AgentRef.Name
		}
		if child.Spec.AgentRef.Namespace != "" {
			childCtx.agentNamespace = child.Spec.AgentRef.Namespace
		}
	}
	if k8sClient != nil && childCtx.agentName != "" {
		agent := &corev1alpha1.Agent{}
		if err := k8sClient.Get(ctx, types.NamespacedName{Name: childCtx.agentName, Namespace: childCtx.agentNamespace}, agent); err != nil {
			if !apierrors.IsNotFound(err) {
				return childCtx, fmt.Errorf("resolve child agent %q in namespace %q: %w", childCtx.agentName, childCtx.agentNamespace, err)
			}
		} else {
			childCtx.agent = agent
		}
	}

	providerRef := taskpolicy.ProviderReference(child.Spec.Type, child.Spec.AI, childCtx.agent)
	if providerRef != nil && strings.TrimSpace(providerRef.Name) != "" {
		providerNamespace := providerRef.Namespace
		if providerNamespace == "" {
			providerNamespace = child.Namespace
		}
		childCtx.providerInfo = taskpolicy.Provider{Name: providerRef.Name, Namespace: providerNamespace}
		if k8sClient != nil {
			provider := &corev1alpha1.Provider{}
			if err := k8sClient.Get(ctx, types.NamespacedName{Name: providerRef.Name, Namespace: providerNamespace}, provider); err != nil {
				if !apierrors.IsNotFound(err) {
					return childCtx, fmt.Errorf("resolve child provider %q in namespace %q: %w", providerRef.Name, providerNamespace, err)
				}
			} else {
				childCtx.provider = provider
			}
		}
	}
	childCtx.providerInfo, childCtx.model = taskpolicy.EffectiveProviderModel(child.Spec.Type, child.Spec.AI, childCtx.agent, childCtx.provider, childCtx.providerInfo)
	runtimePolicy, err := agentruntimepolicy.ResolveRuntimeRefPolicy(ctx, k8sClient, child.Namespace, childCtx.agent)
	if err != nil {
		return childCtx, err
	}
	if runtimePolicy != nil {
		if child.Spec.AgentRuntime == nil || !slices.Equal(child.Spec.AgentRuntime.AllowedTools, runtimePolicy.AllowedTools) {
			return childCtx, fmt.Errorf("child task allowedTools do not exactly match external AgentRuntime policy")
		}
		childCtx.providerInfo = taskpolicy.Provider{Type: runtimePolicy.ProviderKind}
		childCtx.model = runtimePolicy.Model
		childCtx.runtimeProviderKind = runtimePolicy.ProviderKind
	}
	childCtx.fallbacks, err = taskpolicy.FallbackProviderModels(ctx, k8sClient, child.Namespace, childCtx.agent)
	if err != nil {
		return childCtx, fmt.Errorf("resolve child %w", err)
	}
	childCtx.aiTools = aitools.Resolve(child, childCtx.agent)
	childCtx.runtimeTools, childCtx.runtimeBash = childTransactionRuntimeTools(child, childCtx.agent)
	if runtimePolicy != nil {
		childCtx.runtimeTools = acp.BuiltInRuntimeEffectiveAllowedTools(
			runtimePolicy.AllowedTools, runtimePolicy.DisallowedTools, runtimePolicy.AllowBash,
		)
		childCtx.runtimeBash = acp.BuiltInRuntimeEffectiveAllowBash(
			runtimePolicy.AllowedTools, runtimePolicy.DisallowedTools, runtimePolicy.AllowBash,
		)
	}
	return childCtx, nil
}

func validateChildProviderModelConstraints(txCtx map[string]string, childCtx childTransactionContext) error {
	if !childHasProviderModelConstraints(txCtx) {
		return nil
	}
	tokenNamespace, hasTokenNamespace := txCtx["namespace"], strings.TrimSpace(txCtx["namespace"]) != ""
	if err := validateChildProviderModel(txCtx, childCtx.providerInfo, childCtx.model, tokenNamespace, hasTokenNamespace, ""); err != nil {
		return err
	}
	for _, fb := range childCtx.fallbacks {
		if err := validateChildProviderModel(txCtx, fb.Provider, fb.Model, tokenNamespace, hasTokenNamespace, "fallback "); err != nil {
			return err
		}
	}
	return nil
}

func childHasProviderModelConstraints(txCtx map[string]string) bool {
	for _, key := range []string{providerField, "allowedProviders", "model", "allowedModels"} {
		if strings.TrimSpace(txCtx[key]) != "" {
			return true
		}
	}
	return false
}

func validateChildProviderModel(txCtx map[string]string, provider taskpolicy.Provider, model, tokenNamespace string, hasTokenNamespace bool, prefix string) error {
	if want := strings.TrimSpace(txCtx[providerField]); want != "" && !provider.Matches(want, tokenNamespace, hasTokenNamespace) {
		return fmt.Errorf("child task %sprovider %q is not allowed by transaction context", prefix, provider.DisplayName())
	}
	if allowed, ok := transactionContextStringList(txCtx["allowedProviders"]); ok && !provider.Allowed(allowed, tokenNamespace, hasTokenNamespace) {
		return fmt.Errorf("child task %sprovider %q is not allowed by transaction context", prefix, provider.DisplayName())
	}
	if want := strings.TrimSpace(txCtx["model"]); want != "" && model != want {
		return fmt.Errorf("child task %smodel %q does not match transaction context %q", prefix, model, want)
	}
	if allowed, ok := transactionContextStringList(txCtx["allowedModels"]); ok && !provider.ModelAllowed(model, allowed, tokenNamespace, hasTokenNamespace) {
		return fmt.Errorf("child task %smodel %q is not allowed by transaction context", prefix, model)
	}
	return nil
}

func validateChildToolConstraints(txCtx map[string]string, childCtx childTransactionContext) error {
	allowed, ok := transactionContextStringList(txCtx["allowedTools"])
	if !ok {
		return nil
	}
	if taskpolicy.IsOpenCodeAgent(childCtx.agent) {
		allowed = acp.NormalizeOpenCodeAuthorizationTools(allowed)
	}
	if childCtx.childType == corev1alpha1.TaskTypeAgent && taskpolicy.ToolsUnrestricted(childCtx.runtimeTools) {
		return fmt.Errorf("child task agent runtime tools are unrestricted by task or agent while transaction context restricts allowedTools")
	}
	runtimeTools := childTransactionRuntimeToolConstraints(childCtx)
	for _, tool := range append(append([]string{}, childCtx.aiTools...), runtimeTools...) {
		tool = strings.TrimSpace(tool)
		if tool == "" {
			continue
		}
		if !slices.Contains(allowed, tool) {
			return fmt.Errorf("child task tool %q is not allowed by transaction context", tool)
		}
	}
	return nil
}

type childTransactionCredentialRequirements struct {
	requiresScope bool
	secretNames   map[string]struct{}
}

func validateChildToolCredentialConstraints(
	ctx context.Context,
	k8sClient client.Reader,
	parent, child *corev1alpha1.Task,
	childCtx childTransactionContext,
) error {
	for _, toolName := range childTransactionCustomToolNames(childCtx) {
		if k8sClient == nil {
			return fmt.Errorf("child task tool %q is unresolved because a Kubernetes client is unavailable", toolName)
		}
		tool := &corev1alpha1.Tool{}
		if err := k8sClient.Get(ctx, types.NamespacedName{Name: toolName, Namespace: child.Namespace}, tool); err != nil {
			if apierrors.IsNotFound(err) {
				return fmt.Errorf("child task tool %q is unresolved", toolName)
			}
			return fmt.Errorf("resolve child task Tool %q in namespace %q: %w", toolName, child.Namespace, err)
		}

		requirements := childTransactionCredentialRequirements{secretNames: map[string]struct{}{}}
		for _, secretName := range aitools.SubstrateMCPEgressCredentialSecretNames(tool) {
			if secretName == "" {
				return fmt.Errorf("child task tool %q has an unresolved egress credential Secret reference", toolName)
			}
			requirements.addSecret(secretName)
		}
		if tool.Spec.HTTP == nil {
			if err := validateChildTransactionCredentialRequirements(parent, fmt.Sprintf("tool %q credential", toolName), requirements); err != nil {
				return err
			}
			continue
		}
		if authSecretRef := tool.Spec.HTTP.AuthSecretRef; authSecretRef != nil {
			secretName := strings.TrimSpace(authSecretRef.Name)
			if secretName == "" {
				return fmt.Errorf("child task tool %q has an unresolved HTTP auth Secret reference", toolName)
			}
			requirements.addSecret(secretName)
		}
		if policyRef := tool.Spec.HTTP.OutboundAccessPolicyRef; policyRef != nil {
			policyName := strings.TrimSpace(policyRef.Name)
			if policyName == "" {
				return fmt.Errorf("child task tool %q has an unresolved OutboundAccessPolicy reference", toolName)
			}
			policy := &corev1alpha1.OutboundAccessPolicy{}
			if err := k8sClient.Get(ctx, types.NamespacedName{Name: policyName, Namespace: child.Namespace}, policy); err != nil {
				if apierrors.IsNotFound(err) {
					return fmt.Errorf("child task tool %q references unresolved OutboundAccessPolicy %q", toolName, policyName)
				}
				return fmt.Errorf("resolve child task Tool %q OutboundAccessPolicy %q: %w", toolName, policyName, err)
			}
			if !taskpolicy.OutboundAccessPolicyReady(policy) {
				return fmt.Errorf("child task tool %q references not-ready OutboundAccessPolicy %q", toolName, policyName)
			}
			if err := requirements.addOutboundAccessPolicy(policy); err != nil {
				return fmt.Errorf("child task tool %q OutboundAccessPolicy %q credentials: %w", toolName, policyName, err)
			}
		}
		if err := validateChildTransactionCredentialRequirements(parent, fmt.Sprintf("tool %q credential", toolName), requirements); err != nil {
			return err
		}
	}
	return nil
}

func childTransactionCustomToolNames(childCtx childTransactionContext) []string {
	builtInTools := make(map[string]struct{})
	for _, name := range KnownBuiltInToolNames() {
		builtInTools[name] = struct{}{}
	}
	seen := map[string]struct{}{}
	custom := []string{}
	toolNames := append(append([]string{}, childCtx.aiTools...), childTransactionRuntimeToolConstraints(childCtx)...)
	for _, name := range toolNames {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if _, builtIn := builtInTools[name]; builtIn || childTransactionProviderNativeToolName(childCtx, name) {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		custom = append(custom, name)
	}
	sort.Strings(custom)
	return custom
}

func childTransactionProviderNativeToolName(childCtx childTransactionContext, name string) bool {
	providerKind := childCtx.runtimeProviderKind
	if providerKind == "" && childCtx.agent != nil && childCtx.agent.Spec.Runtime != nil {
		providerKind = string(childCtx.agent.Spec.Runtime.Type)
	}
	return acp.IsBuiltInRuntimeNativeTool(providerKind, name)
}

func (requirements *childTransactionCredentialRequirements) addSecret(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	if requirements.secretNames == nil {
		requirements.secretNames = map[string]struct{}{}
	}
	requirements.secretNames[name] = struct{}{}
	requirements.requiresScope = true
}

func (requirements *childTransactionCredentialRequirements) addOutboundAccessPolicy(policy *corev1alpha1.OutboundAccessPolicy) error {
	if policy == nil {
		return fmt.Errorf("policy is unresolved")
	}
	addSecretRef := func(role string, ref *corev1alpha1.NamespacedSecretKeySelector) error {
		if ref == nil {
			return nil
		}
		name := strings.TrimSpace(ref.Name)
		if name == "" {
			return fmt.Errorf("%s Secret reference is unresolved", role)
		}
		if namespace := strings.TrimSpace(ref.Namespace); namespace != "" && namespace != policy.Namespace {
			return fmt.Errorf("%s Secret namespace %q does not match policy namespace %q", role, namespace, policy.Namespace)
		}
		requirements.addSecret(name)
		return nil
	}
	addTokenSource := func(role string, source *corev1alpha1.OutboundTokenSource) error {
		if source == nil {
			return nil
		}
		if source.Source == corev1alpha1.OutboundTokenSourceServiceAccount {
			requirements.requiresScope = true
		}
		if source.Source == corev1alpha1.OutboundTokenSourceSecretRef && source.SecretRef == nil {
			return fmt.Errorf("%s Secret reference is unresolved", role)
		}
		return addSecretRef(role, source.SecretRef)
	}
	addTLS := func(role string, tlsConfig *corev1alpha1.OutboundTLSConfig) error {
		if tlsConfig == nil {
			return nil
		}
		return addSecretRef(role, tlsConfig.CASecretRef)
	}

	if direct := policy.Spec.Direct; direct != nil {
		if err := addTokenSource("subject", &direct.Subject); err != nil {
			return err
		}
		if err := addTokenSource("actor", direct.Actor); err != nil {
			return err
		}
		if auth := direct.ClientAuthentication; auth != nil {
			if err := addSecretRef("client authentication", auth.ClientSecretRef); err != nil {
				return err
			}
			if err := addSecretRef("private-key authentication", auth.PrivateKeyRef); err != nil {
				return err
			}
		}
		if err := addTLS("token endpoint CA", direct.TokenEndpoint.TLS); err != nil {
			return err
		}
	}
	if gateway := policy.Spec.Gateway; gateway != nil {
		if err := addTLS("gateway CA", gateway.TLS); err != nil {
			return err
		}
	}
	return nil
}

func validateChildTransactionCredentialRequirements(
	parent *corev1alpha1.Task,
	description string,
	requirements childTransactionCredentialRequirements,
) error {
	if !requirements.requiresScope {
		return nil
	}
	if !TransactionHasScope(parent.Spec.Transaction, transactionSecretCredentialReadScope) {
		return fmt.Errorf("child task %s requires transaction scope %q", description, transactionSecretCredentialReadScope)
	}
	want := strings.TrimSpace(parent.Spec.Transaction.Context["secret"])
	if want == "" {
		return nil
	}
	secretNames := make([]string, 0, len(requirements.secretNames))
	for name := range requirements.secretNames {
		secretNames = append(secretNames, name)
	}
	sort.Strings(secretNames)
	for _, name := range secretNames {
		if name != want {
			return fmt.Errorf("child task %s %q does not match transaction context %q", description, name, want)
		}
	}
	return nil
}

func childTransactionRuntimeToolConstraints(childCtx childTransactionContext) []string {
	runtimeTools := append([]string{}, childCtx.runtimeTools...)
	if childTransactionRuntimeRefAgent(childCtx.agent) || taskpolicy.IsOpenCodeAgent(childCtx.agent) {
		return runtimeTools
	}
	if childCtx.childType == corev1alpha1.TaskTypeAgent && childCtx.runtimeBash {
		runtimeTools = append(runtimeTools, "Bash")
	}
	return runtimeTools
}

func childTransactionRuntimeRefAgent(agent *corev1alpha1.Agent) bool {
	return agent != nil && agent.Spec.Runtime != nil && agent.Spec.Runtime.RuntimeRef != nil &&
		strings.TrimSpace(agent.Spec.Runtime.RuntimeRef.Name) != ""
}

func childTransactionRuntimeTools(child *corev1alpha1.Task, agent *corev1alpha1.Agent) ([]string, bool) {
	if agent != nil && agent.Spec.Runtime != nil && !isBuiltInACPRuntime(agent.Spec.Runtime.Type) {
		return taskpolicy.RequestedAllowedTools(agent, child.Spec.AgentRuntime), taskpolicy.RequestedAllowBash(agent, child.Spec.AgentRuntime)
	}
	return taskpolicy.EffectiveRuntimeTools(agent, child.Spec.AgentRuntime, taskpolicy.ReadIntent(child.Spec.Workspace))
}

func transactionContextStringList(value string) ([]string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, false
	}
	var decoded []string
	if err := json.Unmarshal([]byte(value), &decoded); err == nil {
		return decoded, true
	}
	return splitCSV(value), true
}

func splitCSV(value string) []string {
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func validateChildDependencyNamespaces(txCtx map[string]string, child *corev1alpha1.Task, agentNamespace string, childCtx childTransactionContext) error {
	want := strings.TrimSpace(txCtx["namespace"])
	if want == "" {
		return nil
	}
	if child.Namespace != want {
		return fmt.Errorf("child task namespace %q does not match transaction context %q", child.Namespace, want)
	}
	if agentNamespace != "" && agentNamespace != want {
		return fmt.Errorf("child task agent namespace %q does not match transaction context %q", agentNamespace, want)
	}
	if providerNamespace := strings.TrimSpace(childCtx.providerInfo.Namespace); providerNamespace != "" && providerNamespace != want {
		return fmt.Errorf("child task provider namespace %q does not match transaction context %q", providerNamespace, want)
	}
	return nil
}

func validateChildWorkspaceSelectorConstraints(txCtx map[string]string, workspace *corev1alpha1.WorkspaceConfig) error {
	if workspace == nil {
		workspace = &corev1alpha1.WorkspaceConfig{}
	}
	for _, constraint := range []struct {
		key string
		got string
	}{
		{key: "repo", got: workspace.GitRepo},
		{key: branchField, got: workspace.Branch},
		{key: refField, got: workspace.Ref},
	} {
		if want := strings.TrimSpace(txCtx[constraint.key]); want != "" && constraint.got != want {
			return fmt.Errorf("child task workspace %s %q does not match transaction context %q", constraint.key, constraint.got, want)
		}
	}
	if strings.TrimSpace(txCtx[branchField]) != "" && strings.TrimSpace(txCtx[refField]) == "" && workspace.Ref != "" {
		return fmt.Errorf("child task workspace ref %q overrides the branch constrained by transaction context", workspace.Ref)
	}
	return nil
}
