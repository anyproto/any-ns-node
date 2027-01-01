package accountabstraction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"

	asdk "github.com/anyproto/alchemy-aa-sdk/alchemysdk"
	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
)

func (aa *anynsAA) VerifyUserOperationOwner(ctx context.Context, owner common.Address, contextData, signature []byte) error {
	var operation asdk.UserOperation
	if err := json.Unmarshal(contextData, &operation); err != nil {
		return err
	}
	if !common.IsHexAddress(operation.Sender) {
		return errors.New("invalid operation sender")
	}
	sender := common.HexToAddress(operation.Sender)
	entryPoint := common.HexToAddress(aa.aaConfig.EntryPoint)
	hash, err := userOperationHash(operation, sender, entryPoint, aa.aaConfig.ChainID)
	if err != nil {
		return err
	}

	if len(signature) != crypto.SignatureLength || (signature[64] != 27 && signature[64] != 28) {
		return errors.New("invalid Ethereum signature")
	}
	// The SDK and wallet use the Ethereum message-signing recovery ID. Geth expects 0 or 1.
	signature = append([]byte(nil), signature...)
	signature[64] -= 27
	key, err := crypto.SigToPub(accounts.TextHash(hash), signature)
	if err != nil || crypto.PubkeyToAddress(*key) != owner {
		return errors.New("operation signature does not match owner ETH address")
	}

	wallet, err := aa.GetSmartWalletAddress(ctx, owner)
	if err != nil {
		return err
	}
	if sender != wallet {
		return errors.New("operation sender does not match owner's smart wallet")
	}
	return nil
}

// userOperationHash uses the EntryPoint v0.6 encoding used by CreateRequestStep1.
// Recompute it from the operation to submit, since the request's Data is client-supplied.
func userOperationHash(operation asdk.UserOperation, sender, entryPoint common.Address, chainID int) ([]byte, error) {
	fields := []struct {
		name    string
		value   string
		isBytes bool
	}{
		{"nonce", operation.Nonce, false},
		{"initCode", operation.InitCode, true},
		{"callData", operation.CallData, true},
		{"callGasLimit", operation.CallGasLimit, false},
		{"verificationGasLimit", operation.VerificationGasLimit, false},
		{"preVerificationGas", operation.PreVerificationGas, false},
		{"maxFeePerGas", operation.MaxFeePerGas, false},
		{"maxPriorityFeePerGas", operation.MaxPriorityFeePerGas, false},
		{"paymasterAndData", operation.PaymasterAndData, true},
	}
	packed := make([]byte, (1+len(fields))*common.HashLength)
	copy(packed[common.HashLength-common.AddressLength:], sender[:])
	for i, field := range fields {
		offset := (i + 1) * common.HashLength
		word := packed[offset : offset+common.HashLength]
		if field.isBytes {
			data, err := hexutil.Decode(field.value)
			if err != nil {
				return nil, fmt.Errorf("invalid operation %s: %w", field.name, err)
			}
			copy(word, crypto.Keccak256(data))
		} else {
			quantity, err := hexutil.DecodeBig(field.value)
			if err != nil {
				return nil, fmt.Errorf("invalid operation %s: %w", field.name, err)
			}
			quantity.FillBytes(word)
		}
	}

	entryPointWord := common.BytesToHash(entryPoint[:])
	var chainIDWord common.Hash
	big.NewInt(int64(chainID)).FillBytes(chainIDWord[:])
	return crypto.Keccak256(crypto.Keccak256(packed), entryPointWord[:], chainIDWord[:]), nil
}
