package pluginsdk

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func readSpec() ActionSpec {
	return ActionSpec{
		Name: "workload_status", Version: 1, Title: "Status", Description: "Reads a workload",
		Targets: []TargetKind{"kubernetes/deployment"}, Reversibility: ReversibilityReadOnly, Risk: RiskRead,
		Params: []ActionParam{{Name: "name", Description: "Name", Type: ParamString, Required: true, MaxLength: 63}},
	}
}

func TestReadActionsAreRiskZeroAndReadOnlyTogether(t *testing.T) {
	require.NoError(t, ValidateManifest([]ActionSpec{readSpec()}))

	riskOnly := readSpec()
	riskOnly.Reversibility = ReversibilitySelfHealing
	assert.ErrorContains(t, ValidateManifest([]ActionSpec{riskOnly}), "only valid together")

	readOnlyOnly := readSpec()
	readOnlyOnly.Risk = RiskBounded
	assert.ErrorContains(t, ValidateManifest([]ActionSpec{readOnlyOnly}), "only valid together")

	withInverse := readSpec()
	withInverse.Inverse = "workload_status"
	assert.ErrorContains(t, ValidateManifest([]ActionSpec{withInverse}), "no inverse")

	// A write whose declared inverse only reads would claim an undo that changes nothing.
	write := ActionSpec{
		Name: "scale", Version: 1, Title: "Scale", Description: "Scales",
		Targets: []TargetKind{"kubernetes/deployment"}, Reversibility: ReversibilityReversible, Risk: RiskBounded, Inverse: "workload_status",
	}
	assert.ErrorContains(t, ValidateManifest([]ActionSpec{write, readSpec()}), "only reads")

	lists := readSpec()
	lists.Params = append(lists.Params, ActionParam{Name: "kinds", Description: "Kinds", Type: ParamEnumList, Enum: []string{"a"}, MaxItems: 1})
	assert.ErrorContains(t, ValidateManifest([]ActionSpec{lists}), "scalar parameters only")
}

func TestReadsNeedNoPreconditionAndCannotBePlanned(t *testing.T) {
	specs := []ActionSpec{readSpec()}
	req := ActionRequest{Action: "workload_status", Params: map[string]any{"name": "api"}, Identity: "user:a", Origin: "task_run:1"}
	_, err := CheckActionRequest(specs, req, true)
	require.NoError(t, err, "a read executes without a precondition")
	_, err = CheckActionRequest(specs, req, false)
	assert.ErrorContains(t, err, "nothing to plan")
}

func watchSpec() TriggerSpec {
	return TriggerSpec{
		Name: "workload_unhealthy", Version: 1, Title: "Unhealthy", Description: "Fires on unhealthy workloads",
		Targets:    []TargetKind{"kubernetes/pod", "kubernetes/deployment"},
		Conditions: []string{"crash_looping", "not_ready"},
		Params: []ActionParam{
			{Name: "kinds", Description: "Kinds", Type: ParamEnumList, Enum: []string{"pod", "deployment"}, MaxItems: 2},
			{Name: "namespaces", Description: "Namespaces", Type: ParamStringList, MaxLength: 63, Pattern: `[a-z0-9-]+`, MaxItems: 8},
			{Name: "for_minutes", Description: "Minutes", Type: ParamInt, Min: 1, Max: 240},
		},
	}
}

func TestTriggerParams(t *testing.T) {
	spec := watchSpec()
	require.NoError(t, ValidateTriggers([]TriggerSpec{spec}))

	ok := map[string]any{"kinds": []any{"pod"}, "namespaces": []string{"payments"}, "for_minutes": float64(10)}
	require.NoError(t, ValidateTriggerParams(spec, ok))
	norm := NormalizeTriggerParams(spec, ok)
	assert.Equal(t, []string{"pod"}, norm["kinds"])
	assert.Equal(t, int64(10), norm["for_minutes"])

	for name, params := range map[string]map[string]any{
		"an enum value not declared": {"kinds": []any{"node"}},
		"a duplicate":                {"kinds": []any{"pod", "pod"}},
		"too many items":             {"namespaces": []any{"a", "b", "c", "d", "e", "f", "g", "h", "i"}},
		"a pattern mismatch":         {"namespaces": []any{"Pay ments"}},
		"not a list":                 {"kinds": "pod"},
		"out of range":               {"for_minutes": 0},
	} {
		assert.Error(t, ValidateTriggerParams(spec, params), name)
	}

	noMax := watchSpec()
	noMax.Params[0].MaxItems = 0
	assert.ErrorContains(t, ValidateTriggers([]TriggerSpec{noMax}), "max_items")
}

func TestCheckTriggerEvent(t *testing.T) {
	spec := watchSpec()
	good := TriggerEvent{
		Trigger:     "workload_unhealthy",
		Target:      TriggerTarget{Kind: "kubernetes/pod", Namespace: "payments", Name: "crashy-1"},
		Facts:       map[string]any{"condition": "crash_looping", "restart_count": float64(7), "ready": false},
		ObservedAt:  time.Now(),
		Fingerprint: TriggerFingerprint("workload_unhealthy", "crash_looping", "pod/payments/crashy-1"),
		Detail:      strings.Repeat("é", 400) + "\x1b[31m",
	}
	ev, err := CheckTriggerEvent(spec, good)
	require.NoError(t, err)
	assert.Equal(t, int64(7), ev.Facts["restart_count"])
	assert.LessOrEqual(t, len(ev.Detail), MaxTriggerDetail)
	assert.True(t, strings.HasSuffix(ev.Detail, "é"), "cut on a character boundary")
	assert.NotContains(t, ev.Detail, "\x1b")

	for name, mutate := range map[string]func(*TriggerEvent){
		"another trigger":            func(e *TriggerEvent) { e.Trigger = "other" },
		"a target kind not declared": func(e *TriggerEvent) { e.Target.Kind = "kubernetes/node" },
		"an undeclared condition":    func(e *TriggerEvent) { e.Facts = map[string]any{"condition": "on_fire"} },
		"a nested fact":              func(e *TriggerEvent) { e.Facts = map[string]any{"x": map[string]any{}} },
		"a long fact":                func(e *TriggerEvent) { e.Facts = map[string]any{"x": strings.Repeat("a", 300)} },
		"a fact with a newline":      func(e *TriggerEvent) { e.Facts = map[string]any{"x": "a\nb"} },
		"a bad fact name":            func(e *TriggerEvent) { e.Facts = map[string]any{"X-Y": "a"} },
		"no fingerprint":             func(e *TriggerEvent) { e.Fingerprint = "" },
		"a name with a space":        func(e *TriggerEvent) { e.Target.Name = "a b" },
		"no observed_at":             func(e *TriggerEvent) { e.ObservedAt = time.Time{} },
	} {
		ev := good
		ev.Facts = map[string]any{"condition": "crash_looping"}
		mutate(&ev)
		_, err := CheckTriggerEvent(spec, ev)
		assert.Error(t, err, name)
	}

	many := map[string]any{}
	for i := range MaxTriggerFacts + 1 {
		many["f"+strings.Repeat("a", i)] = true
	}
	_, err = CheckTriggerFacts(many)
	assert.Error(t, err)
}

func TestTriggersDigestIsSeparateFromTheActionManifest(t *testing.T) {
	a, b := TriggersDigest([]TriggerSpec{watchSpec()}), TriggersDigest(nil)
	assert.NotEqual(t, a, b)
	changed := watchSpec()
	changed.Params[2].Max = 120
	assert.NotEqual(t, a, TriggersDigest([]TriggerSpec{changed}))
	assert.NotEqual(t, TriggerFingerprint("ab", "c"), TriggerFingerprint("a", "bc"))
}
