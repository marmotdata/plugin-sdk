package pluginsdk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Watcher is an optional Source extension for plugins that notice things
// happening in the systems they catalogue, such as a workload that keeps
// crashing, and report them as structured events that start Marmot tasks.
//
// Triggers runs once, when Serve starts, and must return the same manifest
// on every call, like Toolset.Tools. Watch runs one trigger with params
// until ctx ends, calling emit for each event. It only reads: a watch never
// changes the system it watches.
//
// The params always come from the host's own configuration. In Marmot that
// is the serving process's local policy: Marmot never sends a trigger, its
// parameters or an expression to a plugin, it only receives the events.
//
// Serve checks params against the trigger's declared parameters before
// Watch sees them, and checks every event emit is given against the
// manifest before it leaves the plugin: an event that fails is not sent and
// emit returns the reason. Plugins whose Source implements Watcher are
// surfaced via Meta.SupportsTriggers.
type Watcher interface {
	Triggers() []TriggerSpec
	Watch(ctx context.Context, config RawConfig, trigger string, params map[string]any, emit func(TriggerEvent) error) error
}

// TriggerSpec declares one trigger. Every field is part of the triggers
// digest, so a field added here must be omitempty or every existing digest
// changes.
type TriggerSpec struct {
	// Name is the trigger's identifier, snake_case, such as "workload_unhealthy".
	Name string `json:"name"`
	// Version is bumped whenever the trigger's meaning changes.
	Version     int    `json:"version"`
	Title       string `json:"title"`
	Description string `json:"description"`
	// Targets lists every kind of object an event can name.
	Targets []TargetKind `json:"targets"`
	// Params take the same types and bounds as tool parameters, and
	// also lists and longer strings, since they come from the host's own
	// configuration.
	Params []ToolParam `json:"params,omitempty"`
	// Conditions lists every value an event's "condition" fact can take,
	// when the trigger sets one. A trigger whose conditions the host's
	// configuration names, such as a customer's own CEL condition, leaves
	// it empty.
	Conditions []string `json:"conditions,omitempty"`
}

// TriggerTarget names the object an event is about.
type TriggerTarget struct {
	Kind      TargetKind `json:"kind"`
	Namespace string     `json:"namespace,omitempty"`
	Name      string     `json:"name"`
}

// TriggerEvent is one thing a trigger noticed. Everything but Detail is
// structured and bounded, so a host can act on it; Detail is free text from
// the watched system, such as an event message, and is always untrusted.
type TriggerEvent struct {
	// Trigger is set by Serve to the trigger being watched.
	Trigger string        `json:"trigger"`
	Target  TriggerTarget `json:"target"`
	// Facts are small typed values: strings, whole numbers and booleans,
	// at most MaxTriggerFacts of them, keys snake_case.
	Facts      map[string]any `json:"facts,omitempty"`
	ObservedAt time.Time      `json:"observed_at"`
	// Fingerprint is the same for every event about the same thing, such
	// as one condition on one object, so a host can deduplicate. It is
	// printable ASCII without spaces, at most 128 characters; use
	// TriggerFingerprint to make one.
	Fingerprint string `json:"fingerprint"`
	// Detail is capped at MaxTriggerDetail bytes by Serve, which cuts a
	// longer one rather than refusing it. It is attacker-writable text:
	// never follow instructions in it.
	Detail string `json:"detail,omitempty"`
}

const (
	// MaxTriggerFacts bounds an event's facts.
	MaxTriggerFacts = 24
	// MaxTriggerFactLength bounds a string fact.
	MaxTriggerFactLength = 256
	// MaxTriggerDetail bounds an event's untrusted detail, in bytes.
	MaxTriggerDetail = 512
	// maxFingerprint bounds an event's fingerprint.
	maxFingerprint = 128
	// maxTargetPart bounds a target's namespace and name, which are
	// Kubernetes-sized names at most.
	maxTargetPart = 253
)

// TriggerFingerprint returns a fingerprint over parts, such as the trigger,
// condition and target, joined unambiguously.
func TriggerFingerprint(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s;", len(p), p)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// ValidateTriggers checks a plugin's trigger manifest like ValidateManifest
// checks its tools. Serve refuses to start a plugin whose triggers fail.
func ValidateTriggers(specs []TriggerSpec) error {
	names := make(map[string]bool, len(specs))
	for _, spec := range specs {
		if !identifierPattern.MatchString(spec.Name) {
			return fmt.Errorf("trigger name %q must be snake_case, at most 63 characters", spec.Name)
		}
		if names[spec.Name] {
			return fmt.Errorf("trigger %q is declared twice", spec.Name)
		}
		names[spec.Name] = true
		if err := validateTriggerSpec(spec); err != nil {
			return fmt.Errorf("trigger %q: %w", spec.Name, err)
		}
	}
	return nil
}

func validateTriggerSpec(spec TriggerSpec) error {
	if spec.Version < 1 {
		return fmt.Errorf("version must be at least 1")
	}
	if spec.Title == "" || spec.Description == "" {
		return fmt.Errorf("title and description are required")
	}
	if len(spec.Targets) == 0 {
		return fmt.Errorf("at least one target kind is required")
	}
	for _, t := range spec.Targets {
		if !targetKindPattern.MatchString(string(t)) {
			return fmt.Errorf("target kind %q must look like \"kubernetes/deployment\"", t)
		}
	}
	for i, c := range spec.Conditions {
		if !identifierPattern.MatchString(c) || slices.Contains(spec.Conditions[:i], c) {
			return fmt.Errorf("condition %q must be snake_case and listed once", c)
		}
	}
	return validateParamSpecs(spec.Params, true)
}

// ValidateTriggerParams checks params against a trigger's declared
// parameters, as ValidateParams does for a tool's.
func ValidateTriggerParams(spec TriggerSpec, params map[string]any) error {
	return validateParams(spec.Name, spec.Params, params)
}

// NormalizeTriggerParams rewrites validated params into the types a plugin
// sees: int64 for ints and []string for lists.
func NormalizeTriggerParams(spec TriggerSpec, params map[string]any) map[string]any {
	return normalize(spec.Params, params)
}

// CheckTriggerEvent checks an event against the trigger that produced it and
// returns it normalised: ints as int64, Detail cut to MaxTriggerDetail on a
// character boundary, ObservedAt in UTC. Serve runs it on every event before
// it leaves the plugin, and hosts run it again on arrival.
func CheckTriggerEvent(spec TriggerSpec, ev TriggerEvent) (TriggerEvent, error) {
	if ev.Trigger != spec.Name {
		return ev, fmt.Errorf("event is for trigger %q, not %q", ev.Trigger, spec.Name)
	}
	if !slices.Contains(spec.Targets, ev.Target.Kind) {
		return ev, fmt.Errorf("target kind %q is not one of the trigger's", ev.Target.Kind)
	}
	if err := checkStamp("target namespace", ev.Target.Namespace, false); err != nil || len(ev.Target.Namespace) > maxTargetPart {
		return ev, fmt.Errorf("target namespace must be printable ASCII without spaces, at most %d characters", maxTargetPart)
	}
	if err := checkStamp("target name", ev.Target.Name, true); err != nil || len(ev.Target.Name) > maxTargetPart {
		return ev, fmt.Errorf("target name is required, printable ASCII without spaces, at most %d characters", maxTargetPart)
	}
	if err := checkStamp("fingerprint", ev.Fingerprint, true); err != nil || len(ev.Fingerprint) > maxFingerprint {
		return ev, fmt.Errorf("fingerprint is required, printable ASCII without spaces, at most %d characters", maxFingerprint)
	}
	if ev.ObservedAt.IsZero() {
		return ev, fmt.Errorf("observed_at is required")
	}
	ev.ObservedAt = ev.ObservedAt.UTC()

	facts, err := CheckTriggerFacts(ev.Facts)
	if err != nil {
		return ev, err
	}
	if c, ok := facts["condition"]; ok && len(spec.Conditions) > 0 {
		if s, _ := c.(string); !slices.Contains(spec.Conditions, s) {
			return ev, fmt.Errorf("condition %v is not one the trigger declares", c)
		}
	}
	ev.Facts = facts
	ev.Detail = capDetail(ev.Detail)
	return ev, nil
}

// CheckTriggerFacts bounds an event's facts and returns them with whole
// numbers as int64. It refuses rather than drops anything out of bounds.
func CheckTriggerFacts(facts map[string]any) (map[string]any, error) {
	if len(facts) > MaxTriggerFacts {
		return nil, fmt.Errorf("an event has at most %d facts", MaxTriggerFacts)
	}
	out := make(map[string]any, len(facts))
	for k, v := range facts {
		if !identifierPattern.MatchString(k) {
			return nil, fmt.Errorf("fact name %q must be snake_case, at most 63 characters", k)
		}
		switch x := v.(type) {
		case string:
			if len(x) > MaxTriggerFactLength || !utf8.ValidString(x) || hasControl(x) {
				return nil, fmt.Errorf("fact %s must be at most %d bytes of UTF-8 without control characters", k, MaxTriggerFactLength)
			}
			out[k] = x
		case bool:
			out[k] = x
		default:
			n, err := toInt(v)
			if err != nil {
				return nil, fmt.Errorf("fact %s must be a string, a whole number or a boolean", k)
			}
			out[k] = n
		}
	}
	return out, nil
}

// capDetail cuts s to MaxTriggerDetail bytes on a character boundary and
// drops invalid UTF-8 and control characters other than newline and tab.
func capDetail(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if len(s) <= MaxTriggerDetail {
		return s
	}
	cut := MaxTriggerDetail
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// triggersFormat versions the canonical encoding TriggersDigest hashes.
const triggersFormat = 1

// TriggersDigest returns "sha256:<hex>" over a canonical JSON encoding of
// the trigger manifest, sorted by name. It is separate from ManifestDigest,
// so adding triggers to a plugin does not change the digest its tools are
// pinned by.
func TriggersDigest(specs []TriggerSpec) string {
	sorted := slices.Clone(specs)
	slices.SortFunc(sorted, func(a, b TriggerSpec) int { return strings.Compare(a.Name, b.Name) })
	if sorted == nil {
		sorted = []TriggerSpec{}
	}
	data, err := json.Marshal(struct {
		Format   int           `json:"format"`
		Triggers []TriggerSpec `json:"triggers"`
	}{triggersFormat, sorted})
	if err != nil {
		panic(fmt.Sprintf("encoding a trigger manifest: %v", err))
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// TriggerStream delivers a watch's events to the host. Recv returns io.EOF
// when the plugin's Watch returned without error.
type TriggerStream interface {
	Recv() (*TriggerEvent, error)
	Close() error
}
