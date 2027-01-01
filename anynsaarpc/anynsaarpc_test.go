package anynsaarpc

import (
	"context"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/anyproto/any-sync/accountservice"
	"github.com/anyproto/any-sync/app"
	"github.com/anyproto/any-sync/net/peer"
	"github.com/anyproto/any-sync/net/rpc/rpctest"
	"github.com/anyproto/any-sync/nodeconf"
	"github.com/anyproto/any-sync/util/crypto"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
	"github.com/zeebo/assert"
	"go.mongodb.org/mongo-driver/mongo"
	"go.uber.org/mock/gomock"

	"github.com/anyproto/any-sync/nodeconf/mock_nodeconf"

	accountabstraction "github.com/anyproto/any-ns-node/account_abstraction"
	mock_accountabstraction "github.com/anyproto/any-ns-node/account_abstraction/mock"
	"github.com/anyproto/any-ns-node/cache"
	mock_cache "github.com/anyproto/any-ns-node/cache/mock"
	"github.com/anyproto/any-ns-node/config"
	contracts "github.com/anyproto/any-ns-node/contracts"
	mock_contracts "github.com/anyproto/any-ns-node/contracts/mock"
	db_service "github.com/anyproto/any-ns-node/db"
	mock_db_service "github.com/anyproto/any-ns-node/db/mock"
	"github.com/anyproto/any-ns-node/verification"
	nsp "github.com/anyproto/any-sync/nameservice/nameserviceproto"
)

var ctx = context.Background()

type fixture struct {
	a         *app.App
	ctrl      *gomock.Controller
	ts        *rpctest.TestServer
	config    *config.Config
	nodeConf  *mock_nodeconf.MockService
	contracts *mock_contracts.MockContractsService
	aa        *mock_accountabstraction.MockAccountAbstractionService
	cache     *mock_cache.MockCacheService
	db        *mock_db_service.MockDbService

	*anynsAARpc
}

func newFixture(t *testing.T, adminSignKey string) *fixture {
	fx := &fixture{
		a:      new(app.App),
		ctrl:   gomock.NewController(t),
		ts:     rpctest.NewTestServer(),
		config: new(config.Config),

		anynsAARpc: New().(*anynsAARpc),
	}

	fx.nodeConf = mock_nodeconf.NewMockService(fx.ctrl)
	fx.nodeConf.EXPECT().Name().Return(nodeconf.CName).AnyTimes()
	fx.nodeConf.EXPECT().Init(gomock.Any()).AnyTimes()
	fx.nodeConf.EXPECT().Run(gomock.Any()).AnyTimes()
	fx.nodeConf.EXPECT().Close(gomock.Any()).AnyTimes()

	// NodeTypes(nodeId string) []NodeType
	fx.nodeConf.EXPECT().NodeTypes(gomock.Any()).Return([]nodeconf.NodeType{nodeconf.NodeTypeConsensus}).AnyTimes()

	fx.contracts = mock_contracts.NewMockContractsService(fx.ctrl)
	fx.contracts.EXPECT().Name().Return(contracts.CName).AnyTimes()
	fx.contracts.EXPECT().Init(gomock.Any()).AnyTimes()
	fx.contracts.EXPECT().GetBalanceOf(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
	fx.contracts.EXPECT().CreateEthConnection().AnyTimes()
	fx.contracts.EXPECT().IsContractDeployed(gomock.Any(), gomock.Any()).AnyTimes()

	fx.cache = mock_cache.NewMockCacheService(fx.ctrl)
	fx.cache.EXPECT().Name().Return(cache.CName).AnyTimes()
	fx.cache.EXPECT().Init(gomock.Any()).AnyTimes()

	fx.db = mock_db_service.NewMockDbService(fx.ctrl)
	fx.db.EXPECT().Name().Return(db_service.CName).AnyTimes()
	fx.db.EXPECT().Init(gomock.Any()).AnyTimes()

	fx.config.Contracts = config.Contracts{
		AddrAdmin: "0x10d5B0e279E5E4c1d1Df5F57DFB7E84813920a51",
		GethUrl:   "xxx",
	}

	// no Mongo: the database and the cache are mocked (the tests that need a real cache make
	// their own, see newRealCache)

	fx.config.Account = accountservice.Config{
		SigningKey: adminSignKey,
		PeerKey:    "psqF8Rj52Ci6gsUl5ttwBVhINTP8Yowc2hea73MeFm4Ek9AxedYSB4+r7DYCclDL4WmLggj2caNapFUmsMtn5Q==",
	}

	fx.aa = mock_accountabstraction.NewMockAccountAbstractionService(fx.ctrl)
	fx.aa.EXPECT().Name().Return(accountabstraction.CName).AnyTimes()
	fx.aa.EXPECT().Init(gomock.Any()).AnyTimes()

	fx.a.Register(fx.ts).
		// this generates new random account every Init
		// Register(&accounttest.AccountTestService{}).
		Register(fx.config).
		Register(fx.contracts).
		Register(fx.aa).
		Register(fx.cache).
		Register(fx.nodeConf).
		Register(fx.db).
		Register(fx.anynsAARpc)

	require.NoError(t, fx.a.Start(ctx))
	return fx
}

func (fx *fixture) finish(t *testing.T) {
	assert.NoError(t, fx.a.Close(ctx))
	fx.ctrl.Finish()
}

func TestIsValidAnyAddress(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		len := len("A5jC4SXWYEhdFswASPoMYAqWjZb9szm5EGXvS9CMyCE9JCD4")
		assert.Equal(t, len, 48)

		valid := []string{
			"A5jC4SXWYEhdFswASPoMYAqWjZb9szm5EGXvS9CMyCE9JCD4", // Anytype address
		}

		for _, address := range valid {
			res := verification.IsValidAnyAddress(address)
			assert.Equal(t, res, true)
		}
	})

	t.Run("invalid", func(t *testing.T) {
		invalid := []string{
			"1A1zP1eP5QGefi2DMPTfTL5SLmv7DivfNa",         // Legacy Bitcoin address
			"3FZbgi29cpjq2GjdwV8eyHuJJnkLtktZc5",         // Segwit Bitcoin address
			"bc1qar0srrr7xfkvy5l643lydnw9re59gtzzwf5mdq", // Bech32 Bitcoin address
			"invalidaddress",                             // Invalid address
			"",                                           // Empty address
			"0x10d5B0e279E5E4c1d1Df5F57DFB7E84813920a51", // Ethereum address
			"bafybeiaysi4s6lnjev27ln5icwm6tueaw2vdykrtjkwiphwekaywqhcjze", // CID
		}

		for _, address := range invalid {
			res := verification.IsValidAnyAddress(address)
			assert.Equal(t, res, false)
		}
	})
}

func TestAnynsRpc_GetUserAccount(t *testing.T) {
	t.Run("return not found error if no such account", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		fx.aa.EXPECT().GetSmartWalletAddress(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx interface{}, in interface{}) (address common.Address, err error) {
			return common.Address{}, errors.New("not found")
		})

		pctx := context.Background()
		resp, err := fx.GetUserAccount(pctx, &nsp.GetUserAccountRequest{
			OwnerEthAddress: strings.ToLower("0x10d5B0e279E5E4c1d1Df5F57DFB7E84813920a51"),
		})

		require.Error(t, err, "not found")
		assert.Nil(t, resp)
	})

	t.Run("success", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		fx.aa.EXPECT().GetSmartWalletAddress(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx interface{}, in interface{}) (address common.Address, err error) {
			return common.HexToAddress("0x77d454b313e9D1Acb8cD0cFa140A27544aEC483a"), nil
		})

		fx.aa.EXPECT().GetNamesCountLeft(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx interface{}, param interface{}) (count uint64, err error) {
			return uint64(10), nil
		})

		pctx := context.Background()

		fx.db.EXPECT().GetUserOperationsCount(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, owner common.Address, ownerAnyID string) (uint64, error) {
			return 21, nil
		})

		resp, err := fx.GetUserAccount(pctx, &nsp.GetUserAccountRequest{
			OwnerEthAddress: strings.ToLower("0x10d5B0e279E5E4c1d1Df5F57DFB7E84813920a51"),
		})
		assert.NoError(t, err)

		require.NoError(t, err)
		assert.Equal(t, common.HexToAddress(resp.OwnerEthAddress), common.HexToAddress("0x10d5B0e279E5E4c1d1Df5F57DFB7E84813920a51"))
		assert.Equal(t, common.HexToAddress(resp.OwnerSmartContracWalletAddress), common.HexToAddress("0x77d454b313e9D1Acb8cD0cFa140A27544aEC483a"))
		assert.Equal(t, resp.NamesCountLeft, uint64(10))
		assert.Equal(t, resp.OperationsCountLeft, uint64(21))
	})
}

func TestAnynsRpc_AdminFundUserAccount(t *testing.T) {

	t.Run("success when asked to add 0 additional name requests", func(t *testing.T) {
		PeerID := "12D3KooWA8EXV3KjBxEU5EnsPfneLx84vMWAtTBQBeyooN82KSuS"
		realSignKey := "3MFdA66xRw9PbCWlfa620980P4QccXehFlABnyJ/tfwHbtBVHt+KWuXOfyWSF63Ngi70m+gcWtPAcW5fxCwgVg=="

		fx := newFixture(t, realSignKey)
		defer fx.finish(t)

		fx.aa.EXPECT().GetSmartWalletAddress(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx interface{}, in interface{}) (address common.Address, err error) {
			return common.HexToAddress("0x77d454b313e9D1Acb8cD0cFa140A27544aEC483a"), nil
		})

		fx.aa.EXPECT().AdminMintAccessTokens(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, scw common.Address, count *big.Int) (op string, err error) {
			// no error
			return "123", nil
		})

		// create payload
		var in nsp.AdminFundUserAccountRequestSigned

		// pack
		nrr := nsp.AdminFundUserAccountRequest{
			OwnerEthAddress: strings.ToLower("0x10d5B0e279E5E4c1d1Df5F57DFB7E84813920a51"),

			// add 0 name calls
			NamesCount: 0,
		}

		marshalled, err := nrr.MarshalVT()
		require.NoError(t, err)

		signKey, err := crypto.DecodeKeyFromString(
			realSignKey,
			crypto.UnmarshalEd25519PrivateKey,
			nil)
		require.NoError(t, err)

		in.Payload = marshalled
		in.Signature, err = signKey.Sign(in.Payload)
		require.NoError(t, err)

		pctx := peer.CtxWithPeerId(context.Background(), PeerID)
		resp, err := fx.AdminFundUserAccount(pctx, &in)

		// should return "pending" operation
		require.NoError(t, err)
		require.Equal(t, resp.OperationId, "123")
		require.Equal(t, resp.OperationState, nsp.OperationState_Pending)
	})
}

func TestAnynsRpc_GetOperation(t *testing.T) {
	t.Run("fail if Mongo returns error", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		pctx := context.Background()

		fx.db.EXPECT().GetOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, opID string) (op db_service.AAUserOperation, err error) {
			return db_service.AAUserOperation{}, errors.New("not found")
		})

		gosr := nsp.GetOperationStatusRequest{
			OperationId: "123",
		}
		_, err := fx.GetOperation(pctx, &gosr)
		require.Error(t, err)
	})

	t.Run("success even if no operation is in the DB", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		fx.aa.EXPECT().GetOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, opID string) (status *accountabstraction.OperationInfo, err error) {
			return &accountabstraction.OperationInfo{
				OperationState: nsp.OperationState_Pending,
			}, nil
		})

		pctx := context.Background()

		fx.db.EXPECT().GetOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, opID string) (op db_service.AAUserOperation, err error) {
			return db_service.AAUserOperation{}, mongo.ErrNoDocuments
		})

		gosr := nsp.GetOperationStatusRequest{
			OperationId: "123",
		}
		resp, err := fx.GetOperation(pctx, &gosr)
		require.NoError(t, err)
		require.Equal(t, resp.OperationState, nsp.OperationState_Pending)
	})

	t.Run("success", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		fx.aa.EXPECT().GetOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, opID string) (status *accountabstraction.OperationInfo, err error) {
			return &accountabstraction.OperationInfo{
				OperationState: nsp.OperationState_Pending,
			}, nil
		})

		fx.db.EXPECT().GetOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, opID string) (op db_service.AAUserOperation, err error) {
			return db_service.AAUserOperation{
				OperationID:     "123",
				OwnerEthAddress: "0x10d5B0e279E5E4c1d1Df5F57DFB7E84813920a51",
				OwnerAnyID:      "12D3KooWA8EXV3KjBxEU5EnsPfneLx84vMWAtTBQBeyooN82KSuS",
				Data:            []byte("data"),
				SignedData:      []byte("signed_data"),
				Context:         []byte("context"),
				FullName:        "hello.any",
			}, nil
		})

		pctx := context.Background()

		gosr := nsp.GetOperationStatusRequest{
			OperationId: "123",
		}
		resp, err := fx.GetOperation(pctx, &gosr)

		require.NoError(t, err)
		require.Equal(t, resp.OperationId, "123")
		// not found
		require.Equal(t, resp.OperationState, nsp.OperationState_Pending)
	})

	t.Run("opertaion completed - already in cache", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		// Completed, and the cached record is refreshed in the background (never in the poll)
		fx.cache.EXPECT().RefreshAfterOperation("hello.any").Times(1)

		fx.aa.EXPECT().GetOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, opID string) (status *accountabstraction.OperationInfo, err error) {
			return &accountabstraction.OperationInfo{
				OperationState: nsp.OperationState_Completed,
			}, nil
		})

		//fx.cache.EXPECT().UpdateInCacheAfterOperation(gomock.Any(), gomock.Any()).MinTimes(1)

		fx.cache.EXPECT().IsNameAvailable(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, nar *nsp.NameAvailableRequest) (out *nsp.NameAvailableResponse, err error) {
			// name already in cache!
			return &nsp.NameAvailableResponse{}, nil
		})

		fx.db.EXPECT().GetOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, opID string) (op db_service.AAUserOperation, err error) {
			return db_service.AAUserOperation{
				OperationID: "123",
				// should be converted to lower case
				OwnerEthAddress: "0x10d5B0e279E5E4c1d1Df5F57DFB7E84813920a51",
				OwnerAnyID:      "12D3KooWA8EXV3KjBxEU5EnsPfneLx84vMWAtTBQBeyooN82KSuS",
				Data:            []byte("data"),
				SignedData:      []byte("signed_data"),
				Context:         []byte("context"),
				FullName:        "hello.any",
			}, nil
		}).MinTimes(1)

		pctx := context.Background()

		gosr := nsp.GetOperationStatusRequest{
			OperationId: "123",
		}
		resp, err := fx.GetOperation(pctx, &gosr)

		require.NoError(t, err)
		require.Equal(t, resp.OperationId, "123")
		// not found
		require.Equal(t, resp.OperationState, nsp.OperationState_Completed)
	})

	t.Run("opertaion completed - cash miss", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		fx.aa.EXPECT().GetOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, opID string) (status *accountabstraction.OperationInfo, err error) {
			return &accountabstraction.OperationInfo{
				OperationState: nsp.OperationState_Completed,
			}, nil
		})

		fx.cache.EXPECT().UpdateInCacheAfterOperation(gomock.Any(), gomock.Any()).MinTimes(1)

		fx.cache.EXPECT().IsNameAvailable(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, nar *nsp.NameAvailableRequest) (out *nsp.NameAvailableResponse, err error) {
			// name is not in cache!
			// should call UpdateCache
			return nil, errors.New("not found")
		})

		fx.db.EXPECT().GetOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, opID string) (op db_service.AAUserOperation, err error) {
			return db_service.AAUserOperation{
				OperationID: "123",
				// should be converted to lower case
				OwnerEthAddress: "0x10d5B0e279E5E4c1d1Df5F57DFB7E84813920a51",
				OwnerAnyID:      "12D3KooWA8EXV3KjBxEU5EnsPfneLx84vMWAtTBQBeyooN82KSuS",
				Data:            []byte("data"),
				SignedData:      []byte("signed_data"),
				Context:         []byte("context"),
				FullName:        "hello.any",
			}, nil
		}).MinTimes(1)

		pctx := context.Background()

		gosr := nsp.GetOperationStatusRequest{
			OperationId: "123",
		}
		resp, err := fx.GetOperation(pctx, &gosr)

		require.NoError(t, err)
		require.Equal(t, resp.OperationId, "123")
		// not found
		require.Equal(t, resp.OperationState, nsp.OperationState_Completed)
	})

	t.Run("should not return Completed if name is not registered yet", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		// the background tries again
		fx.cache.EXPECT().RefreshAfterOperation("hello.any").Times(1)

		// do not sleep for real in tests
		old := updateCacheRetryDelay
		updateCacheRetryDelay = time.Millisecond
		defer func() { updateCacheRetryDelay = old }()

		fx.aa.EXPECT().GetOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, opID string) (status *accountabstraction.OperationInfo, err error) {
			return &accountabstraction.OperationInfo{
				OperationState: nsp.OperationState_Completed,
			}, nil
		})

		fx.cache.EXPECT().IsNameAvailable(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, nar *nsp.NameAvailableRequest) (out *nsp.NameAvailableResponse, err error) {
			// name is not in cache
			return &nsp.NameAvailableResponse{Available: true}, nil
		})

		// the registry never catches up -> nothing is ever written to the cache
		fx.cache.EXPECT().UpdateInCacheAfterOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, _ *nsp.NameAvailableRequest) (err error) {
			return cache.ErrNameNotRegistered
		}).Times(updateCacheRetryCount)

		fx.db.EXPECT().GetOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, opID string) (op db_service.AAUserOperation, err error) {
			return db_service.AAUserOperation{
				OperationID: "123",
				FullName:    "hello.any",
			}, nil
		}).MinTimes(1)

		pctx := context.Background()

		gosr := nsp.GetOperationStatusRequest{
			OperationId: "123",
		}
		resp, err := fx.GetOperation(pctx, &gosr)

		// the payment node should keep polling instead of latching a terminal state
		require.NoError(t, err)
		require.Equal(t, resp.OperationId, "123")
		require.Equal(t, resp.OperationState, nsp.OperationState_PendingOrNotFound)
	})

	t.Run("operation completed - registry catches up on retry", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		// do not sleep for real in tests
		old := updateCacheRetryDelay
		updateCacheRetryDelay = time.Millisecond
		defer func() { updateCacheRetryDelay = old }()

		fx.aa.EXPECT().GetOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, opID string) (status *accountabstraction.OperationInfo, err error) {
			return &accountabstraction.OperationInfo{
				OperationState: nsp.OperationState_Completed,
			}, nil
		})

		fx.cache.EXPECT().IsNameAvailable(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, nar *nsp.NameAvailableRequest) (out *nsp.NameAvailableResponse, err error) {
			// name is not in cache
			return &nsp.NameAvailableResponse{Available: true}, nil
		})

		// the registry provider is lagging behind, but catches up on the second try
		var tries int
		fx.cache.EXPECT().UpdateInCacheAfterOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, nar *nsp.NameAvailableRequest) (err error) {
			require.Equal(t, "hello.any", nar.FullName)

			tries++
			if tries == 1 {
				return cache.ErrNameNotRegistered
			}
			return nil
		}).Times(2)

		fx.db.EXPECT().GetOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, opID string) (op db_service.AAUserOperation, err error) {
			return db_service.AAUserOperation{
				OperationID: "123",
				FullName:    "hello.any",
			}, nil
		}).MinTimes(1)

		pctx := context.Background()

		gosr := nsp.GetOperationStatusRequest{
			OperationId: "123",
		}
		resp, err := fx.GetOperation(pctx, &gosr)

		require.NoError(t, err)
		require.Equal(t, resp.OperationId, "123")
		require.Equal(t, resp.OperationState, nsp.OperationState_Completed)
	})

	t.Run("should stop retrying if context is closed", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		// the background tries again
		fx.cache.EXPECT().RefreshAfterOperation("hello.any").Times(1)

		fx.aa.EXPECT().GetOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, opID string) (status *accountabstraction.OperationInfo, err error) {
			return &accountabstraction.OperationInfo{
				OperationState: nsp.OperationState_Completed,
			}, nil
		})

		fx.cache.EXPECT().IsNameAvailable(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, nar *nsp.NameAvailableRequest) (out *nsp.NameAvailableResponse, err error) {
			return &nsp.NameAvailableResponse{Available: true}, nil
		})

		// the context is already closed -> no second attempt
		fx.cache.EXPECT().UpdateInCacheAfterOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, _ *nsp.NameAvailableRequest) (err error) {
			return cache.ErrNameNotRegistered
		}).Times(1)

		fx.db.EXPECT().GetOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, opID string) (op db_service.AAUserOperation, err error) {
			return db_service.AAUserOperation{
				OperationID: "123",
				FullName:    "hello.any",
			}, nil
		}).MinTimes(1)

		pctx, cancel := context.WithCancel(context.Background())
		cancel()

		gosr := nsp.GetOperationStatusRequest{
			OperationId: "123",
		}
		_, err := fx.GetOperation(pctx, &gosr)

		require.Error(t, err)
	})

	t.Run("should return error if update in cache failed", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		// the background tries again (and marks the record)
		fx.cache.EXPECT().RefreshAfterOperation("hello.any").Times(1)

		fx.aa.EXPECT().GetOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, opID string) (status *accountabstraction.OperationInfo, err error) {
			return &accountabstraction.OperationInfo{
				OperationState: nsp.OperationState_Completed,
			}, nil
		})

		// a real failure, not ErrNameNotRegistered -> still an error for the caller
		fx.cache.EXPECT().UpdateInCacheAfterOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, _ *nsp.NameAvailableRequest) (err error) {
			return errors.New("failed to update in cache")
		})

		fx.cache.EXPECT().IsNameAvailable(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, nar *nsp.NameAvailableRequest) (out *nsp.NameAvailableResponse, err error) {
			// name is not in cache!
			// should call UpdateCache
			return nil, errors.New("not found")
		})

		fx.db.EXPECT().GetOperation(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, opID string) (op db_service.AAUserOperation, err error) {
			return db_service.AAUserOperation{
				OperationID: "123",
				// should be converted to lower case
				OwnerEthAddress: "0x10d5B0e279E5E4c1d1Df5F57DFB7E84813920a51",
				OwnerAnyID:      "12D3KooWA8EXV3KjBxEU5EnsPfneLx84vMWAtTBQBeyooN82KSuS",
				Data:            []byte("data"),
				SignedData:      []byte("signed_data"),
				Context:         []byte("context"),
				FullName:        "hello.any",
			}, nil
		}).MinTimes(1)

		pctx := context.Background()

		gosr := nsp.GetOperationStatusRequest{
			OperationId: "123",
		}
		_, err := fx.GetOperation(pctx, &gosr)

		require.Error(t, err)
	})
}

func TestAnynsRpc_GetDataNameRegister(t *testing.T) {
	t.Run("fail if name is invalid", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		var req nsp.NameRegisterRequest = nsp.NameRegisterRequest{
			FullName:        "hello",
			OwnerEthAddress: "0xe595e2BA3f0cE990d8037e07250c5C78ce40f8fF",
			OwnerAnyAddress: "A5k2d9sFZw84yisTxRnz2bPRd1YPfVfhxqymZ6yESprFTG65",
			//SpaceId:         "bafybeibs62gqtignuckfqlcr7lhhihgzh2vorxtmc5afm6uxh4zdcmuwuu",
		}

		pctx := context.Background()
		_, err := fx.GetDataNameRegister(pctx, &req)
		assert.Error(t, err)
	})

	t.Run("fail if eth address is invalid", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		var req nsp.NameRegisterRequest = nsp.NameRegisterRequest{
			FullName:        "hello.any",
			OwnerEthAddress: "2BA3f0cE990d8037e07250c5C78ce40f8fF",
			OwnerAnyAddress: "A5k2d9sFZw84yisTxRnz2bPRd1YPfVfhxqymZ6yESprFTG65",
			//SpaceId:         "bafybeibs62gqtignuckfqlcr7lhhihgzh2vorxtmc5afm6uxh4zdcmuwuu",
		}

		pctx := context.Background()
		_, err := fx.GetDataNameRegister(pctx, &req)
		assert.Error(t, err)
	})

	t.Run("fail if Any address is invalid", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		var req nsp.NameRegisterRequest = nsp.NameRegisterRequest{
			FullName:        "hello.any",
			OwnerEthAddress: "2BA3f0cE990d8037e07250c5C78ce40f8fF",
			OwnerAnyAddress: "oWPANzVZgHqAL57CchRH4q8NGjoWDpUShVovBE3bhhXczy",
			//SpaceId:         "bafybeibs62gqtignuckfqlcr7lhhihgzh2vorxtmc5afm6uxh4zdcmuwuu",
		}

		pctx := context.Background()
		_, err := fx.GetDataNameRegister(pctx, &req)
		assert.Error(t, err)
	})

	t.Run("success", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		var req nsp.NameRegisterRequest = nsp.NameRegisterRequest{
			FullName:        "hello.any",
			OwnerEthAddress: "0xe595e2BA3f0cE990d8037e07250c5C78ce40f8fF",
			OwnerAnyAddress: "A5k2d9sFZw84yisTxRnz2bPRd1YPfVfhxqymZ6yESprFTG65",
			//SpaceId:         "bafybeibs62gqtignuckfqlcr7lhhihgzh2vorxtmc5afm6uxh4zdcmuwuu",
		}

		fx.cache.EXPECT().IsNameAvailable(gomock.Any(), &nsp.NameAvailableRequest{FullName: "hello.any"}).Return(&nsp.NameAvailableResponse{Available: true}, nil)
		fx.aa.EXPECT().GetDataNameRegister(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx interface{}, in interface{}) (dataOut []byte, contextData []byte, err error) {
			return []byte("data"), []byte("context"), nil
		})

		pctx := context.Background()
		_, err := fx.GetDataNameRegister(pctx, &req)
		assert.NoError(t, err)
	})

	t.Run("a name reserved for another identity (or cached without an owner) is not offered for signing", func(t *testing.T) {
		for _, owner := range []string{"A-other", ""} {
			fx := newFixture(t, "")

			req := nsp.NameRegisterRequest{
				FullName:        "Hello.any",
				OwnerEthAddress: "0xe595e2BA3f0cE990d8037e07250c5C78ce40f8fF",
				OwnerAnyAddress: "A5k2d9sFZw84yisTxRnz2bPRd1YPfVfhxqymZ6yESprFTG65",
			}
			fx.cache.EXPECT().IsNameAvailable(gomock.Any(), &nsp.NameAvailableRequest{FullName: "hello.any"}).Return(&nsp.NameAvailableResponse{OwnerAnyAddress: owner}, nil)
			// (no aa expectations: no calldata is built)
			_, err := fx.GetDataNameRegister(context.Background(), &req)
			require.ErrorIs(t, err, cache.ErrNameReserved)
			fx.finish(t)
		}
	})

	t.Run("the same identity (a re-registration after a lapse) is", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)
		req := nsp.NameRegisterRequest{
			FullName:        "hello.any",
			OwnerEthAddress: "0xe595e2BA3f0cE990d8037e07250c5C78ce40f8fF",
			OwnerAnyAddress: "A5k2d9sFZw84yisTxRnz2bPRd1YPfVfhxqymZ6yESprFTG65",
		}
		fx.cache.EXPECT().IsNameAvailable(gomock.Any(), gomock.Any()).Return(&nsp.NameAvailableResponse{OwnerAnyAddress: req.OwnerAnyAddress}, nil)
		fx.aa.EXPECT().GetDataNameRegister(gomock.Any(), gomock.Any()).Return([]byte("data"), []byte("context"), nil)
		_, err := fx.GetDataNameRegister(context.Background(), &req)
		require.NoError(t, err)
	})

	t.Run("the cache can not be read: rejected", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)
		req := nsp.NameRegisterRequest{
			FullName:        "hello.any",
			OwnerEthAddress: "0xe595e2BA3f0cE990d8037e07250c5C78ce40f8fF",
			OwnerAnyAddress: "A5k2d9sFZw84yisTxRnz2bPRd1YPfVfhxqymZ6yESprFTG65",
		}
		fx.cache.EXPECT().IsNameAvailable(gomock.Any(), gomock.Any()).Return(nil, errors.New("mongo is down"))
		_, err := fx.GetDataNameRegister(context.Background(), &req)
		require.Error(t, err)
	})
}

func TestAnynsRpc_GetDataNameRegisterForSpace(t *testing.T) {
	t.Run("fail if name is invalid", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		var req nsp.NameRegisterForSpaceRequest = nsp.NameRegisterForSpaceRequest{
			FullName:        "hello",
			OwnerEthAddress: "0xe595e2BA3f0cE990d8037e07250c5C78ce40f8fF",
			OwnerAnyAddress: "A5k2d9sFZw84yisTxRnz2bPRd1YPfVfhxqymZ6yESprFTG65",
			SpaceId:         "bafybeibs62gqtignuckfqlcr7lhhihgzh2vorxtmc5afm6uxh4zdcmuwuu",
		}

		pctx := context.Background()
		_, err := fx.GetDataNameRegisterForSpace(pctx, &req)
		assert.Error(t, err)
	})

	t.Run("fail if eth address is invalid", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		var req nsp.NameRegisterForSpaceRequest = nsp.NameRegisterForSpaceRequest{
			FullName:        "hello.any",
			OwnerEthAddress: "2BA3f0cE990d8037e07250c5C78ce40f8fF",
			OwnerAnyAddress: "A5k2d9sFZw84yisTxRnz2bPRd1YPfVfhxqymZ6yESprFTG65",
			SpaceId:         "bafybeibs62gqtignuckfqlcr7lhhihgzh2vorxtmc5afm6uxh4zdcmuwuu",
		}

		pctx := context.Background()
		_, err := fx.GetDataNameRegisterForSpace(pctx, &req)
		assert.Error(t, err)
	})

	t.Run("fail if Any address is invalid", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		var req nsp.NameRegisterForSpaceRequest = nsp.NameRegisterForSpaceRequest{
			FullName:        "hello.any",
			OwnerEthAddress: "2BA3f0cE990d8037e07250c5C78ce40f8fF",
			OwnerAnyAddress: "oWPANzVZgHqAL57CchRH4q8NGjoWDpUShVovBE3bhhXczy",
			SpaceId:         "bafybeibs62gqtignuckfqlcr7lhhihgzh2vorxtmc5afm6uxh4zdcmuwuu",
		}

		pctx := context.Background()
		_, err := fx.GetDataNameRegisterForSpace(pctx, &req)
		assert.Error(t, err)
	})

	t.Run("success", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		var req nsp.NameRegisterForSpaceRequest = nsp.NameRegisterForSpaceRequest{
			FullName:        "hello.any",
			OwnerEthAddress: "0xe595e2BA3f0cE990d8037e07250c5C78ce40f8fF",
			OwnerAnyAddress: "A5k2d9sFZw84yisTxRnz2bPRd1YPfVfhxqymZ6yESprFTG65",
			SpaceId:         "bafybeibs62gqtignuckfqlcr7lhhihgzh2vorxtmc5afm6uxh4zdcmuwuu",
		}

		fx.cache.EXPECT().IsNameAvailable(gomock.Any(), &nsp.NameAvailableRequest{FullName: "hello.any"}).Return(&nsp.NameAvailableResponse{Available: true}, nil)
		fx.aa.EXPECT().GetDataNameRegisterForSpace(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx interface{}, in interface{}) (dataOut []byte, contextData []byte, err error) {
			return []byte("data"), []byte("context"), nil
		})

		pctx := context.Background()
		_, err := fx.GetDataNameRegisterForSpace(pctx, &req)
		assert.NoError(t, err)
	})

	t.Run("a name reserved for another identity is not offered for signing", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)
		req := nsp.NameRegisterForSpaceRequest{
			FullName:        "hello.any",
			OwnerEthAddress: "0xe595e2BA3f0cE990d8037e07250c5C78ce40f8fF",
			OwnerAnyAddress: "A5k2d9sFZw84yisTxRnz2bPRd1YPfVfhxqymZ6yESprFTG65",
			SpaceId:         "bafybeibs62gqtignuckfqlcr7lhhihgzh2vorxtmc5afm6uxh4zdcmuwuu",
		}
		fx.cache.EXPECT().IsNameAvailable(gomock.Any(), gomock.Any()).Return(&nsp.NameAvailableResponse{OwnerAnyAddress: "A-other"}, nil)
		_, err := fx.GetDataNameRegisterForSpace(context.Background(), &req)
		require.ErrorIs(t, err, cache.ErrNameReserved)
	})
}

func TestAnynsRpc_VerifyAnyIdentity(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		fx := newFixture(t, "")
		defer fx.finish(t)

		// 1 - enable user
		AnytypeID := "A5pn5zo7MDspEvR1qHtZdnP8KG4nLmVaj9emFW2r7Kaho1Ny"
		SignKey := "yUxvxE5ugUTXOfX6wsYBO0ROw4Na/p9InOsgcuuuiJYIMxqQloJhelUH6Kyold890pHIHtw4mEfbeKgBVnzkfg=="

		// OwnerAnyID
		decodedSignKey, err := crypto.DecodeKeyFromString(
			SignKey,
			crypto.UnmarshalEd25519PrivateKey,
			nil)
		assert.NoError(t, err)

		marshalled, err := hex.DecodeString("123445ffff")
		assert.NoError(t, err)

		signature, err := decodedSignKey.Sign(marshalled)
		assert.NoError(t, err)

		// Identity here is in the marshalled format
		x := decodedSignKey.GetPublic()
		identityMarshalled, err := decodedSignKey.GetPublic().Marshall()
		assert.NoError(t, err)

		// convert AnytypeID to marashalled PubKey
		pid, err := crypto.DecodeAccountAddress(AnytypeID)
		assert.NoError(t, err)

		// compare 2 PubKeys (should be same)
		assert.Equal(t, x, pid)

		identityMarshalled2, err := pid.Marshall()
		assert.NoError(t, err)

		// compare identityMarshalled with identity
		assert.Equal(t, identityMarshalled, identityMarshalled2)

		err = verification.VerifyAnyIdentity(AnytypeID, marshalled, signature)
		assert.NoError(t, err)
	})
}

func TestAnynsRpc_CreateUserOperation(t *testing.T) {
	signingKey, identity, err := crypto.GenerateRandomEd25519KeyPair()
	require.NoError(t, err)
	otherSigningKey, otherIdentity, err := crypto.GenerateRandomEd25519KeyPair()
	require.NoError(t, err)
	identityBytes, err := identity.Marshall()
	require.NoError(t, err)
	pctx := peer.CtxWithIdentity(context.Background(), identityBytes)

	owner := common.HexToAddress("0x00000000000000000000000000000000000000a1")
	operationContext := []byte("operation context")
	operationSignature := []byte("operation signature")
	tests := []struct {
		name        string
		ownerAnyID  string
		ownerEth    string
		signingKey  crypto.PrivKey
		ownerError  error
		quotaError  error
		submitError error
		wantError   string
	}{
		{
			name: "invalid Anytype signature", ownerAnyID: identity.Account(),
			ownerEth: owner.Hex(), signingKey: otherSigningKey, wantError: "wrong Anytype signature",
		},
		{
			name: "different Anytype owner", ownerAnyID: otherIdentity.Account(),
			ownerEth: owner.Hex(), signingKey: signingKey, wantError: "operation owner does not match authenticated Anytype identity",
		},
		{
			name: "empty Anytype owner", ownerEth: owner.Hex(), signingKey: signingKey,
			wantError: "operation owner does not match authenticated Anytype identity",
		},
		{
			name: "oversized Ethereum address", ownerAnyID: identity.Account(),
			ownerEth: "0xaa" + hex.EncodeToString(owner.Bytes()), signingKey: signingKey, wantError: "invalid owner ETH address",
		},
		{
			name: "different Ethereum owner", ownerAnyID: identity.Account(),
			ownerEth: owner.Hex(), signingKey: signingKey,
			ownerError: errors.New("invalid Ethereum authorization"), wantError: "invalid user operation owner",
		},
		{
			name: "different whitelist owner", ownerAnyID: identity.Account(),
			ownerEth: owner.Hex(), signingKey: signingKey,
			quotaError: errors.New("AnyID does not match"), wantError: "failed to get operations count",
		},
		{
			name: "failed submission", ownerAnyID: identity.Account(),
			ownerEth: owner.Hex(), signingKey: signingKey,
			submitError: errors.New("bundler rejected operation"), wantError: "failed to send user operation",
		},
		{
			name: "authenticated account address", ownerAnyID: identity.Account(),
			ownerEth: strings.ToLower(owner.Hex()), signingKey: signingKey,
		},
		{
			name: "authenticated legacy peer ID", ownerAnyID: identity.PeerId(),
			ownerEth: owner.Hex(), signingKey: signingKey,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fx := newFixture(t, "")
			defer fx.finish(t)

			request := nsp.CreateUserOperationRequest{
				OwnerAnyID: tt.ownerAnyID, OwnerEthAddress: tt.ownerEth,
				Context: operationContext, SignedData: operationSignature,
			}
			payload, err := request.MarshalVT()
			require.NoError(t, err)
			signature, err := tt.signingKey.Sign(payload)
			require.NoError(t, err)

			var calls []any
			switch tt.wantError {
			case "wrong Anytype signature", "operation owner does not match authenticated Anytype identity", "invalid owner ETH address":
				// No wallet verification, quota reads, or operation submission is allowed.
			default:
				calls = append(calls, fx.aa.EXPECT().VerifyUserOperationOwner(pctx, owner, operationContext, operationSignature).Return(tt.ownerError))
				if tt.ownerError == nil {
					calls = append(calls, fx.db.EXPECT().GetUserOperationsCount(pctx, owner, tt.ownerAnyID).Return(uint64(1), tt.quotaError))
				}
				if tt.ownerError == nil && tt.quotaError == nil {
					calls = append(calls, fx.aa.EXPECT().SendUserOperation(pctx, operationContext, operationSignature).Return("123", tt.submitError))
				}
				if tt.wantError == "" {
					calls = append(calls,
						fx.db.EXPECT().DecreaseUserOperationsCount(pctx, owner).Return(nil),
						fx.db.EXPECT().SaveOperation(pctx, "123", request).Return(nil),
					)
				}
			}
			gomock.InOrder(calls...)

			_, err = fx.CreateUserOperation(pctx, &nsp.CreateUserOperationRequestSigned{Payload: payload, Signature: signature})
			if tt.wantError == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tt.wantError)
			}
		})
	}
}
