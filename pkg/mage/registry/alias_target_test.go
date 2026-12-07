package registry

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRegistryAliasTarget checks that AliasTarget resolves an alias to its
// command even when a command registered under the same name shadows it in Get.
func TestRegistryAliasTarget(t *testing.T) {
	r := NewRegistry()
	r.MustRegister(NewNamespaceCommand("build", "default").
		WithFunc(func() error { return nil }).
		WithAliases("build", "compile").
		MustBuild())
	r.MustRegister(NewCommand("build").WithFunc(func() error { return nil }).MustBuild())

	tests := []struct {
		name   string
		alias  string
		want   string
		wantOK bool
	}{
		{name: "alias shadowed by a command", alias: "build", want: "build:default", wantOK: true},
		{name: "plain alias", alias: "compile", want: "build:default", wantOK: true},
		{name: "case-insensitive", alias: "COMPILE", want: "build:default", wantOK: true},
		{name: "command name that is no alias", alias: "build:default"},
		{name: "unknown", alias: "deploy"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := r.AliasTarget(tt.alias)
			require.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}

	cmd, ok := r.Get("build")
	require.True(t, ok)
	assert.Equal(t, "build", cmd.FullName(), "Get returns the shadowing command")
}
