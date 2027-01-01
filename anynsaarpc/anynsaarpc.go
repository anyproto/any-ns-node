package anynsaarpc

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"time"

	"github.com/anyproto/any-ns-node/cache"
	"github.com/anyproto/any-ns-node/config"
	dbservice "github.com/anyproto/any-ns-node/db"
	"github.com/anyproto/any-ns-node/verification"
	"github.com/anyproto/any-sync/accountservice"
	"github.com/anyproto/any-sync/app"
	"github.com/anyproto/any-sync/app/logger"
	"github.com/anyproto/any-sync/net/peer"
	"github.com/anyproto/any-sync/net/rpc/server"
	"github.com/anyproto/any-sync/nodeconf"
	"github.com/ethereum/go-ethereum/common"
	"go.mongodb.org/mongo-driver/mongo"
	"go.uber.org/zap"

	accountabstraction "github.com/anyproto/any-ns-node/account_abstraction"
	contracts "github.com/anyproto/any-ns-node/contracts"
	nsp "github.com/anyproto/any-sync/nameservice/nameserviceproto"
)

const CName = "any-ns.aa-rpc"

// the ENS registry is read through another RPC provider than the one that returns
// the user operation receipt, so it can lag behind for a short time after the name
// was really registered on-chain. retry the cache update before giving up on this poll.
//
// deliberately NOT a config knob: an absent yaml key would leave the count at 0, the
// loop would never run and every registration would report "not registered"
const updateCacheRetryCount = 3

// var and not const only so that tests can shrink it
var updateCacheRetryDelay = 1 * time.Second

var log = logger.NewNamed(CName)

func New() app.Component {
	return &anynsAARpc{}
}

type anynsAARpc struct {
	conf          *config.Config
	confContracts config.Contracts
	confAccount   accountservice.Config
	db            dbservice.DbService
	nodeConf      nodeconf.Service

	contracts contracts.ContractsService
	aa        accountabstraction.AccountAbstractionService
	cache     cache.CacheService
}

func (arpc *anynsAARpc) Init(a *app.App) (err error) {
	arpc.conf = a.MustComponent(config.CName).(*config.Config)
	arpc.confContracts = a.MustComponent(config.CName).(*config.Config).GetContracts()
	arpc.db = a.MustComponent(dbservice.CName).(dbservice.DbService)
	arpc.nodeConf = a.MustComponent(nodeconf.CName).(nodeconf.Service)
	arpc.contracts = a.MustComponent(contracts.CName).(contracts.ContractsService)
	arpc.confAccount = a.MustComponent(config.CName).(*config.Config).GetAccount()

	arpc.aa = a.MustComponent(accountabstraction.CName).(accountabstraction.AccountAbstractionService)
	arpc.cache = a.MustComponent(cache.CName).(cache.CacheService)

	return nsp.DRPCRegisterAnynsAccountAbstraction(a.MustComponent(server.CName).(server.DRPCServer), arpc)
}

// TODO: check if it is even called, this is not a app.ComponentRunnable instance
// so maybe it won't be called
func (arpc *anynsAARpc) Close(ctx context.Context) (err error) {
	return nil
}

func (arpc *anynsAARpc) Name() (name string) {
	return CName
}

func (arpc *anynsAARpc) GetUserAccount(ctx context.Context, in *nsp.GetUserAccountRequest) (*nsp.UserAccount, error) {
	var res nsp.UserAccount
	res.OwnerEthAddress = in.OwnerEthAddress

	// 1 - get SCW address
	// even if SCW is not deployed yet -> it should be returned
	scwa, err := arpc.aa.GetSmartWalletAddress(ctx, common.HexToAddress(in.OwnerEthAddress))
	if err != nil {
		log.Error("failed to get smart wallet address", zap.Error(err))
		return nil, errors.New("failed to get smart wallet address")
	}

	res.OwnerSmartContracWalletAddress = scwa.Hex()

	// 2 - check if SCW is deployed
	res.OwnerSmartContracWalletDeployed, err = arpc.contracts.IsContractDeployed(ctx, scwa)
	if err != nil {
		log.Error("failed to check if contract is deployed", zap.Error(err))
		return nil, errors.New("failed to get smart wallet")
	}

	// 3 - the rest
	res.NamesCountLeft, err = arpc.aa.GetNamesCountLeft(ctx, scwa)
	if err != nil {
		log.Error("failed to get names count left", zap.Error(err))
		return nil, errors.New("failed to get names count left")
	}

	res.OperationsCountLeft, err = arpc.db.GetUserOperationsCount(
		ctx,
		common.HexToAddress(in.OwnerEthAddress),
		// becuase AnyID is empty -> it will not check it
		"",
	)

	if err != nil {
		log.Error("failed to get operations count left", zap.Error(err))
		return nil, errors.New("failed to get operations count left")
	}

	// return
	return &res, nil
}

func (arpc *anynsAARpc) GetOperation(ctx context.Context, in *nsp.GetOperationStatusRequest) (*nsp.OperationResponse, error) {
	var out nsp.OperationResponse

	// 0 - get operation from Mongo first (we will need it later to update cache)
	// some operation has not been saved to Mongo (like AdminFundUserAccount)
	op, err := arpc.db.GetOperation(ctx, in.OperationId)
	operationFound := (err != mongo.ErrNoDocuments)

	// trigger error only in case Mongo returns something bad (not found is ok)
	if err != nil && operationFound {
		log.Error("failed to get operation from Mongo", zap.Error(err))
		return nil, errors.New("failed to get cache")
	}

	// 1 - get operation status from the AA service
	status, err := arpc.aa.GetOperation(ctx, in.OperationId)
	if err != nil {
		log.Error("failed to get operation info", zap.Error(err))
		return nil, errors.New("failed to get operation from cache")
	}

	out.OperationId = fmt.Sprint(in.OperationId)
	out.OperationState = status.OperationState

	// some operations (like AdminFundUserAccount) legitimately have no row in Mongo.
	// but if a name registration has none (restored backup, wiped collection), then we
	// report Completed without ever touching the cache - and there is no FullName here
	// to tell a registration from a funding operation
	if !operationFound && status.OperationState == nsp.OperationState_Completed {
		log.Warn("operation is completed, but it is not in Mongo: cache was not updated",
			zap.String("OperationId", in.OperationId))
	}

	// 2 - update cache (only once operation is completed)
	if operationFound && status.OperationState == nsp.OperationState_Completed {
		// the cache key and every contract read use the canonical spelling (the registration
		// normalizes the name, the operation keeps it as the client sent it)
		if name, err := contracts.NormalizeAnyName(op.FullName, arpc.conf.Ensip15Validation); err == nil {
			op.FullName = name
		} else {
			log.Warn("can not normalize the name of the operation", zap.String("FullName", op.FullName), zap.Error(err))
		}

		// 2.1 - is info already is in the cache?
		cacheRes, err := arpc.cache.IsNameAvailable(ctx, &nsp.NameAvailableRequest{
			FullName: op.FullName,
		})
		if err == nil && !cacheRes.Available {
			log.Info("name is already in cache", zap.String("FullName", op.FullName))
			// Completed, as before. but the cached record can be older than the operation (a
			// renewal moves nameExpires, a registration of a lapsed name changes the owner):
			// the background stores its re-reads on it and refreshes it. never here: this poll
			// waits neither for the contracts nor for a write
			arpc.cache.RefreshAfterOperation(op.FullName)
			return &out, nil
		}

		// 2.2 - if not -> read from smart contracts (at the latest block; the same write
		// schedules the re-reads)
		log.Info("operation completed, updating cache", zap.String("FullName", op.FullName))
		err = arpc.updateInCacheWithRetry(ctx, op.FullName)

		// the registry confirmed the name, only its owner could not be read: the cache has it as
		// taken (marked for a refresh), so the next poll would find it there and report Completed
		if errors.Is(err, cache.ErrNameDataIncomplete) {
			log.Warn("operation is completed, cached the name without its owner",
				zap.String("FullName", op.FullName), zap.Error(err))
			return &out, nil
		}

		if err != nil {
			// the background tries again (and schedules the re-reads) whatever this poll reports
			arpc.cache.RefreshAfterOperation(op.FullName)

			// the operation is mined, but the name is still not visible in the registry,
			// so nothing was written to the cache.
			// never report Completed here: it is a terminal state for the payment node,
			// nobody would ever retry and the name would stay unusable forever
			if errors.Is(err, cache.ErrNameNotRegistered) {
				log.Warn("operation is completed, but name is not in the registry yet",
					zap.String("FullName", op.FullName))

				out.OperationState = nsp.OperationState_PendingOrNotFound
				return &out, nil
			}

			log.Error("failed to update cache", zap.Error(err))
			return nil, errors.New("failed to update in cache")
		}
	}

	return &out, nil
}

// the registry provider can lag behind for a short time right after the operation was
// mined, so do not give up on the very first "not registered" answer.
//
// this is a latency optimization only. the payment node keeps polling us for as long as
// the operation is not Completed, so a lag longer than the retry window is still handled
// correctly - just one poll interval later
func (arpc *anynsAARpc) updateInCacheWithRetry(ctx context.Context, fullName string) (err error) {
	for i := 0; i < updateCacheRetryCount; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				log.Warn("context is closed while waiting for the registry", zap.String("FullName", fullName))
				return ctx.Err()
			case <-time.After(updateCacheRetryDelay):
			}
		}

		log.Info("updating cache", zap.String("FullName", fullName), zap.Int("try", i))
		err = arpc.cache.UpdateInCacheAfterOperation(ctx, &nsp.NameAvailableRequest{
			FullName: fullName,
		})

		if !errors.Is(err, cache.ErrNameNotRegistered) {
			return err
		}
	}

	return err
}

func (arpc *anynsAARpc) isAdmin(peerId string) bool {
	// 1 - check if peer is a payment node!
	if slices.Contains(arpc.nodeConf.NodeTypes(peerId), nodeconf.NodeTypePaymentProcessingNode) {
		return true
	}

	// 2 - admin
	err := verification.VerifyAdminIdentity(arpc.confAccount.PeerKey, peerId)
	return (err == nil)
}

// WARNING: There is no way here to check that EthAddress of user matches AnyID
// we trust user! If he passed wrong AnyID - it is his problem
// and then Admin just passes those values to current method
func (arpc *anynsAARpc) AdminFundUserAccount(ctx context.Context, in *nsp.AdminFundUserAccountRequestSigned) (*nsp.OperationResponse, error) {
	peerId, err := peer.CtxPeerId(ctx)
	if err != nil {
		return nil, err
	}

	// 1 - unmarshal the signed request
	var afuar nsp.AdminFundUserAccountRequest
	err = afuar.UnmarshalVT(in.Payload)
	if err != nil {
		log.Error("can not unmarshal AdminFundUserAccount", zap.Error(err))
		return nil, errors.New("can not unmarshal AdminFundUserAccount")
	}

	// 2 - check signature
	isAllow := arpc.isAdmin(peerId)
	if !isAllow {
		log.Error("not an Admin!!!", zap.Error(err))
		return nil, errors.New("not an Admin!!!")
	}

	// 3 - determine SCW of user wallet
	scwa, err := arpc.aa.GetSmartWalletAddress(ctx, common.HexToAddress(afuar.OwnerEthAddress))
	if err != nil {
		log.Error("failed to get smart wallet address", zap.Error(err))
		return nil, errors.New("failed to get smart wallet address")
	}

	// 4 - mint tokens to that SCW
	opID, err := arpc.aa.AdminMintAccessTokens(ctx, scwa, big.NewInt(int64(afuar.NamesCount)))
	if err != nil {
		log.Error("failed to mint tokens", zap.Error(err))
		return nil, errors.New("failed to mint access tokens")
	}

	/*
		// 5 - save operation to mongo
		err = arpc.db.SaveOperation(ctx, opID, cuor)
		if err != nil {
			log.Error("failed to save operation to Mongo", zap.Error(err))
			return nil, err
		}
	*/

	// 6 - return
	var out nsp.OperationResponse
	out.OperationId = fmt.Sprint(opID)
	out.OperationState = nsp.OperationState_Pending
	return &out, err
}

func (arpc *anynsAARpc) AdminFundGasOperations(ctx context.Context, in *nsp.AdminFundGasOperationsRequestSigned) (*nsp.OperationResponse, error) {
	peerId, err := peer.CtxPeerId(ctx)
	if err != nil {
		return nil, err
	}

	// 1 - unmarshal the signed request
	var afgor nsp.AdminFundGasOperationsRequest
	err = afgor.UnmarshalVT(in.Payload)
	if err != nil {
		log.Error("can not unmarshal AdminFundGasOperationsRequest", zap.Error(err))
		return nil, errors.New("can not unmarshal AdminFundGasOperationsRequest")
	}

	// 2 - check signature
	isAllow := arpc.isAdmin(peerId)
	if !isAllow {
		log.Error("not an Admin!!!", zap.Error(err))
		return nil, errors.New("not an Admin!!!")
	}

	// validate all params
	// TODO: check format
	if afgor.OwnerEthAddress == "" {
		log.Error("wrong OwnerEthAddress", zap.String("OwnerEthAddress", afgor.OwnerEthAddress))
		return nil, errors.New("wrong OwnerEthAddress")
	}
	if afgor.OwnerAnyID == "" {
		log.Error("wrong OwnerAnyID", zap.String("OwnerAnyID", afgor.OwnerAnyID))
		return nil, errors.New("wrong OwnerAnyID")
	}
	if afgor.OperationsCount == 0 {
		log.Error("wrong OperationsCount", zap.Uint64("OperationsCount", afgor.OperationsCount))
		return nil, errors.New("wrong OperationsCount")
	}

	var out nsp.OperationResponse
	err = arpc.db.AddUserToTheWhitelist(ctx, common.HexToAddress(afgor.OwnerEthAddress), afgor.OwnerAnyID, afgor.OperationsCount)
	if err != nil {
		log.Error("failed to add user to the whitelist", zap.Error(err))
		return nil, errors.New("failed to add user to the whitelist")
	}

	return &out, err
}

func (arpc *anynsAARpc) GetDataNameRegister(ctx context.Context, in *nsp.NameRegisterRequest) (*nsp.GetDataNameRegisterResponse, error) {
	// 1 - check params
	useEnsip15 := arpc.conf.Ensip15Validation

	err := verification.CheckRegisterParams(in, useEnsip15)
	if err != nil {
		log.Error("invalid parameters", zap.Error(err))
		return nil, errors.New("invalid parameters")
	}
	// a name reserved for another identity is never offered for signing (see CheckReservation)
	if err = cache.CheckReservation(ctx, arpc.cache, in.FullName, in.OwnerAnyAddress, useEnsip15); err != nil {
		return nil, err
	}

	// 2 - get data to sign
	dataOut, contextData, err := arpc.aa.GetDataNameRegister(ctx, in)
	if err != nil {
		log.Error("failed to mint tokens", zap.Error(err))
		return nil, errors.New("failed to mint tokens")
	}

	var out nsp.GetDataNameRegisterResponse
	// user should sign it
	out.Data = dataOut
	// user should pass it back to us
	out.Context = contextData

	return &out, nil
}

func (arpc *anynsAARpc) GetDataNameRegisterForSpace(ctx context.Context, in *nsp.NameRegisterForSpaceRequest) (*nsp.GetDataNameRegisterResponse, error) {
	// 1 - check params
	useEnsip15 := arpc.conf.Ensip15Validation

	err := verification.CheckRegisterForSpaceParams(in, useEnsip15)
	if err != nil {
		log.Error("invalid parameters", zap.Error(err))
		return nil, errors.New("invalid parameters")
	}
	if err = cache.CheckReservation(ctx, arpc.cache, in.FullName, in.OwnerAnyAddress, useEnsip15); err != nil {
		return nil, err
	}

	// 2 - get data to sign
	dataOut, contextData, err := arpc.aa.GetDataNameRegisterForSpace(ctx, in)
	if err != nil {
		log.Error("failed to mint tokens", zap.Error(err))
		return nil, errors.New("failed to mint tokens")
	}

	var out nsp.GetDataNameRegisterResponse
	// user should sign it
	out.Data = dataOut
	// user should pass it back to us
	out.Context = contextData

	return &out, nil
}

// once user got data by using method like GetDataNameRegister, and signed it, now he can create a new operation
func (arpc *anynsAARpc) CreateUserOperation(ctx context.Context, in *nsp.CreateUserOperationRequestSigned) (*nsp.OperationResponse, error) {
	identity, err := peer.CtxPubKey(ctx)
	if err != nil {
		return nil, err
	}

	// 1 - unmarshal the signed request
	var cuor nsp.CreateUserOperationRequest
	err = cuor.UnmarshalVT(in.Payload)
	if err != nil {
		log.Error("can not unmarshal CreateUserOperationRequest", zap.Error(err))
		return nil, errors.New("can not unmarshal CreateUserOperationRequest")
	}

	// 2 - authenticate the request and bind the quota to the same owners.
	valid, err := identity.Verify(in.Payload, in.Signature)
	if err != nil || !valid {
		log.Error("wrong Anytype signature", zap.Error(err))
		return nil, errors.New("wrong Anytype signature")
	}

	// The whitelist has historically accepted the libp2p PeerID as well as the Anytype address.
	if cuor.OwnerAnyID != identity.Account() && cuor.OwnerAnyID != identity.PeerId() {
		return nil, errors.New("operation owner does not match authenticated Anytype identity")
	}
	if !common.IsHexAddress(cuor.OwnerEthAddress) {
		return nil, errors.New("invalid owner ETH address")
	}
	owner := common.HexToAddress(cuor.OwnerEthAddress)
	if err := arpc.aa.VerifyUserOperationOwner(ctx, owner, cuor.Context, cuor.SignedData); err != nil {
		log.Error("invalid user operation owner", zap.Error(err))
		return nil, errors.New("invalid user operation owner")
	}

	// 3 - the admin whitelist must pair this Ethereum owner with the authenticated Anytype identity.
	ops, err := arpc.db.GetUserOperationsCount(ctx, owner, cuor.OwnerAnyID)
	if err != nil {
		log.Error("failed to get operations count", zap.Error(err))
		return nil, errors.New("failed to get operations count")
	}

	if ops < 1 {
		log.Error("not enough operations left", zap.Uint64("ops", ops))
		return nil, errors.New("not enough operations left")
	}

	// 4 - now send it!
	// TODO: add to queue???
	opID, err := arpc.aa.SendUserOperation(ctx, cuor.Context, cuor.SignedData)
	if err != nil {
		log.Error("failed to send user operation", zap.Error(err))
		return nil, errors.New("failed to send user operation")
	}

	// 5 - decrease operations count for that user
	err = arpc.db.DecreaseUserOperationsCount(ctx, owner)
	if err != nil {
		log.Error("failed to decrease operations count", zap.Error(err))
		return nil, errors.New("failed to decrease operations count")
	}

	// 6 - save operation to mongo (can be used later)
	err = arpc.db.SaveOperation(ctx, opID, cuor)
	if err != nil {
		log.Error("failed to save operation to Mongo", zap.Error(err))
		return nil, errors.New("failed to save operation")
	}

	// 7 - return result
	var out nsp.OperationResponse
	out.OperationId = opID
	out.OperationState = nsp.OperationState_Pending

	return nil, nil
}
