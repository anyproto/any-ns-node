package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/anyproto/any-sync/accountservice"
	"github.com/anyproto/any-sync/app"
	"github.com/anyproto/any-sync/net/transport/quic"
	"github.com/anyproto/any-sync/net/transport/yamux"
	"github.com/anyproto/any-sync/nodeconf"
	"github.com/anyproto/any-sync/util/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/anyproto/any-ns-node/config"
)

func TestBootstrap_Order(t *testing.T) {
	t.Run("server registers nodeconfstore before nodeconf and transports last", func(t *testing.T) {
		a := new(app.App)
		BootstrapServer(a)
		names := a.ComponentNames()

		storeIdx := slices.Index(names, nodeconf.CNameStore)
		confIdx := slices.Index(names, nodeconf.CName)
		accIdx := slices.Index(names, accountservice.CName)
		require.NotEqual(t, -1, storeIdx)
		require.NotEqual(t, -1, confIdx)
		require.NotEqual(t, -1, accIdx)

		assert.Less(t, accIdx, confIdx)
		assert.Less(t, storeIdx, confIdx)
		require.GreaterOrEqual(t, len(names), 2)
		assert.ElementsMatch(t, []string{yamux.CName, quic.CName}, names[len(names)-2:])
	})

	t.Run("client registers nodeconfstore before nodeconf", func(t *testing.T) {
		a := new(app.App)
		BootstrapClient(a)
		names := a.ComponentNames()

		storeIdx := slices.Index(names, nodeconf.CNameStore)
		confIdx := slices.Index(names, nodeconf.CName)
		accIdx := slices.Index(names, accountservice.CName)
		require.NotEqual(t, -1, storeIdx)
		require.NotEqual(t, -1, confIdx)
		require.NotEqual(t, -1, accIdx)

		assert.Less(t, accIdx, confIdx)
		assert.Less(t, storeIdx, confIdx)
	})
}

func TestBootstrapClient_StoredEpochConfigCoordinatorChange(t *testing.T) {
	for _, tc := range []struct {
		name     string
		relative bool
	}{
		{name: "relative dot networkStorePath", relative: true},
		{name: "explicit directory networkStorePath", relative: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			storeDir := t.TempDir()
			storePath := storeDir
			if tc.relative {
				t.Chdir(storeDir)
				storePath = "."
			}

			privKey, _, err := crypto.GenerateRandomEd25519KeyPair()
			require.NoError(t, err)
			encKey, err := crypto.EncodeKeyToString(privKey)
			require.NoError(t, err)

			_, coordPub, err := crypto.GenerateRandomEd25519KeyPair()
			require.NoError(t, err)
			coordPeerID := coordPub.PeerId()

			const netID = "N4Gvo3v5wL31RrYgX3PrhAGMYvdWe5rAgtVB8cZySYWrkhb6"
			stored := nodeconf.Configuration{
				Id:        "stored-epoch-5",
				NetworkId: netID,
				Epoch:     5,
				Nodes: []nodeconf.Node{
					{
						PeerId:    coordPeerID,
						Addresses: []string{"127.0.0.1:1"},
						Types:     []nodeconf.NodeType{nodeconf.NodeTypeCoordinator},
					},
				},
				CreationTime: time.Now().UTC().Round(time.Second),
			}
			rawStored, err := yaml.Marshal(stored)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(storeDir, netID+".yml"), rawStored, 0o600))

			conf := &config.Config{
				Account: accountservice.Config{
					PeerKey:    encKey,
					SigningKey: encKey,
				},
				NetworkStorePath: storePath,
				Network: nodeconf.Configuration{
					Id:        "yaml-init",
					NetworkId: netID,
					Nodes: []nodeconf.Node{
						{
							PeerId:    coordPeerID,
							Addresses: []string{"127.0.0.1:2"},
							Types:     []nodeconf.NodeType{nodeconf.NodeTypeCoordinator},
						},
					},
					CreationTime: stored.CreationTime,
				},
			}

			ctx := context.Background()
			a := new(app.App)
			a.Register(conf)
			BootstrapClient(a)

			require.NoError(t, a.Start(ctx))
			defer func() {
				require.NoError(t, a.Close(ctx))
			}()

			nc := a.MustComponent(nodeconf.CName).(nodeconf.Service)
			addrs, ok := nc.PeerAddresses(coordPeerID)
			require.True(t, ok)
			assert.ElementsMatch(t, []string{"127.0.0.1:1", "127.0.0.1:2"}, addrs)
			assert.FileExists(t, filepath.Join(storeDir, netID+".e5.yml"))
		})
	}
}
