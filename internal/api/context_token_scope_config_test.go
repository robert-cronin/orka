/*
Copyright (c) 2026.

MIT License - see LICENSE file for details.
*/

package api

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestContextTokenAuthorizationConfigScopeDefaultsAndOverrides(t *testing.T) {
	t.Parallel()
	defaults := map[string][]string{
		"TaskCreateScopes":           {"orka:tasks:create"},
		"TaskReadScopes":             {"orka:tasks:get"},
		"TaskListScopes":             {"orka:tasks:list"},
		"TaskDeleteScopes":           {"orka:tasks:delete"},
		"TaskUpdateScopes":           {defaultTaskUpdateScope},
		"ToolReadScopes":             {"orka:tools:read"},
		"ToolUseScopes":              {"orka:tools:use"},
		"ProviderUseScopes":          {"orka:providers:use"},
		"SecretReadScopes":           {"orka:secrets:read"},
		"SecretCredentialReadScopes": {"orka:secrets:credentials:read"},
		"AgentReadScopes":            {"orka:agents:read"},
		"AgentWriteScopes":           {"orka:agents:write"},
		"MemoryReadScopes":           {"orka:memory:read"},
		"MemoryWriteScopes":          {"orka:memory:write"},
		"SessionReadScopes":          {"orka:sessions:read"},
		"SessionWriteScopes":         {"orka:sessions:write"},
		"SecurityReadScopes":         {"orka:security:read"},
		"SecurityWriteScopes":        {"orka:security:write"},
		"MonitorReadScopes":          {"orka:monitors:read"},
		"MonitorWriteScopes":         {"orka:monitors:write"},
		"MonitorOperateScopes":       {"orka:monitors:operate"},
		"SkillReadScopes":            {"orka:skills:read"},
		"SkillWriteScopes":           {"orka:skills:write"},
		"GatewayReadScopes":          {"orka:gateways:read"},
		"GatewayOperateScopes":       {"orka:gateways:operate"},
		"ConfigMapReadScopes":        {"orka:configmaps:read"},
		"ConnectorReadScopes":        {"orka:connectors:read"},
		"ConnectorManageScopes":      {"orka:connectors:manage"},
	}
	optionsType := reflect.TypeFor[ContextTokenAuthorizationConfigOptions]()
	require.Equal(t, len(defaults)+1, optionsType.NumField())
	require.Equal(t, len(defaults)+1, reflect.TypeFor[ContextTokenAuthorizationConfig]().NumField())

	for overridden := range defaults {
		opts := ContextTokenAuthorizationConfigOptions{Mode: " Enforce "}
		reflect.ValueOf(&opts).Elem().FieldByName(overridden).SetString("custom:one, custom:two")
		cfg, err := NewContextTokenAuthorizationConfig(opts)
		require.NoError(t, err)
		require.Equal(t, ContextTokenAuthorizationModeEnforce, cfg.Mode)
		for name, want := range defaults {
			if name == overridden {
				want = []string{"custom:one", "custom:two"}
			}
			require.Equal(t, want, reflect.ValueOf(cfg).FieldByName(name).Interface(), "%s with %s overridden", name, overridden)
		}
	}
}
