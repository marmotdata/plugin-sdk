package plugintest

import (
	"context"
	"os"
	"path/filepath"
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
	require.NoError(t, os.WriteFile(bin.Path, data, 0o755))

	_, err = pluginsdk.Open(bin.Path, sum, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "checksum")
}

func TestActionRoundTrip(t *testing.T) {
	ctx := context.Background()
	bin := Build(t, "testdata/actionplugin")
	config := pluginsdk.RawConfig{"state_file": filepath.Join(t.TempDir(), "counter.json")}

	meta, err := bin.Meta(ctx)
	require.NoError(t, err)
	assert.True(t, meta.SupportsActions, "Serve must detect the Actor")
	require.Len(t, meta.Actions, 2)
	assert.Equal(t, pluginsdk.ManifestDigest(meta.Actions), meta.ActionsDigest)

	req := pluginsdk.ActionRequest{
		Action:   "set_count",
		Params:   map[string]any{"count": 7},
		Identity: "user:alice",
		Origin:   "task_run:1234",
		DryRun:   false, // Serve sets it for a plan whatever the caller sent
	}
	plan, err := bin.PlanAction(ctx, config, req)
	require.NoError(t, err)
	assert.Equal(t, "dry_run=true origin=task_run:1234 identity=user:alice", plan.Summary)
	assert.JSONEq(t, "0", string(plan.Before))
	assert.JSONEq(t, "7", string(plan.After))
	require.Equal(t, "0", plan.Precondition)

	// Executing without the plan's precondition is refused by the SDK.
	_, err = bin.ExecuteAction(ctx, config, req)
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	// Asking execute for a dry run is refused rather than run for real.
	dry := req
	dry.Precondition, dry.DryRun = plan.Precondition, true
	_, err = bin.ExecuteAction(ctx, config, dry)
	require.Error(t, err)

	req.Precondition = plan.Precondition
	result, err := bin.ExecuteAction(ctx, config, req)
	require.NoError(t, err)
	assert.Equal(t, "dry_run=false origin=task_run:1234 identity=user:alice", result.Summary)
	require.NotNil(t, result.Undo)
	assert.Equal(t, "set_count", result.Undo.Action)
	assert.Equal(t, map[string]any{"count": float64(0)}, result.Undo.Params)
	assert.Empty(t, result.Undo.Origin, "whoever undoes it stamps their own origin")

	// The same precondition again is stale: the state moved on.
	_, err = bin.ExecuteAction(ctx, config, req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "changed since it was planned")

	// An undo returned for an action not declared reversible is dropped.
	nudge := pluginsdk.ActionRequest{Action: "nudge", Identity: "user:alice", Origin: "task_run:1234", Precondition: "1"}
	result, err = bin.ExecuteAction(ctx, config, nudge)
	require.NoError(t, err)
	assert.Nil(t, result.Undo)
	assert.NotEmpty(t, result.Warnings)
}

func TestActionRequestsAreCheckedBeforeThePlugin(t *testing.T) {
	ctx := context.Background()
	bin := Build(t, "testdata/actionplugin")
	config := pluginsdk.RawConfig{"state_file": filepath.Join(t.TempDir(), "counter.json")}
	base := pluginsdk.ActionRequest{Action: "set_count", Params: map[string]any{"count": 1}, Identity: "user:alice", Origin: "task_run:1"}

	cases := map[string]func(r *pluginsdk.ActionRequest){
		"unknown action":   func(r *pluginsdk.ActionRequest) { r.Action = "delete_everything" },
		"out of bounds":    func(r *pluginsdk.ActionRequest) { r.Params = map[string]any{"count": 11} },
		"unknown param":    func(r *pluginsdk.ActionRequest) { r.Params = map[string]any{"count": 1, "shell": "rm"} },
		"missing param":    func(r *pluginsdk.ActionRequest) { r.Params = nil },
		"no origin":        func(r *pluginsdk.ActionRequest) { r.Origin = "" },
		"no identity":      func(r *pluginsdk.ActionRequest) { r.Identity = "" },
		"header injection": func(r *pluginsdk.ActionRequest) { r.Origin = "task_run:1\r\nX-Evil: 1" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			req := base
			mutate(&req)
			_, err := bin.PlanAction(ctx, config, req)
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, status.Code(err))
		})
	}
}

func TestActionsUnsupported(t *testing.T) {
	ctx := context.Background()
	bin := Build(t, "testdata/echoplugin")

	meta, err := bin.Meta(ctx)
	require.NoError(t, err)
	assert.False(t, meta.SupportsActions)
	assert.Empty(t, meta.ActionsDigest)

	_, err = bin.PlanAction(ctx, pluginsdk.RawConfig{"name": "orders"}, pluginsdk.ActionRequest{Action: "x", Identity: "u", Origin: "o"})
	require.Error(t, err)
	assert.Equal(t, codes.Unimplemented, status.Code(err))
}
