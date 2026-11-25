package pluginsdk

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func scaleSpec() ActionSpec {
	return ActionSpec{
		Name:          "scale",
		Version:       1,
		Title:         "Scale",
		Description:   "Sets the replica count",
		Targets:       []TargetKind{"kubernetes/deployment"},
		Reversibility: ReversibilityReversible,
		Risk:          RiskCostly,
		Inverse:       "scale",
		Params: []ActionParam{
			{Name: "kind", Description: "Workload kind", Type: ParamEnum, Required: true, Enum: []string{"deployment", "statefulset"}},
			{Name: "name", Description: "Object name", Type: ParamString, Required: true, MaxLength: 63, Pattern: `[a-z0-9]([-a-z0-9]*[a-z0-9])?`},
			{Name: "replicas", Description: "Replica count", Type: ParamInt, Required: true, Min: 0, Max: 20},
			{Name: "force", Description: "Skip checks", Type: ParamBool},
		},
	}
}

func TestValidateParams(t *testing.T) {
	spec := scaleSpec()
	valid := func() map[string]any {
		return map[string]any{"kind": "deployment", "name": "api", "replicas": 3}
	}

	cases := []struct {
		name   string
		mutate func(map[string]any)
		field  string
	}{
		{"valid", func(map[string]any) {}, ""},
		{"int from json", func(p map[string]any) { p["replicas"] = float64(3) }, ""},
		{"json number", func(p map[string]any) { p["replicas"] = json.Number("3") }, ""},
		{"bounds inclusive", func(p map[string]any) { p["replicas"] = 20 }, ""},
		{"optional bool", func(p map[string]any) { p["force"] = true }, ""},
		{"missing required", func(p map[string]any) { delete(p, "name") }, "name"},
		{"unknown param", func(p map[string]any) { p["command"] = "rm -rf /" }, "command"},
		{"above max", func(p map[string]any) { p["replicas"] = 21 }, "replicas"},
		{"below min", func(p map[string]any) { p["replicas"] = -1 }, "replicas"},
		{"fraction", func(p map[string]any) { p["replicas"] = 2.5 }, "replicas"},
		{"numeric string", func(p map[string]any) { p["replicas"] = "3" }, "replicas"},
		{"enum outside list", func(p map[string]any) { p["kind"] = "daemonset" }, "kind"},
		{"pattern is anchored", func(p map[string]any) { p["name"] = "api; rm -rf" }, "name"},
		{"too long", func(p map[string]any) { p["name"] = string(make([]byte, 64)) }, "name"},
		{"control character", func(p map[string]any) { p["name"] = "api\n" }, "name"},
		{"null", func(p map[string]any) { p["name"] = nil }, "name"},
		{"bool as string", func(p map[string]any) { p["force"] = "true" }, "force"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			params := valid()
			tc.mutate(params)
			err := ValidateParams(spec, params)
			if tc.field == "" {
				require.NoError(t, err)
				return
			}
			var verrs ValidationErrors
			require.ErrorAs(t, err, &verrs)
			require.Len(t, verrs.Errors, 1)
			assert.Equal(t, tc.field, verrs.Errors[0].Field)
		})
	}
}

func TestNormalizeParamsGivesInt64(t *testing.T) {
	spec := scaleSpec()
	out := normalizeParams(spec, map[string]any{"kind": "deployment", "name": "api", "replicas": float64(4)})
	assert.Equal(t, int64(4), out["replicas"])
	n, ok := ActionRequest{Params: out}.IntParam("replicas")
	assert.True(t, ok)
	assert.Equal(t, int64(4), n)
}

func TestValidateManifest(t *testing.T) {
	require.NoError(t, ValidateManifest([]ActionSpec{scaleSpec()}))

	cases := map[string]func(*ActionSpec){
		"bad name":                    func(s *ActionSpec) { s.Name = "Scale It" },
		"no version":                  func(s *ActionSpec) { s.Version = 0 },
		"no targets":                  func(s *ActionSpec) { s.Targets = nil },
		"bad target":                  func(s *ActionSpec) { s.Targets = []TargetKind{"Deployment"} },
		"risk out of range":           func(s *ActionSpec) { s.Risk = 4 },
		"reversible without inverse":  func(s *ActionSpec) { s.Inverse = "" },
		"inverse not in manifest":     func(s *ActionSpec) { s.Inverse = "unscale" },
		"irreversible with inverse":   func(s *ActionSpec) { s.Reversibility = ReversibilityIrreversible },
		"irreversible at lowest risk": func(s *ActionSpec) { s.Reversibility, s.Inverse, s.Risk = ReversibilityIrreversible, "", RiskBounded },
		"unknown reversibility":       func(s *ActionSpec) { s.Reversibility = "maybe" },
		"unbounded string":            func(s *ActionSpec) { s.Params[1].MaxLength = 0 },
		"string longer than the cap":  func(s *ActionSpec) { s.Params[1].MaxLength = MaxStringParamLength + 1 },
		"bad pattern":                 func(s *ActionSpec) { s.Params[1].Pattern = "(" },
		"int with string bounds":      func(s *ActionSpec) { s.Params[2].MaxLength = 3 },
		"min above max":               func(s *ActionSpec) { s.Params[2].Min = 30 },
		"empty enum":                  func(s *ActionSpec) { s.Params[0].Enum = nil },
		"duplicate enum value":        func(s *ActionSpec) { s.Params[0].Enum = []string{"a", "a"} },
		"untyped param":               func(s *ActionSpec) { s.Params[3].Type = "object" },
		"duplicate param":             func(s *ActionSpec) { s.Params[3].Name = "kind" },
		"param without a description": func(s *ActionSpec) { s.Params[3].Description = "" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			spec := scaleSpec()
			mutate(&spec)
			assert.Error(t, ValidateManifest([]ActionSpec{spec}))
		})
	}

	assert.Error(t, ValidateManifest([]ActionSpec{scaleSpec(), scaleSpec()}), "duplicate action")
}

func TestManifestDigest(t *testing.T) {
	restart := ActionSpec{
		Name: "restart", Version: 1, Title: "Restart", Description: "Restarts",
		Targets: []TargetKind{"kubernetes/deployment"}, Reversibility: ReversibilitySelfHealing, Risk: RiskBounded,
	}
	a := ManifestDigest([]ActionSpec{scaleSpec(), restart})

	// Pinned: a change here means every runner's approved digest breaks,
	// which must be a deliberate decision, not a side effect.
	assert.Equal(t, "sha256:c02a417fe626de26944113e1a509007978e60a42ddb0f9e096ae50bd8ac4eaa6", a)

	assert.Equal(t, a, ManifestDigest([]ActionSpec{restart, scaleSpec()}), "order of actions must not matter")

	bumped := scaleSpec()
	bumped.Params[2].Max = 21
	assert.NotEqual(t, a, ManifestDigest([]ActionSpec{bumped, restart}), "one bound changes the digest")

	assert.Equal(t, ManifestDigest(nil), ManifestDigest([]ActionSpec{}))
}

func TestCheckActionRequest(t *testing.T) {
	specs := []ActionSpec{scaleSpec()}
	req := ActionRequest{
		Action:   "scale",
		Params:   map[string]any{"kind": "deployment", "name": "api", "replicas": 2},
		Identity: "user:alice",
		Origin:   "task_run:1",
	}
	_, err := CheckActionRequest(specs, req, false)
	require.NoError(t, err)

	_, err = CheckActionRequest(specs, req, true)
	require.Error(t, err, "execute needs a precondition")

	req.Precondition = "42"
	_, err = CheckActionRequest(specs, req, true)
	require.NoError(t, err)

	spaced := req
	spaced.Identity = "user alice"
	_, err = CheckActionRequest(specs, spaced, false)
	require.Error(t, err)
}

func TestCheckUndo(t *testing.T) {
	specs := []ActionSpec{scaleSpec()}
	result := &ActionResult{Undo: &ActionRequest{
		Action:   "scale",
		Params:   map[string]any{"kind": "deployment", "name": "api", "replicas": float64(3)},
		Origin:   "task_run:leaked",
		Identity: "user:leaked",
	}}
	checkUndo(specs, specs[0], result)
	require.NotNil(t, result.Undo)
	assert.Empty(t, result.Undo.Origin)
	assert.Empty(t, result.Undo.Identity)
	assert.Equal(t, int64(3), result.Undo.Params["replicas"])

	result = &ActionResult{Undo: &ActionRequest{Action: "scale", Params: map[string]any{"replicas": 99}}}
	checkUndo(specs, specs[0], result)
	assert.Nil(t, result.Undo)
	assert.NotEmpty(t, result.Warnings)
}
