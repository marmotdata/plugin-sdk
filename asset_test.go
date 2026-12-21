package pluginsdk

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// AttachOnly is a new omitempty field, so an asset without it encodes exactly as it did before it existed, and a host or plugin on an older SDK reads an attach-only asset as it always read an asset.
func TestAssetAttachOnlyIsOptionalOnTheWire(t *testing.T) {
	name := "orders"
	mrnValue := "mrn://asset/table/postgresql/shop.public.orders"
	plain, err := json.Marshal(Asset{Name: &name, Type: "Table", Providers: []string{"PostgreSQL"}, MRN: &mrnValue})
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"orders","type":"Table","providers":["PostgreSQL"],"mrn":"mrn://asset/table/postgresql/shop.public.orders"}`, string(plain))

	attached, err := json.Marshal(Asset{Name: &name, Type: "Table", Providers: []string{"PostgreSQL"}, MRN: &mrnValue, AttachOnly: true})
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"orders","type":"Table","providers":["PostgreSQL"],"mrn":"mrn://asset/table/postgresql/shop.public.orders","attach_only":true}`, string(attached))

	// What an older SDK's Asset decodes from the same bytes.
	var old struct {
		Name      *string  `json:"name,omitempty"`
		Type      string   `json:"type"`
		Providers []string `json:"providers"`
		MRN       *string  `json:"mrn,omitempty"`
	}
	require.NoError(t, json.Unmarshal(attached, &old))
	assert.Equal(t, "orders", *old.Name)
	assert.Equal(t, mrnValue, *old.MRN)

	var back Asset
	require.NoError(t, json.Unmarshal(attached, &back))
	assert.True(t, back.AttachOnly)

	var fromOld Asset
	require.NoError(t, json.Unmarshal(plain, &fromOld))
	assert.False(t, fromOld.AttachOnly)
}
