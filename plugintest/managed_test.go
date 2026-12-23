package plugintest

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/hashicorp/go-hclog"
	goplugin "github.com/hashicorp/go-plugin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pluginsdk "github.com/marmotdata/plugin-sdk"
	"github.com/marmotdata/plugin-sdk/proto"
)

func toolCall(tool string) pluginsdk.ToolRequest {
	return pluginsdk.ToolRequest{Tool: tool, Identity: "user:alice", Origin: "task_run:1", Precondition: "1"}
}

func TestManagedTargetsRoundTrip(t *testing.T) {
	ctx := context.Background()
	bin := Build(t, "testdata/managedplugin")
	argo := pluginsdk.RawConfig{"managed_by": "argocd"}

	meta, err := bin.Meta(ctx)
	require.NoError(t, err)
	paths := map[string]pluginsdk.ToolPath{}
	for _, tool := range meta.Tools {
		paths[tool.Name] = tool.Path
	}
	assert.Equal(t, map[string]pluginsdk.ToolPath{"set_image": "", "restart": "", "propose_image": pluginsdk.PathSource, "force_image": pluginsdk.PathBreakGlass}, paths)
	assert.Equal(t, meta.ToolsDigest, pluginsdk.ManifestDigest(meta.Tools), "the host computes the digest the plugin did")

	plan, err := bin.PlanTool(ctx, argo, toolCall("force_image"))
	require.NoError(t, err)
	assert.Equal(t, "mrn://asset/kubernetes/deployment/payments/api", plan.TargetMRN)
	assert.Equal(t, []pluginsdk.Management{{Manager: "argocd", Name: "payments", Evidence: "label argocd.argoproj.io/instance=payments"}}, plan.Managed)

	plan, err = bin.PlanTool(ctx, argo, toolCall("restart"))
	require.NoError(t, err)
	require.Len(t, plan.Managed, 1)
	assert.True(t, plan.Managed[0].Survives)

	plan, err = bin.PlanTool(ctx, argo, toolCall("propose_image"))
	require.NoError(t, err)
	assert.Equal(t, "mrn://asset/kubernetes/deployment/payments/api", plan.ForMRN)
	assert.Empty(t, plan.TargetMRN)

	plan, err = bin.PlanTool(ctx, pluginsdk.RawConfig{}, toolCall("set_image"))
	require.NoError(t, err)
	assert.NotNil(t, plan.Managed, "a plugin that looked and found no manager says so")
	assert.Empty(t, plan.Managed)

	result, err := bin.ExecuteTool(ctx, argo, toolCall("restart"))
	require.NoError(t, err)
	assert.Equal(t, "mrn://asset/kubernetes/deployment/payments/api", result.TargetMRN)
}

func TestManagedRefusalRoundTrip(t *testing.T) {
	ctx := context.Background()
	bin := Build(t, "testdata/managedplugin")
	argo := pluginsdk.RawConfig{"managed_by": "argocd"}

	_, planErr := bin.PlanTool(ctx, argo, toolCall("set_image"))
	_, executeErr := bin.ExecuteTool(ctx, argo, toolCall("set_image"))
	for call, err := range map[string]error{"plan": planErr, "execute": executeErr} {
		t.Run(call, func(t *testing.T) {
			var refusal *pluginsdk.ManagedError
			require.ErrorAs(t, err, &refusal)
			assert.Equal(t, []pluginsdk.Management{{Manager: "argocd", Name: "payments", Evidence: "label argocd.argoproj.io/instance=payments"}}, refusal.Managed)
			assert.Equal(t, "mrn://asset/kubernetes/deployment/payments/api", refusal.TargetMRN)
			assert.Equal(t, "planning set_image: deployment/payments/api is managed by argocd", err.Error(), "the plugin's own words, wrapping included")
			assert.Equal(t, codes.FailedPrecondition, status.Code(err))
		})
	}

	_, err := bin.PlanTool(ctx, pluginsdk.RawConfig{"managed_by": "argocd", "allow_managed": true}, toolCall("set_image"))
	assert.NoError(t, err, "the plugin's config decides whether it refuses")
}

// A plugin built before the fields existed sends none of them, as toolplugin does, and a host reads that as not having looked.
func TestAPluginWithoutTheManagedFields(t *testing.T) {
	ctx := context.Background()
	bin := Build(t, "testdata/toolplugin")
	config := pluginsdk.RawConfig{"state_file": filepath.Join(t.TempDir(), "state.json")}
	req := toolCall("set_count")
	req.Params, req.Precondition = map[string]any{"count": 1}, "0"

	client := rawClient(t, bin)
	configJSON, reqJSON := encode(t, config), encode(t, req)
	meta, err := client.GetMeta(ctx, &proto.GetMetaRequest{})
	require.NoError(t, err)
	planned, err := client.PlanTool(ctx, &proto.PlanToolRequest{ConfigJson: configJSON, ToolJson: reqJSON})
	require.NoError(t, err)
	executed, err := client.ExecuteTool(ctx, &proto.ExecuteToolRequest{ConfigJson: configJSON, ToolJson: reqJSON})
	require.NoError(t, err)
	for _, sent := range [][]byte{meta.MetaJson, planned.PlanJson, executed.ResultJson} {
		for _, field := range []string{`"path"`, `"target_mrn"`, `"managed"`, `"for_mrn"`} {
			assert.NotContains(t, string(sent), field, "a field left out is not sent, so digests and stored plans stay as they were")
		}
	}

	var plan pluginsdk.ToolPlan
	require.NoError(t, json.Unmarshal(planned.PlanJson, &plan))
	assert.Nil(t, plan.Managed, "not looked, which is not the same as unmanaged")
	assert.Empty(t, plan.TargetMRN)

	var managed pluginsdk.Management
	require.NoError(t, json.Unmarshal([]byte(`{"manager":"argocd","evidence":"label"}`), &managed))
	assert.False(t, managed.Survives, "a manager that is not said to leave the change alone reverts it")
}

// The types of SDK v0.1.4 as a host built with it decodes them, kept here because that host cannot be linked into this test.
type (
	oldMeta struct {
		Tools       []oldToolSpec `json:"tools"`
		ToolsDigest string        `json:"tools_digest"`
	}
	oldToolSpec struct {
		Name          string                  `json:"name"`
		Version       int                     `json:"version"`
		Title         string                  `json:"title"`
		Description   string                  `json:"description"`
		Targets       []pluginsdk.TargetKind  `json:"targets"`
		Params        []pluginsdk.ToolParam   `json:"params,omitempty"`
		Reversibility pluginsdk.Reversibility `json:"reversibility"`
		Risk          pluginsdk.RiskTier      `json:"risk"`
		Inverse       string                  `json:"inverse,omitempty"`
	}
	oldToolPlan struct {
		Target       string               `json:"target"`
		TargetKind   pluginsdk.TargetKind `json:"target_kind"`
		Summary      string               `json:"summary"`
		Before       json.RawMessage      `json:"before,omitempty"`
		After        json.RawMessage      `json:"after,omitempty"`
		Diff         string               `json:"diff,omitempty"`
		Precondition string               `json:"precondition"`
		Warnings     []string             `json:"warnings,omitempty"`
	}
	oldToolResult struct {
		Target     string                 `json:"target"`
		TargetKind pluginsdk.TargetKind   `json:"target_kind"`
		Summary    string                 `json:"summary"`
		Before     json.RawMessage        `json:"before,omitempty"`
		After      json.RawMessage        `json:"after,omitempty"`
		Undo       *pluginsdk.ToolRequest `json:"undo,omitempty"`
		Warnings   []string               `json:"warnings,omitempty"`
		Output     json.RawMessage        `json:"output,omitempty"`
		Untrusted  bool                   `json:"untrusted,omitempty"`
	}
)

// A host built before the fields existed plans and executes as it did, sees break-glass tools as risk 3 and gets a refusal as an error with the plugin's words.
func TestAHostWithoutTheManagedFields(t *testing.T) {
	ctx := context.Background()
	client := rawClient(t, Build(t, "testdata/managedplugin"))
	argo := encode(t, pluginsdk.RawConfig{"managed_by": "argocd"})

	sent, err := client.GetMeta(ctx, &proto.GetMetaRequest{})
	require.NoError(t, err)
	var meta oldMeta
	require.NoError(t, json.Unmarshal(sent.MetaJson, &meta))
	require.Len(t, meta.Tools, 4)
	assert.Equal(t, "force_image", meta.Tools[3].Name)
	assert.Equal(t, pluginsdk.RiskDestructive, meta.Tools[3].Risk)

	planned, err := client.PlanTool(ctx, &proto.PlanToolRequest{ConfigJson: argo, ToolJson: encode(t, toolCall("restart"))})
	require.NoError(t, err)
	var plan oldToolPlan
	require.NoError(t, json.Unmarshal(planned.PlanJson, &plan))
	assert.Equal(t, oldToolPlan{Target: "deployment/payments/api", TargetKind: "kubernetes/deployment", Summary: "restart", After: json.RawMessage(`{}`), Precondition: "1"}, plan)

	executed, err := client.ExecuteTool(ctx, &proto.ExecuteToolRequest{ConfigJson: argo, ToolJson: encode(t, toolCall("restart"))})
	require.NoError(t, err)
	var result oldToolResult
	require.NoError(t, json.Unmarshal(executed.ResultJson, &result))
	assert.Equal(t, oldToolResult{Target: "deployment/payments/api", TargetKind: "kubernetes/deployment", Summary: "restart"}, result)

	_, err = client.PlanTool(ctx, &proto.PlanToolRequest{ConfigJson: argo, ToolJson: encode(t, toolCall("set_image"))})
	require.Error(t, err, "the plugin refuses by itself, whatever the host knows")
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Equal(t, "planning set_image: deployment/payments/api is managed by argocd", status.Convert(err).Message())
}

func encode(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	return data
}

// rawPlugin dispenses the generated client, so a test sees the bytes a host gets before this SDK's types decode them.
type rawPlugin struct {
	goplugin.NetRPCUnsupportedPlugin
}

func (rawPlugin) GRPCServer(*goplugin.GRPCBroker, *grpc.Server) error {
	return errors.New("this test only hosts")
}

func (rawPlugin) GRPCClient(_ context.Context, _ *goplugin.GRPCBroker, conn *grpc.ClientConn) (any, error) {
	return proto.NewSourceClient(conn), nil
}

func rawClient(t *testing.T, bin Binary) proto.SourceClient {
	t.Helper()
	client := goplugin.NewClient(&goplugin.ClientConfig{
		HandshakeConfig:  pluginsdk.Handshake,
		Plugins:          goplugin.PluginSet{pluginsdk.PluginSetName: rawPlugin{}},
		Cmd:              exec.Command(bin.Path), //nolint:gosec // G204: the binary this test built
		AllowedProtocols: []goplugin.Protocol{goplugin.ProtocolGRPC},
		Logger:           hclog.NewNullLogger(),
	})
	t.Cleanup(client.Kill)
	conn, err := client.Client()
	require.NoError(t, err)
	raw, err := conn.Dispense(pluginsdk.PluginSetName)
	require.NoError(t, err)
	return raw.(proto.SourceClient)
}
