package pluginsdk

import (
	"encoding/json"
	"strings"
	"testing"
)

type showWhenConfig struct {
	Connection string `json:"connection,omitempty" hidden:"true"`
	Token      string `json:"token,omitempty" label:"Access token" show_when:"connection:unset"`
	Branches   string `json:"branches,omitempty" validate:"omitempty,oneof=active all"`
	MaxAge     int    `json:"max_age,omitempty" label:"Active for (days)" show_when:"branches:active"`
	Spelt      string `json:"spelt,omitempty" show_when:"branches:equals:active"`
	Other      string `json:"other,omitempty" show_when:"branches:not_equals:all"`
	Linked     string `json:"linked,omitempty" show_when:"connection:set"`
	URL        string `json:"url,omitempty" show_when:"connection:equals:https://x"`
	Nested     struct {
		Inner string `json:"inner" show_when:"connection:unset"`
	} `json:"nested"`
}

func TestGenerateConfigSpecShowWhen(t *testing.T) {
	spec := GenerateConfigSpec(showWhenConfig{})
	want := map[string]*ShowWhen{
		"connection": nil,
		"token":      {Field: "connection", Operator: ShowWhenUnset},
		"branches":   nil,
		"max_age":    {Field: "branches", Value: "active"},
		"spelt":      {Field: "branches", Value: "active"},
		"other":      {Field: "branches", Value: "all", Operator: ShowWhenNotEquals},
		"linked":     {Field: "connection", Operator: ShowWhenSet},
		"url":        {Field: "connection", Value: "https://x"},
		"nested":     nil,
	}
	for _, f := range spec {
		w := want[f.Name]
		switch {
		case w == nil && f.ShowWhen != nil:
			t.Errorf("%s: show_when %+v, want none", f.Name, *f.ShowWhen)
		case w != nil && (f.ShowWhen == nil || *f.ShowWhen != *w):
			t.Errorf("%s: show_when %+v, want %+v", f.Name, f.ShowWhen, *w)
		}
	}
	if got := findField(spec, "nested").Fields[0].ShowWhen; got == nil || got.Operator != ShowWhenUnset {
		t.Errorf("nested inner: show_when %+v, want connection unset", got)
	}
	if err := ValidateConfigSpec(spec); err != nil {
		t.Errorf("ValidateConfigSpec: %v", err)
	}
}

func TestGenerateConfigSpecLabel(t *testing.T) {
	spec := GenerateConfigSpec(showWhenConfig{})
	for name, want := range map[string]string{"token": "Access token", "max_age": "Active for (days)", "branches": "Branches"} {
		if got := findField(spec, name).Label; got != want {
			t.Errorf("%s: label %q, want %q", name, got, want)
		}
	}
}

// Equals is sent without an operator, so a host that predates operators
// reads the same JSON it always did.
func TestShowWhenJSONIsBackwardsCompatible(t *testing.T) {
	for tag, want := range map[string]string{
		"branches:active":        `{"field":"branches","value":"active"}`,
		"branches:equals:active": `{"field":"branches","value":"active"}`,
		"connection:unset":       `{"field":"connection","value":"","operator":"unset"}`,
		"branches:not_equals:x":  `{"field":"branches","value":"x","operator":"not_equals"}`,
	} {
		w, err := ParseShowWhen(tag)
		if err != nil {
			t.Fatalf("%s: %v", tag, err)
		}
		got, _ := json.Marshal(w)
		if string(got) != want {
			t.Errorf("%s: %s, want %s", tag, got, want)
		}
	}
	var old ShowWhen
	if err := json.Unmarshal([]byte(`{"field":"a","value":"b"}`), &old); err != nil || old.Operator != "" {
		t.Errorf("old JSON decoded as %+v, %v", old, err)
	}
}

func TestParseShowWhenRejectsMalformedTags(t *testing.T) {
	for _, tag := range []string{"", "branches", ":active", "branches:", "connection:set:x", "connection:unset:", "branches:equals", "branches:not_equals:"} {
		if w, err := ParseShowWhen(tag); err == nil {
			t.Errorf("%q parsed as %+v, want an error", tag, *w)
		}
	}
}

func TestGenerateConfigSpecPanicsOnMalformedShowWhen(t *testing.T) {
	type bad struct {
		Token string `json:"token" show_when:"connection"`
	}
	defer func() {
		r := recover()
		if r == nil || !strings.Contains(r.(string), `"token"`) {
			t.Errorf("recovered %v, want a panic naming the field", r)
		}
	}()
	GenerateConfigSpec(bad{})
}

func TestValidateConfigSpec(t *testing.T) {
	base := []ConfigField{{Name: "connection"}, {Name: "mode"}}
	cases := map[string]*ShowWhen{
		"missing field":    {Field: "nope", Operator: ShowWhenUnset},
		"no field":         {Operator: ShowWhenSet},
		"itself":           {Field: "x", Operator: ShowWhenSet},
		"unknown operator": {Field: "mode", Operator: "contains", Value: "a"},
		"equals no value":  {Field: "mode"},
		"not equals empty": {Field: "mode", Operator: ShowWhenNotEquals},
		"set with a value": {Field: "connection", Operator: ShowWhenSet, Value: "x"},
		"unset with value": {Field: "connection", Operator: ShowWhenUnset, Value: "x"},
	}
	for name, w := range cases {
		spec := append(append([]ConfigField{}, base...), ConfigField{Name: "x", ShowWhen: w})
		if err := ValidateConfigSpec(spec); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	for name, w := range map[string]*ShowWhen{
		"equals":         {Field: "mode", Value: "a"},
		"explicit equal": {Field: "mode", Operator: ShowWhenEquals, Value: "a"},
		"unset":          {Field: "connection", Operator: ShowWhenUnset},
	} {
		spec := append(append([]ConfigField{}, base...), ConfigField{Name: "x", ShowWhen: w})
		if err := ValidateConfigSpec(spec); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A nested field may name a top-level one, as the UI resolves it there.
	nested := append(append([]ConfigField{}, base...), ConfigField{Name: "obj", Fields: []ConfigField{
		{Name: "inner", ShowWhen: &ShowWhen{Field: "connection", Operator: ShowWhenUnset}},
		{Name: "bad", ShowWhen: &ShowWhen{Field: "gone", Operator: ShowWhenSet}},
	}})
	if err := ValidateConfigSpec(nested); err == nil || !strings.Contains(err.Error(), `"obj.bad"`) {
		t.Errorf("nested: %v, want an error naming obj.bad", err)
	}
}

func TestDescriptionAndGroupOverrides(t *testing.T) {
	spec := DeriveSpec(struct {
		BaseConfig `json:",inline" group:"Advanced"`
	}{}, Override("zone", Description("Tells two systems apart."), Group("Advanced")))
	zone := findField(spec, "zone")
	if zone.Description != "Tells two systems apart." || zone.Group != "Advanced" {
		t.Errorf("zone: %+v", *zone)
	}
	if got := findField(spec, "tags").Group; got != "Advanced" {
		t.Errorf("tags: group %q, want Advanced from the embed", got)
	}
}
