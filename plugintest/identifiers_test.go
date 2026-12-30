package plugintest

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pluginsdk "github.com/marmotdata/plugin-sdk"
)

func TestIdentifiersReachTheHostWithoutCredentials(t *testing.T) {
	host := func(value string) pluginsdk.Identifier {
		return pluginsdk.Identifier{Kind: pluginsdk.IdentifierHost, Value: value}
	}
	result, err := Build(t, "testdata/echoplugin").Discover(context.Background(), pluginsdk.RawConfig{
		"name":       "loki",
		"answers_to": []pluginsdk.Identifier{host("loki.monitoring.svc:80").In("kubernetes:0a1b"), host("http://hidden:p a@h")},
		"points_at": []pluginsdk.Pointer{
			host("http://reader:hidden@loki.example.org/x?token=hidden").As(pluginsdk.RelationServedBy, pluginsdk.EvidenceAddress),
			host("loki.example.org:80").As("hidden", pluginsdk.EvidenceAddress),
		},
		"reached_at": []pluginsdk.Identifier{host("reader:hidden@grafana.example.org:443")},
	})
	require.NoError(t, err)
	require.Len(t, result.Assets, 1)
	assert.Equal(t, []pluginsdk.Identifier{host("loki.monitoring.svc:80").In("kubernetes:0a1b")}, result.Assets[0].AnswersTo)
	assert.Equal(t, []pluginsdk.Pointer{host("loki.example.org:80").As(pluginsdk.RelationServedBy, pluginsdk.EvidenceAddress)}, result.Assets[0].PointsAt)
	assert.Equal(t, []pluginsdk.Identifier{host("grafana.example.org:443")}, result.ReachedAt)
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "hidden")
}

func TestAPluginThatDeclaresNoIdentifiersSendsNone(t *testing.T) {
	result, err := Build(t, "testdata/echoplugin").Discover(context.Background(), pluginsdk.RawConfig{"name": "loki"})
	require.NoError(t, err)
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	for _, field := range []string{"answers_to", "points_at", "reached_at"} {
		assert.NotContains(t, string(raw), field)
	}
}
