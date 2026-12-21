package pluginsdk

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The links are new omitempty fields, so a term without them encodes exactly as it did before they existed, and a host or plugin on an older SDK reads a term with them as it always did.
func TestGlossaryTermLinksAreOptionalOnTheWire(t *testing.T) {
	plain, err := json.Marshal(GlossaryTerm{Name: "Revenue", Definition: "Money in."})
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"Revenue","definition":"Money in."}`, string(plain))

	linked, err := json.Marshal(GlossaryTerm{Name: "Revenue", Definition: "Money in.", RelatedTerms: []string{"Profit"}, AssetMRNs: []string{"mrn://asset/table/postgresql/shop.public.orders"}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"Revenue","definition":"Money in.","related_terms":["Profit"],"asset_mrns":["mrn://asset/table/postgresql/shop.public.orders"]}`, string(linked))

	// What an older SDK's GlossaryTerm decodes from the same bytes.
	var old struct {
		Name       string `json:"name"`
		Definition string `json:"definition"`
	}
	require.NoError(t, json.Unmarshal(linked, &old))
	assert.Equal(t, "Revenue", old.Name)

	var back GlossaryTerm
	require.NoError(t, json.Unmarshal(linked, &back))
	assert.Equal(t, []string{"Profit"}, back.RelatedTerms)
	assert.Equal(t, []string{"mrn://asset/table/postgresql/shop.public.orders"}, back.AssetMRNs)
}
