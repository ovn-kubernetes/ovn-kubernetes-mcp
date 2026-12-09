// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes-MCP Contributors
// SPDX-License-Identifier: Apache-2.0

package secretfilter

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var errSecretAccess = errors.New("access to Kubernetes Secret resources is not allowed")

// BlockSecrets rejects Secret requests to the live and must-gather resource tools.
func BlockSecrets() mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "tools/call" || req == nil {
				return next(ctx, method, req)
			}
			params, ok := req.GetParams().(*mcp.CallToolParamsRaw)
			if !ok || params == nil {
				return next(ctx, method, req)
			}
			offline := false
			switch params.Name {
			case "resource-get", "resource-list":
			case "must-gather-get-resource", "must-gather-list-resources":
				offline = true
			default:
				return next(ctx, method, req)
			}
			if err := checkResource(params.Arguments, offline); err != nil {
				result := &mcp.CallToolResult{}
				result.SetError(err)
				return result, nil
			}
			return next(ctx, method, req)
		}
	}
}

func checkResource(arguments json.RawMessage, offline bool) error {
	// Match the SDK's case-sensitive field names; struct decoding would not.
	var args map[string]any
	if err := json.Unmarshal(arguments, &args); err != nil || args == nil {
		return errors.New("tool arguments must be a JSON object")
	}
	kind, ok := args["kind"].(string)
	if !ok || strings.TrimSpace(kind) == "" {
		return errors.New("kind must be a non-empty string")
	}
	if !offline {
		if value, present := args["group"]; present {
			group, ok := value.(string)
			if !ok {
				return errors.New("group must be a string")
			}
			if group != "" {
				return nil
			}
		}
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if offline {
		// Without API discovery, reject qualified Secret names conservatively.
		kind, _, _ = strings.Cut(kind, ".")
	}
	switch kind {
	case "secret", "secrets", "secretlist":
		return errSecretAccess
	}
	return nil
}
