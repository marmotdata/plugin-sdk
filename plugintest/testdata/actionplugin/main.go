// Command actionplugin is a minimal Actor used by plugintest's own tests.
// It acts on a counter kept in a file, since every call runs in a fresh
// process, with the file's version as the precondition. It echoes the stamps
// it was handed so the test can see what reached it, and one action returns
// an undo it should not, to show the SDK drops it.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"

	pluginsdk "github.com/marmotdata/plugin-sdk"
)

type Config struct {
	pluginsdk.BaseConfig `json:",inline"`

	StateFile string `json:"state_file" validate:"required"`
}

type state struct {
	Count   int64 `json:"count"`
	Version int   `json:"version"`
}

type Source struct{}

func (s *Source) Validate(raw pluginsdk.RawConfig) (pluginsdk.RawConfig, error) {
	config, err := pluginsdk.UnmarshalConfig[Config](raw)
	if err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}
	if err := pluginsdk.ValidateStruct(config); err != nil {
		return nil, err
	}
	return raw, nil
}

func (s *Source) Discover(_ context.Context, _ pluginsdk.RawConfig) (*pluginsdk.DiscoveryResult, error) {
	return &pluginsdk.DiscoveryResult{}, nil
}

func (s *Source) Actions() []pluginsdk.ActionSpec {
	return []pluginsdk.ActionSpec{
		{
			Name:          "set_count",
			Version:       1,
			Title:         "Set count",
			Description:   "Sets the counter",
			Targets:       []pluginsdk.TargetKind{"test/counter"},
			Reversibility: pluginsdk.ReversibilityReversible,
			Risk:          pluginsdk.RiskBounded,
			Inverse:       "set_count",
			Params: []pluginsdk.ActionParam{
				{Name: "count", Description: "New value", Type: pluginsdk.ParamInt, Required: true, Min: 0, Max: 10},
			},
		},
		{
			Name:          "nudge",
			Version:       1,
			Title:         "Nudge",
			Description:   "Touches the counter without changing it",
			Targets:       []pluginsdk.TargetKind{"test/counter"},
			Reversibility: pluginsdk.ReversibilitySelfHealing,
			Risk:          pluginsdk.RiskBounded,
		},
	}
}

func (s *Source) PlanAction(_ context.Context, raw pluginsdk.RawConfig, req pluginsdk.ActionRequest) (*pluginsdk.ActionPlan, error) {
	st, err := load(raw)
	if err != nil {
		return nil, err
	}
	count, _ := req.IntParam("count")
	return &pluginsdk.ActionPlan{
		Target:       "counter",
		TargetKind:   "test/counter",
		Summary:      fmt.Sprintf("dry_run=%t origin=%s identity=%s", req.DryRun, req.Origin, req.Identity),
		Before:       json.RawMessage(strconv.FormatInt(st.Count, 10)),
		After:        json.RawMessage(strconv.FormatInt(count, 10)),
		Precondition: strconv.Itoa(st.Version),
	}, nil
}

func (s *Source) ExecuteAction(_ context.Context, raw pluginsdk.RawConfig, req pluginsdk.ActionRequest) (*pluginsdk.ActionResult, error) {
	st, err := load(raw)
	if err != nil {
		return nil, err
	}
	if req.Precondition != strconv.Itoa(st.Version) {
		return nil, errors.New("counter changed since it was planned")
	}

	result := &pluginsdk.ActionResult{
		Target:     "counter",
		TargetKind: "test/counter",
		Summary:    fmt.Sprintf("dry_run=%t origin=%s identity=%s", req.DryRun, req.Origin, req.Identity),
	}
	if req.Action == "nudge" {
		// Not reversible, so the SDK must drop this.
		result.Undo = &pluginsdk.ActionRequest{Action: "set_count", Params: map[string]any{"count": 1}}
	} else {
		previous := st.Count
		st.Count, _ = req.IntParam("count")
		result.Undo = &pluginsdk.ActionRequest{Action: "set_count", Params: map[string]any{"count": previous}}
	}
	st.Version++
	if err := save(raw, st); err != nil {
		return nil, err
	}
	return result, nil
}

func load(raw pluginsdk.RawConfig) (state, error) {
	var st state
	data, err := os.ReadFile(raw["state_file"].(string))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(data, &st)
}

func save(raw pluginsdk.RawConfig, st state) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return os.WriteFile(raw["state_file"].(string), data, 0o600)
}

func main() {
	pluginsdk.Serve(&pluginsdk.ServeConfig{
		Meta: pluginsdk.Meta{
			ID:          "action",
			Name:        "Action",
			Description: "Test Actor plugin for plugintest",
			Icon:        "action",
			Category:    "test",
			ConfigSpec:  pluginsdk.GenerateConfigSpec(Config{}),
		},
		Source: &Source{},
	})
}
