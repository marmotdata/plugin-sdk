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
		"break glass below risk 3":    func(s *ToolSpec) { s.Path = PathBreakGlass },
		"unknown path":                func(s *ToolSpec) { s.Path = "break-glass" },
		"direct spelled out":          func(s *ToolSpec) { s.Path = "direct" },
		"unknown reversibility":       func(s *ToolSpec) { s.Reversibility = "maybe" },
		"unbounded string":            func(s *ToolSpec) { s.Params[1].MaxLength = 0 },
		"string longer than the cap":  func(s *ToolSpec) { s.Params[1].MaxLength = MaxLongStringParamLength + 1 },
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

func TestToolPaths(t *testing.T) {
	digests := map[string]bool{}
	for _, path := range []ToolPath{"", PathSource, PathRequest, PathBreakGlass} {
		spec := scaleSpec()
		spec.Risk, spec.Path = RiskDestructive, path
		require.NoError(t, ValidateManifest([]ToolSpec{spec}), path)
		digests[ManifestDigest([]ToolSpec{spec})] = true
	}
	assert.Len(t, digests, 4, "the path is part of the manifest, so changing it is reviewed again")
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

func TestToolOrigins(t *testing.T) {
	specs := []ToolSpec{scaleSpec()}
	check := func(origin string) error {
		_, err := CheckToolRequest(specs, ToolRequest{
			Tool:     "scale",
			Params:   map[string]any{"kind": "deployment", "name": "api", "replicas": 2},
			Identity: "user:alice",
			Origin:   origin,
		}, false)
		return err
	}

	accepted := []struct {
		origin, label, runID string
		want                 ToolOrigin
	}{
		{TaskRunOrigin + "6f1c-42", "a Marmot task (run 6f1c-42)", "6f1c-42", ToolOrigin{OriginTaskRun, "6f1c-42"}},
		{"chat_turn:6f1c-42", "Ask Marmot (turn 6f1c-42)", "", ToolOrigin{OriginChatTurn, "6f1c-42"}},
		{"mcp_call:6f1c-42", "a Marmot MCP client (call 6f1c-42)", "", ToolOrigin{OriginMCPCall, "6f1c-42"}},
	}
	for _, tc := range accepted {
		t.Run(tc.origin, func(t *testing.T) {
			require.NoError(t, check(tc.origin))
			got, err := ParseOrigin(tc.origin)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.origin, got.String())
			assert.Equal(t, tc.label, got.Label())
			assert.Equal(t, tc.runID, got.RunID())
		})
	}

	for _, origin := range []string{
		"task_run", "task_run:", "chat_turn:", "mcp_call:", ":1", "task:1", "console:1", "Task_run:1", "CHAT_TURN:1", "mcp_Call:1", "xtask_run:1",
	} {
		t.Run("refused "+origin, func(t *testing.T) {
			_, err := ParseOrigin(origin)
			require.Error(t, err)
			for _, kind := range []string{"task_run:<id>", "chat_turn:<id>", "mcp_call:<id>"} {
				assert.Contains(t, err.Error(), kind)
			}
			assert.Error(t, check(origin))
		})
	}

	for _, kind := range []OriginKind{OriginTaskRun, OriginChatTurn, OriginMCPCall} {
		for _, id := range []string{"a b", " 1", "1\r\nX-Evil: 1", "1\n", "1\t", "1\x00", "1\u2028", "é", strings.Repeat("a", maxStampLength)} {
			o := ToolOrigin{Kind: kind, ID: id}
			_, err := ParseOrigin(o.String())
			require.Error(t, err, "%q", o)
			require.Error(t, check(o.String()), "%q", o)
			assert.Equal(t, "Marmot", o.Label(), "a label never carries an id that would be refused")
		}
	}
	assert.Equal(t, "Marmot", ToolOrigin{}.Label())
	assert.Equal(t, "Marmot", ToolOrigin{Kind: "console", ID: "1"}.Label())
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

func TestStringParamLengths(t *testing.T) {
	assert.Equal(t, 1024, MaxStringParamLength, "the usual bound, which existing plugins declare, is unchanged")
	assert.Equal(t, 64<<10, MaxLongStringParamLength)

	withText := func(maxLength int) ToolSpec {
		spec := scaleSpec()
		spec.Params = append(spec.Params, ToolParam{Name: "text", Description: "Page text", Type: ParamString, MaxLength: maxLength, Multiline: true})
		return spec
	}
	params := func(text string) map[string]any {
		return map[string]any{"kind": "deployment", "name": "api", "replicas": int64(2), "text": text}
	}

	usual := withText(MaxStringParamLength)
	require.NoError(t, ValidateManifest([]ToolSpec{usual}))
	assert.NoError(t, ValidateParams(usual, params(strings.Repeat("x", MaxStringParamLength))))
	assert.Error(t, ValidateParams(usual, params(strings.Repeat("x", MaxStringParamLength+1))), "a parameter declaring the usual bound still refuses one byte more")

	long := withText(MaxLongStringParamLength)
	require.NoError(t, ValidateManifest([]ToolSpec{long}), "a tool may declare the long bound")
	assert.NoError(t, ValidateParams(long, params(strings.Repeat("line\n", MaxLongStringParamLength/5)+"x")))
	assert.Error(t, ValidateParams(long, params(strings.Repeat("x", MaxLongStringParamLength+1))), "a value over the declared bound is refused")

	middle := withText(4000)
	require.NoError(t, ValidateManifest([]ToolSpec{middle}))
	assert.Error(t, ValidateParams(middle, params(strings.Repeat("x", 4001))), "the declared bound applies, not the ceiling")

	err := ValidateManifest([]ToolSpec{withText(MaxLongStringParamLength + 1)})
	require.Error(t, err, "a bound over the ceiling is refused")
	assert.Contains(t, err.Error(), "max_length must be between 1 and 65536")

	assert.NotEqual(t, ManifestDigest([]ToolSpec{usual}), ManifestDigest([]ToolSpec{long}), "the bound is part of the manifest, so raising it changes the digest")

	// A trigger's strings keep their own, shorter ceiling.
	assert.NoError(t, validateParamSpecs([]ToolParam{{Name: "expr", Description: "x", Type: ParamString, MaxLength: MaxTriggerStringParamLength}}, true))
	err = validateParamSpecs([]ToolParam{{Name: "expr", Description: "x", Type: ParamString, MaxLength: MaxTriggerStringParamLength + 1}}, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max_length must be between 1 and 4096")
}

func TestTriggerParamsAreNeverMultiline(t *testing.T) {
	err := validateParamSpecs([]ToolParam{{Name: "expr", Description: "x", Type: ParamString, MaxLength: 10, Multiline: true}}, true)
	assert.Error(t, err)
}
