package version

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAppVersionNormalization(t *testing.T) {
	orig := Version
	t.Cleanup(func() { Version = orig })

	Version = "v2.1.0"
	require.Equal(t, "2.1.0", AppVersion())

	Version = "  V2.2.3-rc.1  "
	require.Equal(t, "2.2.3-rc.1", AppVersion())

	Version = "   "
	require.Equal(t, "0.0.0-dev", AppVersion())
}

func TestUpdatePublicKeyHelpers(t *testing.T) {
	orig := UpdatePublicKey
	t.Cleanup(func() { UpdatePublicKey = orig })

	UpdatePublicKey = ""
	require.False(t, HasUpdatePublicKey())
	require.Empty(t, EffectiveUpdatePublicKey())

	UpdatePublicKey = "  abc123==  "
	require.True(t, HasUpdatePublicKey())
	require.Equal(t, "abc123==", EffectiveUpdatePublicKey())
}
