package pluginsdk

// GlossaryTerm is a business definition curated in the source system.
// Marmot stores these as first-class terms rather than tags so they can
// be browsed, nested and reused across assets.
type GlossaryTerm struct {
	Name        string `json:"name"`
	Definition  string `json:"definition"`
	Description string `json:"description,omitempty"`
	// Parent is the Name of the term this one sits under, empty for a root.
	Parent   string         `json:"parent,omitempty"`
	Synonyms []string       `json:"synonyms,omitempty"`
	Tags     []string       `json:"tags,omitempty"`
	Metadata map[string]any `json:"metadata,omitempty"`
	// RelatedTerms are the Names of terms that sit beside this one rather than above or below it, such as gross and net revenue. Marmot links them both ways; a name it does not know is skipped.
	RelatedTerms []string `json:"related_terms,omitempty"`
	// AssetMRNs are the MRNs of assets this term describes. Marmot links the term to each asset it already holds, including assets the same run sends, and skips the rest: a term never creates an asset.
	AssetMRNs []string `json:"asset_mrns,omitempty"`
}
