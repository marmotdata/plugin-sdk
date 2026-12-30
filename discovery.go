package pluginsdk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// DiscoveryResult is the outcome of one discovery run.
type DiscoveryResult struct {
	Assets        []Asset           `json:"assets"`
	Lineage       []LineageEdge     `json:"lineage"`
	Documentation []Documentation   `json:"documentation"`
	Statistics    []Statistic       `json:"statistics"`
	RunHistory    []AssetRunHistory `json:"run_history,omitempty"`
	GlossaryTerms []GlossaryTerm    `json:"glossary_terms,omitempty"`
	// ZoneBindings tell Marmot which zone the hosts this plugin
	// connected to belong to, so another plugin that only knows a host, such
	// as a Kafka Connect sink, lands its lineage on the right system.
	ZoneBindings []ZoneBinding `json:"zone_bindings,omitempty"`
	// ReachedAt are the hosts this run reached its source at: the name in the settings and the address the connection went to. Marmot works out from them where the source itself runs, such as in which cluster, which it has to know before it follows a pointer that means something there only.
	ReachedAt []Identifier `json:"reached_at,omitempty"`
	// NotRead names the parts of the source this run could not read, such as a machine that is off. Marmot removes what a successful run no longer sends, so for each part named here it keeps what earlier runs sent and shows the run as succeeded with a warning. Leave the assets of an unread part out of Assets: what is sent counts as read. Return an error instead when nothing could be read. On a Marmot that predates this field the SDK turns the result into an error, so the run fails and nothing is removed.
	NotRead []NotRead `json:"not_read,omitempty"`
}

// NotRead is one part of the source a run could not read, named by the asset it sits under, by asset type or by both, which means the assets of that type under that asset.
type NotRead struct {
	// Under is the MRN of the asset that holds the part, whether or not this run sends that asset. It covers the asset itself and everything below it by the CONTAINS edges earlier runs of the pipeline sent.
	Under string `json:"under,omitempty"`
	// Type is an asset type, and covers every asset of that type and everything below them.
	Type string `json:"type,omitempty"`
	// Reason says which part was not read and why, and what to do about it when there is something, in full sentences a person reads: "The node pve2 is off." Marmot adds how much it kept.
	Reason string `json:"reason"`
}

type acceptNotReadKey struct{}

// AcceptNotRead tells the plugin that whoever takes the result of this Discover call keeps the parts in DiscoveryResult.NotRead. A host calls it only when that is so: without it a plugin that could not read everything fails its run instead.
func AcceptNotRead(ctx context.Context) context.Context {
	return context.WithValue(ctx, acceptNotReadKey{}, true)
}

// AcceptsNotRead reports whether the host called AcceptNotRead. A plugin rarely asks, since the SDK fails the run by itself when the host did not.
func AcceptsNotRead(ctx context.Context) bool {
	accepts, _ := ctx.Value(acceptNotReadKey{}).(bool)
	return accepts
}

// checkNotRead refuses a result whose unread parts are not said well enough to keep them, one that read nothing at all and one the host would take as complete.
func checkNotRead(result *DiscoveryResult, accepted bool) error {
	if result == nil || len(result.NotRead) == 0 {
		return nil
	}
	var reasons []string
	for i, part := range result.NotRead {
		reason := strings.TrimSpace(part.Reason)
		if reason == "" {
			return fmt.Errorf("the plugin gave no reason for part %d it could not read", i+1)
		}
		if part.Under == "" && part.Type == "" {
			return fmt.Errorf("the plugin did not say which assets it could not read: %s", reason)
		}
		if !slices.Contains(reasons, reason) {
			reasons = append(reasons, reason)
		}
	}
	if !accepted {
		return errors.New(strings.Join(reasons, " "))
	}
	if len(result.Assets)+len(result.Lineage)+len(result.Documentation)+len(result.GlossaryTerms) == 0 {
		return fmt.Errorf("nothing could be read: %s", strings.Join(reasons, " "))
	}
	return nil
}

// ZoneBinding says that a provider reached at Host is Zone. An
// empty Zone is no zone.
type ZoneBinding struct {
	Provider string `json:"provider"`
	Host     string `json:"host"`
	Zone     string `json:"zone,omitempty"`
}
