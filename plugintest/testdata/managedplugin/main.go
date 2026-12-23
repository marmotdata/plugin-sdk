// Command managedplugin is a Toolset over a target that something else manages, used by plugintest's own tests. Its config says what the plugin sees on the target.
package main

import (
	"context"
	"encoding/json"
	"fmt"

	pluginsdk "github.com/marmotdata/plugin-sdk"
)

type Config struct {
	pluginsdk.BaseConfig `json:",inline"`

	ManagedBy    string `json:"managed_by"`
	AllowManaged bool   `json:"allow_managed"`
}

const (
	target    = "deployment/payments/api"
	targetMRN = "mrn://asset/kubernetes/deployment/payments/api"
)

type Source struct{}

func (*Source) Validate(raw pluginsdk.RawConfig) (pluginsdk.RawConfig, error) { return raw, nil }

func (*Source) Discover(context.Context, pluginsdk.RawConfig) (*pluginsdk.DiscoveryResult, error) {
	return &pluginsdk.DiscoveryResult{}, nil
}

func (*Source) Tools() []pluginsdk.ToolSpec {
	tool := func(name string, risk pluginsdk.RiskTier, path pluginsdk.ToolPath) pluginsdk.ToolSpec {
		return pluginsdk.ToolSpec{
			Name: name, Version: 1, Title: name, Description: "Changes the target",
			Targets: []pluginsdk.TargetKind{"kubernetes/deployment"}, Reversibility: pluginsdk.ReversibilitySelfHealing, Risk: risk, Path: path,
		}
	}
	return []pluginsdk.ToolSpec{
		tool("set_image", pluginsdk.RiskCostly, ""),
		tool("restart", pluginsdk.RiskBounded, ""),
		tool("propose_image", pluginsdk.RiskBounded, pluginsdk.PathSource),
		tool("force_image", pluginsdk.RiskDestructive, pluginsdk.PathBreakGlass),
	}
}

// managed is what the plugin sees on the target. It is never nil, since this plugin always looks.
func managed(raw pluginsdk.RawConfig, tool string) ([]pluginsdk.Management, error) {
	config, err := pluginsdk.UnmarshalConfig[Config](raw)
	if err != nil {
		return nil, err
	}
	managers := []pluginsdk.Management{}
	if config.ManagedBy != "" {
		managers = append(managers, pluginsdk.Management{Manager: config.ManagedBy, Name: "payments", Evidence: "label argocd.argoproj.io/instance=payments", Survives: tool == "restart"})
	}
	if tool == "set_image" && len(managers) > 0 && !config.AllowManaged {
		return nil, fmt.Errorf("planning %s: %w", tool, &pluginsdk.ManagedError{Message: target + " is managed by " + config.ManagedBy, Managed: managers, TargetMRN: targetMRN})
	}
	return managers, nil
}

func (*Source) PlanTool(_ context.Context, raw pluginsdk.RawConfig, req pluginsdk.ToolRequest) (*pluginsdk.ToolPlan, error) {
	managers, err := managed(raw, req.Tool)
	if err != nil {
		return nil, err
	}
	plan := &pluginsdk.ToolPlan{Target: target, TargetKind: "kubernetes/deployment", Summary: req.Tool, After: json.RawMessage(`{}`), Precondition: "1", TargetMRN: targetMRN, Managed: managers}
	if req.Tool == "propose_image" {
		plan.Target, plan.TargetMRN, plan.ForMRN = "payments/deploy", "", targetMRN
	}
	return plan, nil
}

func (*Source) ExecuteTool(_ context.Context, raw pluginsdk.RawConfig, req pluginsdk.ToolRequest) (*pluginsdk.ToolResult, error) {
	if _, err := managed(raw, req.Tool); err != nil {
		return nil, err
	}
	return &pluginsdk.ToolResult{Target: target, TargetKind: "kubernetes/deployment", Summary: req.Tool, TargetMRN: targetMRN}, nil
}

func main() {
	pluginsdk.Serve(&pluginsdk.ServeConfig{
		Meta:   pluginsdk.Meta{ID: "managed", Name: "Managed", Description: "Test plugin with managed targets", Icon: "tool", Category: "test", ConfigSpec: pluginsdk.GenerateConfigSpec(Config{})},
		Source: &Source{},
	})
}
