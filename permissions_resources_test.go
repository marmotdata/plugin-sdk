package pluginsdk

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResourcesInAManifest(t *testing.T) {
	m, err := ParseManifest([]byte(manifestWith("  resources:\n    memory: 4GiB\n    processes: 512\n")))
	require.NoError(t, err)
	require.NotNil(t, m.Permissions.Resources)
	assert.Equal(t, uint64(4)<<30, m.Permissions.Resources.MemoryBytes())
	assert.Equal(t, 512, m.Permissions.Resources.Processes)
	assert.Equal(t, "memory: 4GiB, processes: 512", m.Permissions.Resources.String())

	m, err = ParseManifest([]byte(manifestWith("  resources:\n    memory: 512MiB\n")))
	require.NoError(t, err)
	assert.Equal(t, uint64(512)<<20, m.Permissions.Resources.MemoryBytes())
	assert.Zero(t, m.Permissions.Resources.Processes)

	m, err = ParseManifest([]byte(manifestWith("  resources:\n    processes: 1\n")))
	require.NoError(t, err)
	assert.Zero(t, m.Permissions.Resources.MemoryBytes())

	m, err = ParseManifest([]byte(manifestWith("  capabilities: [documentation]\n")))
	require.NoError(t, err)
	assert.Nil(t, m.Permissions.Resources)
	assert.Zero(t, m.Permissions.Resources.MemoryBytes(), "no declaration reads as nothing declared")

	for _, memory := range []string{"16MiB", "1024GiB", "1048576MiB"} {
		_, err := ParseManifest([]byte(manifestWith("  resources:\n    memory: " + memory + "\n")))
		assert.NoError(t, err, memory)
	}

	refused := map[string]struct{ resources, want string }{
		"bare number":        {"memory: 4096", "must be a whole number of MiB or GiB"},
		"decimal unit":       {"memory: 4GB", "must be a whole number of MiB or GiB"},
		"fraction":           {"memory: 1.5GiB", "must be a whole number of MiB or GiB"},
		"negative":           {`memory: "-1GiB"`, "must be a whole number of MiB or GiB"},
		"zero":               {"memory: 0GiB", "must be a whole number of MiB or GiB"},
		"lower case":         {"memory: 4gib", "must be a whole number of MiB or GiB"},
		"too little":         {"memory: 15MiB", "must be between 16MiB and 1024GiB"},
		"too much":           {"memory: 1025GiB", "must be between 16MiB and 1024GiB"},
		"too much in MiB":    {"memory: 1048577MiB", "must be between 16MiB and 1024GiB"},
		"negative processes": {"processes: -1", "processes -1 must be between 1 and 65536"},
		"too many processes": {"processes: 65537", "processes 65537 must be between 1 and 65536"},
		"unknown key":        {"cpu: 4", "cpu"},
		"empty":              {"memory: \"\"", "needs memory, processes or both"},
	}
	for name, c := range refused {
		t.Run(name, func(t *testing.T) {
			_, err := ParseManifest([]byte(manifestWith("  resources:\n    " + c.resources + "\n")))
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
			assert.Contains(t, err.Error(), "plugin manifest")
		})
	}
}

func TestResourcesGrowth(t *testing.T) {
	with := func(memory string, processes int) Permissions {
		return Permissions{Resources: &Resources{Memory: memory, Processes: processes}}
	}
	approved := with("2GiB", 256)

	for name, next := range map[string]Permissions{
		"the same":             with("2GiB", 256),
		"the same in MiB":      with("2048MiB", 256),
		"less memory":          with("1GiB", 256),
		"fewer processes":      with("2GiB", 64),
		"no memory declared":   with("", 256),
		"nothing declared":     {},
		"an empty declaration": {Resources: &Resources{}},
	} {
		t.Run(name, func(t *testing.T) {
			growth := approved.Diff(next)
			assert.Nil(t, growth.Resources)
			assert.True(t, growth.Empty())
			assert.True(t, approved.Covers(next))
		})
	}

	growth := approved.Diff(with("4GiB", 256))
	assert.Equal(t, &Resources{Memory: "4GiB"}, growth.Resources, "only what grew is reported")
	assert.False(t, growth.Empty())
	assert.False(t, approved.Covers(with("4GiB", 256)))

	growth = approved.Diff(with("2GiB", 1024))
	assert.Equal(t, &Resources{Processes: 1024}, growth.Resources)
	assert.False(t, growth.Empty())

	growth = approved.Diff(with("2049MiB", 257))
	assert.Equal(t, &Resources{Memory: "2049MiB", Processes: 257}, growth.Resources)

	// A plugin approved with no declaration that now makes one is asking for more than was shown.
	growth = Permissions{}.Diff(with("1GiB", 0))
	assert.Equal(t, &Resources{Memory: "1GiB"}, growth.Resources)
	assert.False(t, Permissions{}.Covers(with("", 8)))

	growth = MetaGrowth(&Meta{Permissions: &approved}, &Meta{Permissions: ptrTo(with("8GiB", 256))})
	assert.Equal(t, &Resources{Memory: "8GiB"}, growth.Resources)
	assert.True(t, MetaGrowth(&Meta{Permissions: &approved}, &Meta{}).Empty())

	assert.True(t, approved.Equal(with("2GiB", 256)))
	assert.True(t, approved.Equal(with("2048MiB", 256)))
	assert.False(t, approved.Equal(with("4GiB", 256)))
	assert.False(t, approved.Equal(with("1GiB", 256)))
	assert.False(t, approved.Equal(with("2GiB", 255)))
	assert.False(t, approved.Equal(Permissions{}))
	assert.False(t, Permissions{}.Equal(approved))
	assert.True(t, Permissions{}.Equal(Permissions{Resources: &Resources{}}))
}

func ptrTo[T any](v T) *T { return &v }
