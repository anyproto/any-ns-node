package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/anyproto/any-sync/net/secureservice"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetSecureService(t *testing.T) {
	t.Run("default config preserves zero value", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yml")
		require.NoError(t, os.WriteFile(path, []byte("{}\n"), 0600))

		conf, err := NewFromFile(path)
		require.NoError(t, err)

		assert.Equal(t, secureservice.Config{}, conf.GetSecureService())
	})

	t.Run("honors compatibleVersions and secure flags from yaml", func(t *testing.T) {
		const raw = `secure:
  requireClientAuth: true
  compatibleVersions: [12, 13, 14]
  disableSni: true
  enableQuicSni: true
`
		path := filepath.Join(t.TempDir(), "config.yml")
		require.NoError(t, os.WriteFile(path, []byte(raw), 0600))

		conf, err := NewFromFile(path)
		require.NoError(t, err)

		assert.Equal(t, secureservice.Config{
			RequireClientAuth:  true,
			CompatibleVersions: []uint32{12, 13, 14},
			DisableSNI:         true,
			EnableQuicSNI:      true,
		}, conf.GetSecureService())
	})
}
