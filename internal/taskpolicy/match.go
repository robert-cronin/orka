/*
Copyright (c) 2026.

MIT License - see LICENSE file for details.
*/

package taskpolicy

import (
	"slices"
	"strings"

	corev1alpha1 "github.com/orka-agents/orka/api/v1alpha1"
)

type Provider struct {
	Name      string
	Namespace string
	Type      string
}

func ProviderFor(provider *corev1alpha1.Provider) Provider {
	if provider == nil {
		return Provider{}
	}
	return Provider{Name: provider.Name, Namespace: provider.Namespace, Type: string(provider.Spec.Type)}
}

func (p Provider) DisplayName() string {
	if p.Name != "" {
		return QualifiedName(p.Namespace, p.Name)
	}
	return p.Type
}

func (p Provider) InTokenNamespace(tokenNamespace string, hasTokenNamespace bool) bool {
	if !hasTokenNamespace {
		return true
	}
	namespace := strings.TrimSpace(p.Namespace)
	return namespace == "" || namespace == tokenNamespace
}

func (p Provider) Matches(want, tokenNamespace string, hasTokenNamespace bool) bool {
	want = strings.TrimSpace(want)
	if want == "" || !p.InTokenNamespace(tokenNamespace, hasTokenNamespace) {
		return false
	}
	return slices.Contains(p.aliases(), want)
}

func (p Provider) Allowed(allowed []string, tokenNamespace string, hasTokenNamespace bool) bool {
	return slices.ContainsFunc(allowed, func(want string) bool {
		return p.Matches(want, tokenNamespace, hasTokenNamespace)
	})
}

func (p Provider) ModelAllowed(model string, allowed []string, tokenNamespace string, hasTokenNamespace bool) bool {
	if !p.InTokenNamespace(tokenNamespace, hasTokenNamespace) {
		return false
	}
	return slices.ContainsFunc(allowed, func(want string) bool {
		want = strings.TrimSpace(want)
		if want == "" {
			return false
		}
		return want == model || slices.ContainsFunc(p.aliases(), func(alias string) bool { return want == alias+"/"+model })
	})
}

func (p Provider) aliases() []string {
	var aliases []string
	if p.Name != "" {
		aliases = append(aliases, p.Name, QualifiedName(p.Namespace, p.Name))
	}
	if p.Type != "" {
		aliases = append(aliases, p.Type)
	}
	return aliases
}

func AgentMatches(name, namespace, want string) bool {
	want = strings.TrimSpace(want)
	if want == "" || strings.TrimSpace(name) == "" {
		return false
	}
	return name == want || QualifiedName(namespace, name) == want
}

func AgentAllowed(name, namespace string, allowed []string) bool {
	return slices.ContainsFunc(allowed, func(want string) bool { return AgentMatches(name, namespace, want) })
}

func QualifiedName(namespace, name string) string {
	if namespace == "" || name == "" {
		return name
	}
	return namespace + "/" + name
}
