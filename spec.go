package pluginsdk

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

type FieldType string

const (
	FieldTypeString      FieldType = "string"
	FieldTypeInt         FieldType = "int"
	FieldTypeBool        FieldType = "bool"
	FieldTypeSelect      FieldType = "select"
	FieldTypeMultiselect FieldType = "multiselect"
	FieldTypePassword    FieldType = "password"
	FieldTypeObject      FieldType = "object"
)

// Operators a ShowWhen compares with.
const (
	// ShowWhenEquals shows the field while Field holds Value. It is the
	// default, so it is sent as an empty operator and specs read the same
	// to a host that predates operators.
	ShowWhenEquals = "equals"
	// ShowWhenNotEquals shows the field while Field holds anything but Value.
	ShowWhenNotEquals = "not_equals"
	// ShowWhenSet shows the field while Field has a non-empty value.
	ShowWhenSet = "set"
	// ShowWhenUnset shows the field while Field is empty or absent, such as
	// the sign-in fields a connection makes unnecessary.
	ShowWhenUnset = "unset"
)

// ShowWhen makes a field visible only while another field meets a
// condition. Field names a sibling, or a top-level field when no sibling
// has that name.
type ShowWhen struct {
	Field string `json:"field"`
	Value string `json:"value"`
	// Operator is one of the ShowWhen operators. Empty means equals, so a
	// spec written before operators existed keeps its meaning. Value is
	// ignored by set and unset.
	Operator string `json:"operator,omitempty"`
}

type ConfigField struct {
	Name        string        `json:"name"`
	Type        FieldType     `json:"type"`
	Label       string        `json:"label"`
	Description string        `json:"description"`
	Required    bool          `json:"required"`
	Default     interface{}   `json:"default,omitempty"`
	Options     []FieldOption `json:"options,omitempty"`
	Validation  *Validation   `json:"validation,omitempty"`
	Sensitive   bool          `json:"sensitive"`
	Placeholder string        `json:"placeholder,omitempty"`
	Fields      []ConfigField `json:"fields,omitempty"`
	IsArray     bool          `json:"is_array,omitempty"`
	ShowWhen    *ShowWhen     `json:"show_when,omitempty"`
	Hidden      bool          `json:"hidden,omitempty"`
	// Group names the section a field belongs to in the UI. Fields without
	// one are shown first; other groups follow as expanded sections in the
	// order they first appear, except "Advanced", which is collapsed at the
	// bottom. A group of only booleans renders as a checklist.
	Group string `json:"group,omitempty"`
	// File marks a setting whose value is a path the plugin reads from the
	// machine it runs on, such as a token, key or certificate file. A host
	// that runs plugins for other people uses it to refuse paths it has not
	// allowed, since the plugin would otherwise read any file the host can.
	File bool `json:"file,omitempty"`
}

type FieldOption struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type Validation struct {
	Pattern string `json:"pattern,omitempty"`
	Min     *int   `json:"min,omitempty"`
	Max     *int   `json:"max,omitempty"`
	MinLen  *int   `json:"min_len,omitempty"`
	MaxLen  *int   `json:"max_len,omitempty"`
}

// GenerateConfigSpec builds a config spec from a plugin config struct
// using reflection over its json/description/validate/... struct tags.
//
// A `label:"..."` tag sets the field's label; without one the label is
// the json name in sentence case. Write labels in sentence case, such as
// "Pull requests". The description tag is shown as a tooltip beside the
// field, so keep it to one or two plain sentences and do not name other
// config keys in it: people see labels, not keys.
//
// A `show_when` tag shows the field only while another field meets a
// condition:
//
//   - `show_when:"branches:active"` while branches equals active
//   - `show_when:"branches:equals:active"` the same, spelt out
//   - `show_when:"branches:not_equals:all"` while branches is anything but all
//   - `show_when:"connection:set"` while connection has a value
//   - `show_when:"connection:unset"` while connection is empty or absent
//
// A second part naming an operator is always read as the operator, so a
// field shown when another equals the literal "set" is written
// `show_when:"mode:equals:set"`. Everything after the first colon, or
// after the operator, is the value, colons included. A tag that does not
// parse panics: Meta is built at startup, so a typo should stop the
// plugin rather than leave a field always shown.
//
// A `file:"true"` tag marks a setting whose value is a path the plugin
// reads from its own machine, such as a token or certificate file. Tag
// every such setting: a host that runs plugins for other people refuses a
// path it has not allowed.
//
// A `group:"<label>"` tag puts a field in a named UI section. On an
// inline embedded struct the tag applies to every field inside it that
// does not set its own. Leave the fields needed to connect untagged so
// they are shown first, and use these labels so sections read the same
// across plugins:
//
//   - "Authentication": alternative sign-in methods, tokens and TLS
//   - "Discovery": what to discover and which resources to include or skip
//   - "Advanced": tuning such as page sizes, limits, timeouts and statistics
//   - "AI enrichment": settings that call an AI service during discovery
func GenerateConfigSpec(configType interface{}) []ConfigField {
	return generateConfigSpecRecursive(configType, "", "")
}

func generateConfigSpecRecursive(configType interface{}, prefix, inheritedGroup string) []ConfigField {
	var fields []ConfigField

	t := reflect.TypeOf(configType)
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)

		jsonTag := field.Tag.Get("json")

		// Handle inline embedded structs by recursively processing their fields
		if jsonTag != "" && strings.Contains(jsonTag, "inline") {
			embeddedType := field.Type
			if embeddedType.Kind() == reflect.Pointer {
				embeddedType = embeddedType.Elem()
			}

			if embeddedType.Kind() == reflect.Struct {
				embeddedInstance := reflect.New(embeddedType).Interface()
				group := field.Tag.Get("group")
				if group == "" {
					group = inheritedGroup
				}
				embeddedFields := generateConfigSpecRecursive(embeddedInstance, prefix, group)
				fields = append(fields, embeddedFields...)
			}
			continue
		}

		if field.Anonymous {
			continue
		}

		if jsonTag == "" || jsonTag == "-" {
			continue
		}

		jsonName := strings.Split(jsonTag, ",")[0]

		description := field.Tag.Get("description")
		sensitive := field.Tag.Get("sensitive") == "true"
		hidden := field.Tag.Get("hidden") == "true"
		file := field.Tag.Get("file") == "true"
		defaultValue := field.Tag.Get("default")
		validateTag := field.Tag.Get("validate")

		fieldType := inferFieldType(field.Type, sensitive)

		required := false
		if validateTag != "" {
			required = strings.Contains(validateTag, "required")
		}

		label := field.Tag.Get("label")
		if label == "" {
			label = toLabel(jsonName)
		}

		group := field.Tag.Get("group")
		if group == "" {
			group = inheritedGroup
		}

		configField := ConfigField{
			Group:       group,
			Name:        jsonName,
			Type:        fieldType,
			Label:       label,
			Description: description,
			Required:    required,
			Sensitive:   sensitive,
			Hidden:      hidden,
			File:        file,
		}

		if defaultValue != "" {
			configField.Default = parseDefault(defaultValue, field.Type)
		}

		// Parse oneof validation and convert to dropdown options
		if validateTag != "" && strings.Contains(validateTag, "oneof=") {
			options := parseOneOfOptions(validateTag)
			if len(options) > 0 {
				configField.Type = FieldTypeSelect
				configField.Options = options
			}
		}

		if tag, ok := field.Tag.Lookup("show_when"); ok {
			showWhen, err := ParseShowWhen(tag)
			if err != nil {
				panic(fmt.Sprintf("pluginsdk: field %q: %v", prefix+jsonName, err))
			}
			configField.ShowWhen = showWhen
		}

		// Handle nested structs and arrays of structs
		if fieldType == FieldTypeObject {
			nestedType := field.Type
			if nestedType.Kind() == reflect.Pointer {
				nestedType = nestedType.Elem()
			}

			if nestedType.Kind() == reflect.Slice {
				elemType := nestedType.Elem()
				if elemType.Kind() == reflect.Struct {
					configField.IsArray = true
					nestedInstance := reflect.New(elemType).Interface()
					configField.Fields = generateConfigSpecRecursive(nestedInstance, prefix+jsonName+".", "")
				}
			} else if nestedType.Kind() == reflect.Struct {
				nestedInstance := reflect.New(nestedType).Interface()
				configField.Fields = generateConfigSpecRecursive(nestedInstance, prefix+jsonName+".", "")
			}
		}

		fields = append(fields, configField)
	}

	return fields
}

// ParseShowWhen parses a show_when struct tag; GenerateConfigSpec
// documents the syntax. Equals is returned as an empty operator, the form
// hosts that predate operators understand.
func ParseShowWhen(tag string) (*ShowWhen, error) {
	field, rest, ok := strings.Cut(tag, ":")
	if !ok || field == "" {
		return nil, fmt.Errorf("show_when %q is not field:value or field:operator[:value]", tag)
	}
	op, value, hasValue := strings.Cut(rest, ":")
	switch op {
	case ShowWhenSet, ShowWhenUnset:
		if hasValue {
			return nil, fmt.Errorf("show_when %q: %s takes no value", tag, op)
		}
		return &ShowWhen{Field: field, Operator: op}, nil
	case ShowWhenEquals, ShowWhenNotEquals:
		if value == "" {
			return nil, fmt.Errorf("show_when %q: %s needs a value", tag, op)
		}
		if op == ShowWhenEquals {
			op = ""
		}
		return &ShowWhen{Field: field, Operator: op, Value: value}, nil
	}
	if rest == "" {
		return nil, fmt.Errorf("show_when %q needs a value; use %s:unset for an empty field", tag, field)
	}
	return &ShowWhen{Field: field, Value: rest}, nil
}

// ValidateConfigSpec checks every show_when in a spec: its operator is
// known, it has a value exactly when its operator needs one, and the field
// it names exists beside it or at the top level. A plugin should call it
// from a test, since a show_when naming a missing field hides its field
// for good, or, depending on the operator, never hides it.
func ValidateConfigSpec(spec []ConfigField) error {
	return validateSpecLevel(spec, spec, "")
}

func validateSpecLevel(fields, root []ConfigField, prefix string) error {
	names := make(map[string]bool, len(fields))
	for _, f := range fields {
		names[f.Name] = true
	}
	topLevel := make(map[string]bool, len(root))
	for _, f := range root {
		topLevel[f.Name] = true
	}
	for _, f := range fields {
		path := prefix + f.Name
		if w := f.ShowWhen; w != nil {
			switch {
			case w.Field == "":
				return fmt.Errorf("field %q: show_when names no field", path)
			case w.Field == f.Name:
				return fmt.Errorf("field %q: show_when names the field itself", path)
			case !names[w.Field] && !topLevel[w.Field]:
				return fmt.Errorf("field %q: show_when names %q, which is not in the spec", path, w.Field)
			}
			switch w.Operator {
			case "", ShowWhenEquals, ShowWhenNotEquals:
				if w.Value == "" {
					return fmt.Errorf("field %q: show_when on %q needs a value", path, w.Field)
				}
			case ShowWhenSet, ShowWhenUnset:
				if w.Value != "" {
					return fmt.Errorf("field %q: show_when %s on %q takes no value", path, w.Operator, w.Field)
				}
			default:
				return fmt.Errorf("field %q: show_when operator %q is not one of equals, not_equals, set or unset", path, w.Operator)
			}
		}
		if err := validateSpecLevel(f.Fields, root, path+"."); err != nil {
			return err
		}
	}
	return nil
}

func parseOneOfOptions(validateTag string) []FieldOption {
	parts := strings.Split(validateTag, "oneof=")
	if len(parts) < 2 {
		return nil
	}

	oneofPart := parts[1]
	if idx := strings.Index(oneofPart, ","); idx != -1 {
		oneofPart = oneofPart[:idx]
	}

	values := strings.Fields(oneofPart)
	if len(values) == 0 {
		return nil
	}

	options := make([]FieldOption, 0, len(values))
	for _, value := range values {
		options = append(options, FieldOption{
			Label: toLabel(value),
			Value: value,
		})
	}

	return options
}

func inferFieldType(t reflect.Type, sensitive bool) FieldType {
	if sensitive {
		return FieldTypePassword
	}

	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	switch t.Kind() {
	case reflect.String:
		return FieldTypeString
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return FieldTypeInt
	case reflect.Bool:
		return FieldTypeBool
	case reflect.Slice:
		elemType := t.Elem()
		if elemType.Kind() == reflect.Struct {
			return FieldTypeObject
		}
		return FieldTypeMultiselect
	case reflect.Struct:
		return FieldTypeObject
	default:
		return FieldTypeString
	}
}

// labelAcronyms keeps well-known initialisms upper case in derived labels.
var labelAcronyms = map[string]string{
	"api": "API", "aws": "AWS", "ca": "CA", "cpu": "CPU", "dns": "DNS", "gcp": "GCP",
	"http": "HTTP", "https": "HTTPS", "id": "ID", "ids": "IDs", "ip": "IP", "jwt": "JWT",
	"oauth": "OAuth", "sql": "SQL", "ssh": "SSH", "ssl": "SSL", "tls": "TLS", "ttl": "TTL",
	"uri": "URI", "url": "URL", "urls": "URLs", "uuid": "UUID",
}

// toLabel turns a json name into a sentence-case label: "cluster_name"
// becomes "Cluster name" and "api_url" becomes "API URL".
func toLabel(fieldName string) string {
	parts := strings.Split(fieldName, "_")
	out := parts[:0]
	for _, part := range parts {
		if part == "" {
			continue
		}
		if a, ok := labelAcronyms[strings.ToLower(part)]; ok {
			part = a
		} else if len(out) == 0 {
			part = strings.ToUpper(part[0:1]) + part[1:]
		}
		out = append(out, part)
	}
	return strings.Join(out, " ")
}

func parseDefault(value string, t reflect.Type) interface{} {
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if val, err := strconv.ParseInt(value, 10, 64); err == nil {
			return val
		}
	case reflect.Bool:
		if val, err := strconv.ParseBool(value); err == nil {
			return val
		}
	case reflect.String:
		return value
	}
	return value
}
