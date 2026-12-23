package plugintest

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pluginsdk "github.com/marmotdata/plugin-sdk"
	"github.com/marmotdata/plugin-sdk/proto"
)

const pve2 = "mrn://asset/node/proxmox/pve2"

func notReadConfig(nothing bool, parts ...pluginsdk.NotRead) pluginsdk.RawConfig {
	return pluginsdk.RawConfig{"name": "pve1", "not_read": parts, "nothing": nothing}
}

func TestNotReadReachesAHostThatKeepsIt(t *testing.T) {
	bin := Build(t, "testdata/echoplugin")
	parts := []pluginsdk.NotRead{{Under: pve2, Reason: "The node pve2 is off."}, {Type: "Tunnel", Reason: "The token can't read tunnels."}}
	result, err := bin.Discover(pluginsdk.AcceptNotRead(context.Background()), notReadConfig(false, parts...))
	require.NoError(t, err)
	assert.Equal(t, parts, result.NotRead)
	require.Len(t, result.Assets, 1)
	assert.Equal(t, true, result.Assets[0].Metadata["accepts_not_read"])
}

func TestNotReadFailsTheRunOfAHostThatWouldNotKeepIt(t *testing.T) {
	bin := Build(t, "testdata/echoplugin")
	config := notReadConfig(false, pluginsdk.NotRead{Under: pve2, Reason: "The node pve2 is off."}, pluginsdk.NotRead{Type: "Tunnel", Reason: "The token can't read tunnels."})

	_, err := bin.Discover(context.Background(), config)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "The node pve2 is off. The token can't read tunnels.")

	// The request exactly as a host from before the field sends it.
	raw, err := json.Marshal(config)
	require.NoError(t, err)
	_, err = rawClient(t, bin).Discover(context.Background(), &proto.DiscoverRequest{ConfigJson: raw})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "The node pve2 is off.")
}

func TestARunThatReadEverythingNeedsNoHostThatKeepsParts(t *testing.T) {
	result, err := Build(t, "testdata/echoplugin").Discover(context.Background(), pluginsdk.RawConfig{"name": "pve1"})
	require.NoError(t, err)
	assert.Empty(t, result.NotRead)
	assert.Equal(t, false, result.Assets[0].Metadata["accepts_not_read"])
}

func TestNotReadRefusesWhatCannotBeKept(t *testing.T) {
	bin := Build(t, "testdata/echoplugin")
	for name, tc := range map[string]struct {
		config pluginsdk.RawConfig
		want   string
	}{
		"no reason":    {notReadConfig(false, pluginsdk.NotRead{Under: pve2, Reason: " "}), "gave no reason for part 1"},
		"no assets":    {notReadConfig(false, pluginsdk.NotRead{Reason: "The node pve2 is off."}), "did not say which assets it could not read: The node pve2 is off."},
		"nothing read": {notReadConfig(true, pluginsdk.NotRead{Under: pve2, Reason: "The node pve2 is off."}), "nothing could be read: The node pve2 is off."},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := bin.Discover(pluginsdk.AcceptNotRead(context.Background()), tc.config)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}
