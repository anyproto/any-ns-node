package accountabstraction

import (
	"encoding/json"
	"strings"
	"testing"

	asdk "github.com/anyproto/alchemy-aa-sdk/alchemysdk"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestAAS_VerifyUserOperationOwner(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	owner := crypto.PubkeyToAddress(key.PublicKey)
	wallet := common.HexToAddress("0xa1")
	entryPoint := common.HexToAddress("0xa2")
	factory := common.HexToAddress("0xa3")
	const chainID = 12345

	var gas asdk.JSONRPCResponseGasAndPaymaster
	gas.Result.PreVerificationGas = "0x100"
	gas.Result.CallGasLimit = "0x1000"
	gas.Result.VerificationGasLimit = "0x10000"
	gas.Result.PaymasterAndData = "0x1234"
	gas.Result.MaxFeePerGas = "0x111"
	gas.Result.MaxPriorityFeePerGas = "0x122"
	hash, operation, err := asdk.CreateRequestStep1([]byte{1, 2, 3}, gas, chainID, entryPoint, wallet, 543)
	require.NoError(t, err)
	signature, err := crypto.Sign(accounts.TextHash(hash), key)
	require.NoError(t, err)
	signature[64] += 27

	tests := []struct {
		name           string
		claimedOwner   common.Address
		wallet         common.Address
		mutate         func(*asdk.UserOperation)
		shortSignature bool
		wantError      string
	}{
		{name: "signed wallet and owner match", claimedOwner: owner, wallet: wallet},
		{
			name: "different claimed owner", claimedOwner: common.HexToAddress("0xb1"),
			wantError: "operation signature does not match owner ETH address",
		},
		{
			name: "different factory wallet", claimedOwner: owner, wallet: common.HexToAddress("0xb2"),
			wantError: "operation sender does not match owner's smart wallet",
		},
		{
			name: "operation changed after signing", claimedOwner: owner,
			mutate:    func(op *asdk.UserOperation) { op.CallData = "0x1234" },
			wantError: "operation signature does not match owner ETH address",
		},
		{
			name: "invalid gas quantity", claimedOwner: owner,
			mutate:    func(op *asdk.UserOperation) { op.CallGasLimit = "0x1" + strings.Repeat("0", 64) },
			wantError: "invalid operation callGasLimit",
		},
		{
			name: "short signature", claimedOwner: owner, shortSignature: true,
			wantError: "invalid Ethereum signature",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fx := newFixture(t)
			defer fx.finish(t)
			fx.aaConfig.ChainID = chainID
			fx.aaConfig.EntryPoint = entryPoint.Hex()
			fx.aaConfig.AccountFactory = factory.Hex()

			op := operation
			if tt.mutate != nil {
				tt.mutate(&op)
			}
			contextData, err := json.Marshal(op)
			require.NoError(t, err)
			sig := signature
			if tt.shortSignature {
				sig = sig[:len(sig)-1]
			}
			if tt.wallet != (common.Address{}) {
				fx.contracts.EXPECT().CallContract(ctx, gomock.Any()).DoAndReturn(func(_ interface{}, call ethereum.CallMsg) ([]byte, error) {
					require.Equal(t, &factory, call.To)
					// getAddress(address,uint256) encodes owner immediately after the selector.
					require.Equal(t, tt.claimedOwner.Bytes(), call.Data[16:36])
					return tt.wallet.Bytes(), nil
				})
			}
			err = fx.VerifyUserOperationOwner(ctx, tt.claimedOwner, contextData, sig)
			if tt.wantError == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.wantError)
			}
			require.GreaterOrEqual(t, signature[64], byte(27))
		})
	}
}
