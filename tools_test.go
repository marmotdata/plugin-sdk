package pluginsdk

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func scaleSpec() ToolSpec {
	return ToolSpec{
		Name:          "scale",
		Version:       1,
		Title:         "Scale",
		Description:   "Sets the replica count",
		Targets:       []TargetKind{"kubernetes/deployment"},
		Reversibility: ReversibilityReversible,
		Risk:          RiskCostly,
		Inverse:       "scale",
		Params: []ToolParam{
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
	n, ok := ToolRequest{Params: out}.IntParam("replicas")
	assert.True(t, ok)
	assert.Equal(t, int64(4), n)
}

func TestValidateManifest(t *testing.T) {
	require.NoError(t, ValidateManifest([]ToolSpec{scaleSpec()}))

	cases := map[string]func(*ToolSpec){
		"bad name":                    func(s *ToolSpec) { s.Name = "Scale It" },
		"no version":                  func(s *ToolSpec) { s.Version = 0 },
		"no targets":                  func(s *ToolSpec) { s.Targets = nil },
		"bad target":                  func(s *ToolSpec) { s.Targets = []TargetKind{"Deployment"} },
		"risk out of range":           func(s *ToolSpec) { s.Risk = 4 },
		"reversible without inverse":  func(s *ToolSpec) { s.Inverse = "" },
		"inverse not in manifest":     func(s *ToolSpec) { s.Inverse = "unscale" },
		"irreversible with inverse":   func(s *ToolSpec) { s.Reversibility = ReversibilityIrreversible },
		"irreversible at lowest risk": func(s *ToolSpec) { s.Reversibility, s.Inverse, s.Risk = ReversibilityIrreversible, "", RiskBounded },
		"unknown reversibility":       func(s *ToolSpec) { s.Reversibility = "maybe" },
		"unbounded string":            func(s *ToolSpec) { s.Params[1].MaxLength = 0 },
		"string longer than the cap":  func(s *ToolSpec) { s.Params[1].MaxLength = MaxStringParamLength + 1 },
		"bad pattern":                 func(s *ToolSpec) { s.Params[1].Pattern = "(" },
		"int with string bounds":      func(s *ToolSpec) { s.Params[2].MaxLength = 3 },
		"min above max":               func(s *ToolSpec) { s.Params[2].Min = 30 },
		"empty enum":                  func(s *ToolSpec) { s.Params[0].Enum = nil },
		"duplicate enum value":        func(s *ToolSpec) { s.Params[0].Enum = []string{"a", "a"} },
		"untyped param":               func(s *ToolSpec) { s.Params[3].Type = "object" },
		"duplicate param":             func(s *ToolSpec) { s.Params[3].Name = "kind" },
		"param without a description": func(s *ToolSpec) { s.Params[3].Description = "" },
		"multiline int":               func(s *ToolSpec) { s.Params[2].Multiline = true },
		"multiline enum":              func(s *ToolSpec) { s.Params[0].Multiline = true },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			spec := scaleSpec()
			mutate(&spec)
			assert.Error(t, ValidateManifest([]ToolSpec{spec}))
		})
	}

	assert.Error(t, ValidateManifest([]ToolSpec{scaleSpec(), scaleSpec()}), "duplicate tool")
}

func TestManifestDigest(t *testing.T) {
	restart := ToolSpec{
		Name: "restart", Version: 1, Title: "Restart", Description: "Restarts",
		Targets: []TargetKind{"kubernetes/deployment"}, Reversibility: ReversibilitySelfHealing, Risk: RiskBounded,
	}
	a := ManifestDigest([]ToolSpec{scaleSpec(), restart})

	// Pinned: a change here means every runner's approved digest breaks,
	// which must be a deliberate decision, not a side effect.
	assert.Equal(t, "sha256:eaeede4121a9fa228c9dc2656ff270168f07320a9e89ddca1deafaef3c4e587b", a)

	assert.Equal(t, a, ManifestDigest([]ToolSpec{restart, scaleSpec()}), "order of tools must not matter")

	bumped := scaleSpec()
	bumped.Params[2].Max = 21
	assert.NotEqual(t, a, ManifestDigest([]ToolSpec{bumped, restart}), "one bound changes the digest")

	assert.Equal(t, ManifestDigest(nil), ManifestDigest([]ToolSpec{}))
}

func TestCheckToolRequest(t *testing.T) {
	specs := []ToolSpec{scaleSpec()}
	req := ToolRequest{
		Tool:     "scale",
		Params:   map[string]any{"kind": "deployment", "name": "api", "replicas": 2},
		Identity: "user:alice",
		Origin:   "task_run:1",
	}
	_, err := CheckToolRequest(specs, req, false)
	require.NoError(t, err)

	_, err = CheckToolRequest(specs, req, true)
	require.Error(t, err, "execute needs a precondition")

	req.Precondition = "42"
	_, err = CheckToolRequest(specs, req, true)
	require.NoError(t, err)

	spaced := req
	spaced.Identity = "user alice"
	_, err = CheckToolRequest(specs, spaced, false)
	require.Error(t, err)

	for _, origin := range []string{"console", "editor", "task_run:", "task:1"} {
		other := req
		other.Origin = origin
		_, err = CheckToolRequest(specs, other, false)
		require.Error(t, err, origin)
		assert.Contains(t, err.Error(), "not a task run")
	}
}

func TestCheckUndo(t *testing.T) {
	specs := []ToolSpec{scaleSpec()}
	result := &ToolResult{Undo: &ToolRequest{
		Tool:     "scale",
		Params:   map[string]any{"kind": "deployment", "name": "api", "replicas": float64(3)},
		Origin:   "task_run:leaked",
		Identity: "user:leaked",
	}}
	checkUndo(specs, specs[0], result)
	require.NotNil(t, result.Undo)
	assert.Empty(t, result.Undo.Origin)
	assert.Empty(t, result.Undo.Identity)
	assert.Equal(t, int64(3), result.Undo.Params["replicas"])

	result = &ToolResult{Undo: &ToolRequest{Tool: "scale", Params: map[string]any{"replicas": 99}}}
	checkUndo(specs, specs[0], result)
	assert.Nil(t, result.Undo)
	assert.NotEmpty(t, result.Warnings)
}

func TestMultilineParams(t *testing.T) {
	spec := scaleSpec()
	spec.Params = append(spec.Params, ToolParam{Name: "note", Description: "Free text", Type: ParamString, MaxLength: 64, Multiline: true})
	require.NoError(t, ValidateManifest([]ToolSpec{spec}))
	base := map[string]any{"kind": "deployment", "name": "api", "replicas": int64(2)}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for key, val := range base {
			m[key] = val
		}
		m[k] = v
		return m
	}

	assert.NoError(t, ValidateParams(spec, with("note", "a\n\tb\n")), "line breaks and tabs are text")
	assert.Error(t, ValidateParams(spec, with("note", "a\r\nb")), "a carriage return can hide text in a rendered diff")
	assert.Error(t, ValidateParams(spec, with("note", "a\x1b[2Jb")), "no other control character")
	assert.Error(t, ValidateParams(spec, with("note", "x\u202eb")), "no bidirectional control, which reorders what a diff shows")
	assert.Error(t, ValidateParams(spec, with("note", "a\u2028b")), "no Unicode line separator")
	assert.Error(t, ValidateParams(spec, with("note", strings.Repeat("x\n", 40))), "max_length still bounds it")
	assert.Error(t, ValidateParams(spec, with("name", "a\nb")), "a parameter that is not multiline refuses line breaks")

	plain := scaleSpec()
	assert.NotEqual(t, ManifestDigest([]ToolSpec{plain}), ManifestDigest([]ToolSpec{func() ToolSpec {
		s := plain
		s.Params = append([]ToolParam{}, plain.Params...)
		s.Params[1].Multiline = true
		return s
	}()}), "multiline is part of the manifest")
}

func TestTriggerParamsAreNeverMultiline(t *testing.T) {
	err := validateParamSpecs([]ToolParam{{Name: "expr", Description: "x", Type: ParamString, MaxLength: 10, Multiline: true}}, true)
	assert.Error(t, err)
}
