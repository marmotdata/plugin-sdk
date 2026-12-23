package plugintest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	pluginsdk "github.com/marmotdata/plugin-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestBinaryRoundTrip(t *testing.T) {
	ctx := context.Background()
	bin := Build(t, "testdata/echoplugin")

	meta, err := bin.Meta(ctx)
	require.NoError(t, err)
	assert.Equal(t, "echo", meta.ID)
	assert.False(t, meta.SupportsDataPreview, "echo has no DataFetcher")

	_, err = bin.Validate(ctx, pluginsdk.RawConfig{})
	require.Error(t, err, "missing required name must fail validation")

	validated, err := bin.Validate(ctx, pluginsdk.RawConfig{"name": "orders"})
	require.NoError(t, err)
	assert.Equal(t, "orders", validated["name"])

	// Discover runs in a fresh process; the echo plugin's Discover
	// reads state that only Validate sets, and its greeting comes from
	// an ApplyDefaults default. Both must survive the process model.
	result, err := bin.Discover(ctx, pluginsdk.RawConfig{"name": "orders"})
	require.NoError(t, err)
	require.Len(t, result.Assets, 1)
	assert.Equal(t, "orders", *result.Assets[0].Name)
	assert.Equal(t, "hello", result.Assets[0].Metadata["greeting"])

	// Discover with an invalid config must fail via the implicit
	// Validate, not panic inside Discover.
	_, err = bin.Discover(ctx, pluginsdk.RawConfig{})
	require.Error(t, err)

	// FetchSampleData on a non-DataFetcher plugin fails cleanly.
	_, _, err = bin.FetchSampleData(ctx, pluginsdk.RawConfig{"name": "orders"}, &pluginsdk.Asset{})
	require.Error(t, err)
}

func TestQueryRoundTrip(t *testing.T) {
	ctx := context.Background()
	bin := Build(t, "testdata/queryplugin")

	meta, err := bin.Meta(ctx)
	require.NoError(t, err)
	assert.True(t, meta.SupportsQuery, "Serve must detect the Querier")

	config := pluginsdk.RawConfig{"name": "warehouse"}
	plan, chunks, err := bin.Query(ctx, config, pluginsdk.QueryRequest{Statement: "SELECT * FROM orders", Identity: "user:alice"})
	require.NoError(t, err)
	require.NotNil(t, plan)
	assert.Equal(t, []string{"mrn://table/query/orders"}, plan.ReferencedMRNs)

	require.Len(t, chunks, 2)
	require.Len(t, chunks[0].Columns, 2, "the first chunk carries the schema")
	assert.Equal(t, "id", chunks[0].Columns[0].Name)
	assert.Empty(t, chunks[1].Columns)
	assert.Equal(t, "user:alice", chunks[1].Rows[0][1], "identity must reach the plugin")

	assert.Nil(t, plan.PartOf)
	assert.Nil(t, plan.CoveredBy)
	assert.False(t, plan.NamesAll, "a plan that leaves it out promises nothing")
	assert.Empty(t, plan.MarkedBy)
	plan, _, err = bin.Query(ctx, config, pluginsdk.QueryRequest{Statement: "SELECT * FROM orders_2026"})
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"mrn://table/query/orders_2026": {"mrn://table/query/orders", "mrn://table/query/sales"}}, plan.PartOf)
	assert.Equal(t, map[string][]string{"mrn://table/query/orders_2026": {"mrn://table/query/orders"}}, plan.CoveredBy)
	assert.True(t, plan.NamesAll)
	assert.Equal(t, []string{"mrn://view/query/recent_orders"}, plan.MarkedBy)

	// A plugin that cannot plan a statement returns a nil plan, not an error.
	plan, _, err = bin.Query(ctx, config, pluginsdk.QueryRequest{Statement: "unplannable"})
	require.NoError(t, err)
	assert.Nil(t, plan)

	// Validation still runs before the query.
	_, _, err = bin.Query(ctx, pluginsdk.RawConfig{}, pluginsdk.QueryRequest{Statement: "SELECT 1"})
	require.Error(t, err)
}

func TestQueryUnsupported(t *testing.T) {
	ctx := context.Background()
	bin := Build(t, "testdata/echoplugin")

	meta, err := bin.Meta(ctx)
	require.NoError(t, err)
	assert.False(t, meta.SupportsQuery)

	_, _, err = bin.Query(ctx, pluginsdk.RawConfig{"name": "orders"}, pluginsdk.QueryRequest{Statement: "SELECT 1"})
	require.Error(t, err)
}

func TestOpenRefusesMissingChecksum(t *testing.T) {
	bin := Build(t, "testdata/echoplugin")

	_, err := pluginsdk.Open(bin.Path, nil, nil)
	require.Error(t, err)
}

// A binary replaced after the host hashed it must not run.
func TestOpenRefusesSwappedBinary(t *testing.T) {
	bin := Build(t, "testdata/echoplugin")
	sum, err := pluginsdk.HashBinary(bin.Path)
	require.NoError(t, err)

	other := Build(t, "testdata/queryplugin")
	data, err := os.ReadFile(other.Path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(bin.Path, data, 0o755)) //nolint:gosec // G703: a path this test built in its own temp directory

	_, err = pluginsdk.Open(bin.Path, sum, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "checksum")
}

func TestToolRoundTrip(t *testing.T) {
	ctx := context.Background()
	bin := Build(t, "testdata/toolplugin")
	config := pluginsdk.RawConfig{"state_file": filepath.Join(t.TempDir(), "counter.json")}

	meta, err := bin.Meta(ctx)
	require.NoError(t, err)
	assert.True(t, meta.SupportsTools, "Serve must detect the Toolset")
	require.Len(t, meta.Tools, 3)
	assert.Equal(t, pluginsdk.ManifestDigest(meta.Tools), meta.ToolsDigest)

	req := pluginsdk.ToolRequest{
		Tool:     "set_count",
		Params:   map[string]any{"count": 7},
		Identity: "user:alice",
		Origin:   "task_run:1234",
		DryRun:   false, // Serve sets it for a plan whatever the caller sent
	}
	plan, err := bin.PlanTool(ctx, config, req)
	require.NoError(t, err)
	assert.Equal(t, "dry_run=true origin=task_run:1234 identity=user:alice", plan.Summary)
	assert.JSONEq(t, "0", string(plan.Before))
	assert.JSONEq(t, "7", string(plan.After))
	require.Equal(t, "0", plan.Precondition)

	// Executing without the plan's precondition is refused by the SDK.
	_, err = bin.ExecuteTool(ctx, config, req)
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	// Asking execute for a dry run is refused rather than run for real.
	dry := req
	dry.Precondition, dry.DryRun = plan.Precondition, true
	_, err = bin.ExecuteTool(ctx, config, dry)
	require.Error(t, err)

	req.Precondition = plan.Precondition
	result, err := bin.ExecuteTool(ctx, config, req)
	require.NoError(t, err)
	assert.Equal(t, "dry_run=false origin=task_run:1234 identity=user:alice", result.Summary)
	require.NotNil(t, result.Undo)
	assert.Equal(t, "set_count", result.Undo.Tool)
	assert.Equal(t, map[string]any{"count": float64(0)}, result.Undo.Params)
	assert.Empty(t, result.Undo.Origin, "whoever undoes it stamps their own origin")

	// The same precondition again is stale: the state moved on.
	_, err = bin.ExecuteTool(ctx, config, req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "changed since it was planned")

	// An undo returned for a tool not declared reversible is dropped.
	nudge := pluginsdk.ToolRequest{Tool: "nudge", Identity: "user:alice", Origin: "task_run:1234", Precondition: "1"}
	result, err = bin.ExecuteTool(ctx, config, nudge)
	require.NoError(t, err)
	assert.Nil(t, result.Undo)
	assert.NotEmpty(t, result.Warnings)
}

func TestToolOriginsRoundTrip(t *testing.T) {
	ctx := context.Background()
	bin := Build(t, "testdata/toolplugin")

	for _, kind := range []pluginsdk.OriginKind{pluginsdk.OriginTaskRun, pluginsdk.OriginChatTurn, pluginsdk.OriginMCPCall} {
		t.Run(string(kind), func(t *testing.T) {
			config := pluginsdk.RawConfig{"state_file": filepath.Join(t.TempDir(), "counter.json")}
			origin := pluginsdk.ToolOrigin{Kind: kind, ID: "1234"}.String()
			req := pluginsdk.ToolRequest{Tool: "set_count", Params: map[string]any{"count": 7}, Identity: "user:alice", Origin: origin}

			plan, err := bin.PlanTool(ctx, config, req)
			require.NoError(t, err)
			assert.Equal(t, "dry_run=true origin="+string(kind)+":1234 identity=user:alice", plan.Summary)

			req.Precondition = plan.Precondition
			result, err := bin.ExecuteTool(ctx, config, req)
			require.NoError(t, err)
			assert.Equal(t, "dry_run=false origin="+string(kind)+":1234 identity=user:alice", result.Summary)
		})
	}
}

func TestToolRequestsAreCheckedBeforeThePlugin(t *testing.T) {
	ctx := context.Background()
	bin := Build(t, "testdata/toolplugin")
	config := pluginsdk.RawConfig{"state_file": filepath.Join(t.TempDir(), "counter.json")}
	base := pluginsdk.ToolRequest{Tool: "set_count", Params: map[string]any{"count": 1}, Identity: "user:alice", Origin: "task_run:1"}

	cases := map[string]func(r *pluginsdk.ToolRequest){
		"unknown tool":     func(r *pluginsdk.ToolRequest) { r.Tool = "delete_everything" },
		"out of bounds":    func(r *pluginsdk.ToolRequest) { r.Params = map[string]any{"count": 11} },
		"unknown param":    func(r *pluginsdk.ToolRequest) { r.Params = map[string]any{"count": 1, "shell": "rm"} },
		"missing param":    func(r *pluginsdk.ToolRequest) { r.Params = nil },
		"no origin":        func(r *pluginsdk.ToolRequest) { r.Origin = "" },
		"no identity":      func(r *pluginsdk.ToolRequest) { r.Identity = "" },
		"header injection": func(r *pluginsdk.ToolRequest) { r.Origin = "task_run:1\r\nX-Evil: 1" },
		"unknown origin":   func(r *pluginsdk.ToolRequest) { r.Origin = "task:1" },
		"origin case":      func(r *pluginsdk.ToolRequest) { r.Origin = "Chat_turn:1" },
		"empty origin id":  func(r *pluginsdk.ToolRequest) { r.Origin = "chat_turn:" },
		"space in origin":  func(r *pluginsdk.ToolRequest) { r.Origin = "mcp_call:1 2" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			req := base
			mutate(&req)
			_, err := bin.PlanTool(ctx, config, req)
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, status.Code(err))
		})
	}
}

func TestLongStringParamRoundTrip(t *testing.T) {
	ctx := context.Background()
	bin := Build(t, "testdata/toolplugin")
	config := pluginsdk.RawConfig{"state_file": filepath.Join(t.TempDir(), "counter.json")}

	meta, err := bin.Meta(ctx)
	require.NoError(t, err)
	i := slices.IndexFunc(meta.Tools, func(s pluginsdk.ToolSpec) bool { return s.Name == "write_note" })
	require.GreaterOrEqual(t, i, 0)
	assert.Equal(t, pluginsdk.MaxLongStringParamLength, meta.Tools[i].Params[0].MaxLength, "the declared bound crosses the wire")

	page := strings.Repeat("A line of the page.\n", pluginsdk.MaxLongStringParamLength/20)
	page += strings.Repeat("x", pluginsdk.MaxLongStringParamLength-len(page))
	require.Len(t, page, pluginsdk.MaxLongStringParamLength)
	req := pluginsdk.ToolRequest{Tool: "write_note", Params: map[string]any{"text": page}, Identity: "user:alice", Origin: "task_run:1"}
	plan, err := bin.PlanTool(ctx, config, req)
	require.NoError(t, err)
	assert.Equal(t, fmt.Sprintf("text=%d bytes", pluginsdk.MaxLongStringParamLength), plan.Summary, "the whole value reaches the plugin")

	req.Params = map[string]any{"text": page + "x"}
	_, err = bin.PlanTool(ctx, config, req)
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "a value over the declared bound is refused before the plugin")
}

func TestToolsUnsupported(t *testing.T) {
	ctx := context.Background()
	bin := Build(t, "testdata/echoplugin")

	meta, err := bin.Meta(ctx)
	require.NoError(t, err)
	assert.False(t, meta.SupportsTools)
	assert.Empty(t, meta.ToolsDigest)

	_, err = bin.PlanTool(ctx, pluginsdk.RawConfig{"name": "orders"}, pluginsdk.ToolRequest{Tool: "x", Identity: "u", Origin: "o"})
	require.Error(t, err)
	assert.Equal(t, codes.Unimplemented, status.Code(err))
}

// A glossary term's links cross the process boundary as JSON, so they are checked against a built plugin.
func TestGlossaryTermLinksRoundTrip(t *testing.T) {
	bin := Build(t, "testdata/echoplugin")
	result, err := bin.Discover(context.Background(), pluginsdk.RawConfig{"name": "orders"})
	require.NoError(t, err)
	require.Len(t, result.GlossaryTerms, 1)
	term := result.GlossaryTerms[0]
	assert.Equal(t, []string{"Net revenue"}, term.RelatedTerms)
	assert.Equal(t, []string{"mrn://asset/table/echo/orders"}, term.AssetMRNs)
}

// The attach-only flag crosses the process boundary as JSON, so it is checked against a built plugin, set and unset.
func TestAssetAttachOnlyRoundTrip(t *testing.T) {
	bin := Build(t, "testdata/echoplugin")
	attached, err := bin.Discover(context.Background(), pluginsdk.RawConfig{"name": "orders", "attach_only": true})
	require.NoError(t, err)
	require.Len(t, attached.Assets, 1)
	assert.True(t, attached.Assets[0].AttachOnly)

	plain, err := bin.Discover(context.Background(), pluginsdk.RawConfig{"name": "orders"})
	require.NoError(t, err)
	require.Len(t, plain.Assets, 1)
	assert.False(t, plain.Assets[0].AttachOnly)
}
