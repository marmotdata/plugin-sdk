package pluginsdk

import "time"

// Asset is a discovered catalog asset.
type Asset struct {
	ParentMRN   *string           `json:"parent_mrn,omitempty"`
	Name        *string           `json:"name,omitempty"`
	Description *string           `json:"description,omitempty"`
	Type        string            `json:"type"`
	Providers   []string          `json:"providers"`
	MRN         *string           `json:"mrn,omitempty"`
	Schema      map[string]string `json:"schema,omitempty"`
	Metadata    map[string]any    `json:"metadata,omitempty"`
	Sources     []AssetSource     `json:"sources,omitempty"`
	Tags        []string          `json:"tags,omitempty"`
	// Terms are the Names of glossary terms assigned to this asset.
	Terms         []string               `json:"terms,omitempty"`
	Environments  map[string]Environment `json:"environments,omitempty"`
	Query         *string                `json:"query,omitempty"`
	QueryLanguage *string                `json:"query_language,omitempty"`
	ExternalLinks []AssetExternalLink    `json:"external_links,omitempty"`
	// PreviousMRNs are MRNs this asset was known by in earlier versions of
	// the plugin. Marmot moves an existing asset found under one of them to
	// the new MRN, keeping its id and everything people added to it, rather
	// than creating a second asset and deleting the first as stale.
	PreviousMRNs []string `json:"previous_mrns,omitempty"`
	// AttachOnly adds what this plugin says about the asset only when the catalog already holds it under MRN from another source, such as a data contract's owners on a table its own plugin discovered. Marmot skips an attach-only asset it does not hold, or holds only as a lineage stub, rather than creating a stand-in, reports it as skipped and attaches it on a later run once the asset exists; an attach-only asset never moves an asset from PreviousMRNs.
	AttachOnly bool `json:"attach_only,omitempty"`
	// AnswersTo are the exact names and addresses this asset is reached or named by, and PointsAt those of other things that it names, whichever system they are in. Marmot links two assets where exactly one answers to what the other points at, and the plugins need to know nothing of each other. A Marmot that predates these fields ignores them.
	AnswersTo []Identifier `json:"answers_to,omitempty"`
	PointsAt  []Pointer    `json:"points_at,omitempty"`
}

// AssetSource records which source contributed an asset's properties.
type AssetSource struct {
	Name       string         `json:"name"`
	LastSyncAt time.Time      `json:"last_sync_at"`
	Properties map[string]any `json:"properties"`
	Priority   int            `json:"priority"`
}

// AssetExternalLink is an external link attached to a single asset.
type AssetExternalLink struct {
	Name string `json:"name"`
	Icon string `json:"icon,omitempty"`
	URL  string `json:"url"`
}

// Environment describes an asset's presence in a named environment.
type Environment struct {
	Name     string         `json:"name"`
	Path     string         `json:"path"`
	Metadata map[string]any `json:"metadata,omitempty"`
}
