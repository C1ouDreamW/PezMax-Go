package assistant

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

const (
	// MasterKeyEnv is intentionally separate from any model API key env or
	// database record. It must contain exactly 64 hex characters (32 bytes).
	MasterKeyEnv = "PESMAX_ASSISTANT_MASTER_KEY"
	// MasterKeyHexLength is 32 bytes encoded as 64 hexadecimal characters.
	MasterKeyHexLength = 64
)

var modelKeyAADPrefix = []byte("ptmj_assistant_model:v1:")

func loadMasterKeyFromEnv() ([]byte, error) {
	raw, ok := os.LookupEnv(MasterKeyEnv)
	if !ok || strings.TrimSpace(raw) == "" {
		return nil, ErrMasterKeyMissing
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != MasterKeyHexLength {
		return nil, fmt.Errorf("%w: expected 64 hex characters", ErrMasterKeyInvalid)
	}
	decoded, err := hex.DecodeString(trimmed)
	if err != nil || len(decoded) != 32 {
		return nil, fmt.Errorf("%w: expected 64 hex characters", ErrMasterKeyInvalid)
	}
	return decoded, nil
}

func modelKeyAAD(ownerID int64) []byte {
	return append(append([]byte{}, modelKeyAADPrefix...), []byte(strconv.FormatInt(ownerID, 10))...)
}

// encryptModelKey uses AES-256-GCM with a fresh random nonce. The master key
// stays in process memory; the nonce and ciphertext are returned separately so
// the database record never stores the key material.
func (s *Store) encryptModelKey(ownerID int64, plaintext []byte) (ciphertext string, nonce string, err error) {
	masterKey, err := loadMasterKeyFromEnv()
	if err != nil {
		return "", "", err
	}
	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return "", "", fmt.Errorf("initialize model key cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", "", fmt.Errorf("initialize model key GCM: %w", err)
	}
	nonceBytes := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(s.random, nonceBytes); err != nil {
		return "", "", fmt.Errorf("generate model key nonce: %w", err)
	}
	sealed := gcm.Seal(nil, nonceBytes, plaintext, modelKeyAAD(ownerID))
	return base64.StdEncoding.EncodeToString(sealed), base64.StdEncoding.EncodeToString(nonceBytes), nil
}

func decryptModelKey(ownerID int64, ciphertext, nonce string) ([]byte, error) {
	masterKey, err := loadMasterKeyFromEnv()
	if err != nil {
		return nil, err
	}
	sealed, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return nil, ErrMasterKeyMismatch
	}
	nonceBytes, err := base64.StdEncoding.DecodeString(nonce)
	if err != nil {
		return nil, ErrMasterKeyMismatch
	}
	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, fmt.Errorf("initialize model key cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("initialize model key GCM: %w", err)
	}
	if len(nonceBytes) != gcm.NonceSize() {
		return nil, ErrMasterKeyMismatch
	}
	plaintext, err := gcm.Open(nil, nonceBytes, sealed, modelKeyAAD(ownerID))
	if err != nil {
		return nil, ErrMasterKeyMismatch
	}
	return plaintext, nil
}
