/*
Copyright (c) 2026.

MIT License - see LICENSE file for details.
*/

package tools

import (
	"context"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

func toolPolicyReader(ctx context.Context, fallback client.Reader) client.Reader {
	if toolCtx := GetToolContext(ctx); toolCtx != nil && toolCtx.PolicyReader != nil {
		return toolCtx.PolicyReader
	}
	return fallback
}
