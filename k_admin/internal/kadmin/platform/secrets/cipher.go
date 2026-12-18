// Package secrets 提供统一的密保问题 AES-256-GCM 可逆加解密、多版本密钥环轮换、
// 存量明文读时渐进兼容以及管理后台列表默认脱敏掩码能力。
package secrets

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

const (
	// PrimaryKeyEnv 注入当前生效的 32 字节 AES-256 主密钥（支持 64 位十六进制、Base64/Base64URL 或 32 字节原始串）。
	PrimaryKeyEnv = "KADMIN_SECURITY_ENC_KEY"
	// OldKeysEnv 可选注入逗号分隔的历史退役密钥列表，用于密钥轮换期间解密旧密文。
	OldKeysEnv = "KADMIN_SECURITY_ENC_OLD_KEYS"
	// RequiredEnv 开启生产强门禁校验：设为 true 时若未注入主密钥则拒绝启动。
	RequiredEnv = "KADMIN_SECURITY_ENC_REQUIRED"

	// MaxPlainQuestionRunes 约束合并三组密保问题明文的最大字符数（对齐历史 varchar(500) 明文上限）。
	MaxPlainQuestionRunes = 500
	// MaxEncryptedQuestionLen 约束加密后落库 ptmj_security.question varchar(2048) 的最大字节长度。
	MaxEncryptedQuestionLen = 2048

	ciphertextPrefix = "enc:v1:"
	aesKeyBytes      = 32
)

var (
	// ErrKeyNotConfigured 表示环境未注入密保加密主密钥。
	ErrKeyNotConfigured = errors.New("secrets: encryption key is not configured")
	// ErrInvalidKey 表示注入的密钥无法解析为合法的 32 字节 AES-256 密钥。
	ErrInvalidKey = errors.New("secrets: encryption key must decode to 32 bytes (AES-256)")
	// ErrKeyIDCollision 表示两个不同密钥产生了相同的短标识，拒绝启动以防轮换丢钥。
	ErrKeyIDCollision = errors.New("secrets: distinct keys share the same short key ID")
	// ErrDecryptFailed 表示认证标签校验失败、密文损坏或密钥环中不存在匹配密钥。
	ErrDecryptFailed = errors.New("secrets: ciphertext authentication failed or wrong key")
)

type keyEntry struct {
	id   string
	raw  []byte
	aead cipher.AEAD
}

// KeyRing 持有 1 个当前加密主密钥与 0 个或多个仅用于解密历史数据的退役密钥。
type KeyRing struct {
	primary keyEntry
	byID    map[string]keyEntry
	all     []keyEntry
}

// NewKeyRing 从原始密钥字符串构建 AES-256-GCM 密钥环。
func NewKeyRing(primaryRaw string, oldRaws ...string) (*KeyRing, error) {
	primaryBytes, err := parseKeyMaterial(primaryRaw)
	if err != nil {
		return nil, err
	}
	primaryEntry, err := buildKeyEntry(primaryBytes)
	if err != nil {
		return nil, err
	}
	ring := &KeyRing{
		primary: primaryEntry,
		byID:    map[string]keyEntry{primaryEntry.id: primaryEntry},
		all:     []keyEntry{primaryEntry},
	}
	for _, raw := range oldRaws {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		keyBytes, err := parseKeyMaterial(trimmed)
		if err != nil {
			return nil, fmt.Errorf("invalid retired key: %w", err)
		}
		entry, err := buildKeyEntry(keyBytes)
		if err != nil {
			return nil, err
		}
		if existing, exists := ring.byID[entry.id]; exists {
			if !bytes.Equal(existing.raw, entry.raw) {
				return nil, fmt.Errorf("%w: key id %s", ErrKeyIDCollision, entry.id)
			}
			continue
		}
		ring.byID[entry.id] = entry
		ring.all = append(ring.all, entry)
	}
	return ring, nil
}

// PrimaryKeyID 返回当前主密钥的 8 位十六进制短标识。
func (r *KeyRing) PrimaryKeyID() string {
	if r == nil {
		return ""
	}
	return r.primary.id
}

// IsEncryptedWithPrimary 判断密文是否已经由当前主密钥加密。
func (r *KeyRing) IsEncryptedWithPrimary(stored string) bool {
	if r == nil || !IsEncrypted(stored) {
		return false
	}
	rest := strings.TrimPrefix(strings.TrimSpace(stored), ciphertextPrefix)
	parts := strings.SplitN(rest, ":", 2)
	return len(parts) == 2 && parts[0] == r.primary.id
}

// FromEnv 从环境变量 KADMIN_SECURITY_ENC_KEY 与 KADMIN_SECURITY_ENC_OLD_KEYS 加载密钥环；
// 当主密钥未设置时返回 (nil, ErrKeyNotConfigured)。
func FromEnv() (*KeyRing, error) {
	primary := strings.TrimSpace(os.Getenv(PrimaryKeyEnv))
	if primary == "" {
		return nil, ErrKeyNotConfigured
	}
	var olds []string
	if rawOlds := strings.TrimSpace(os.Getenv(OldKeysEnv)); rawOlds != "" {
		olds = strings.Split(rawOlds, ",")
	}
	return NewKeyRing(primary, olds...)
}

// ValidateEnv 在服务启动阶段校验密钥配置：
// 开启 KADMIN_SECURITY_ENC_REQUIRED=true 时缺失密钥直接报错拒绝启动；
// 未配置主密钥却单独配置了旧密钥、或布尔开关填写了非法值时同样拒绝启动，杜绝静默忽略配置错误。
func ValidateEnv() error {
	required, err := parseStrictEnvBool(RequiredEnv)
	if err != nil {
		return err
	}
	primary := strings.TrimSpace(os.Getenv(PrimaryKeyEnv))
	olds := strings.TrimSpace(os.Getenv(OldKeysEnv))
	if primary == "" {
		if required {
			return fmt.Errorf("必须配置 %s（已开启 %s）", PrimaryKeyEnv, RequiredEnv)
		}
		if olds != "" {
			return fmt.Errorf("已配置 %s 但缺少主密钥 %s", OldKeysEnv, PrimaryKeyEnv)
		}
		return nil
	}
	_, err = FromEnv()
	return err
}

// IsEncrypted 判断存储文本是否带有标准 AES-GCM 密文前缀。
func IsEncrypted(stored string) bool {
	return strings.HasPrefix(strings.TrimSpace(stored), ciphertextPrefix)
}

// Encrypt 将业务明文直接按当前主密钥加密为 "enc:v1:<keyID>:<base64url(nonce+ciphertext)>" 格式，
// 不将业务输入当成旧密文尝试解密，消除用户手工输入 "enc:v1:..." 前缀文本时的歧义。
func (r *KeyRing) Encrypt(plaintext string) (string, error) {
	if r == nil || r.primary.aead == nil {
		return "", ErrKeyNotConfigured
	}
	nonce := make([]byte, r.primary.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("secrets: read nonce: %w", err)
	}
	sealed := r.primary.aead.Seal(nonce, nonce, []byte(plaintext), []byte(r.primary.id))
	encoded := base64.RawURLEncoding.EncodeToString(sealed)
	return ciphertextPrefix + r.primary.id + ":" + encoded, nil
}

// Rewrap 供离线迁移与密钥轮换专用：先解密历史明文或旧密钥密文，再使用当前主密钥重加密。
func (r *KeyRing) Rewrap(stored string) (string, error) {
	if r == nil || r.primary.aead == nil {
		return "", ErrKeyNotConfigured
	}
	plain, err := r.Decrypt(stored)
	if err != nil {
		return "", err
	}
	return r.Encrypt(plain)
}

// Decrypt 解密 "enc:v1:..." 密文；对无密文前缀的历史明文原样透传以实现渐进读时兼容。
func (r *KeyRing) Decrypt(stored string) (string, error) {
	trimmed := strings.TrimSpace(stored)
	if !IsEncrypted(trimmed) {
		return stored, nil
	}
	if r == nil {
		return "", ErrKeyNotConfigured
	}
	rest := strings.TrimPrefix(trimmed, ciphertextPrefix)
	parts := strings.SplitN(rest, ":", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", ErrDecryptFailed
	}
	keyID, b64 := parts[0], parts[1]
	raw, err := base64.RawURLEncoding.DecodeString(b64)
	if err != nil {
		return "", ErrDecryptFailed
	}

	if entry, ok := r.byID[keyID]; ok {
		if plain, openErr := openWithAEAD(entry.aead, raw, keyID); openErr == nil {
			return plain, nil
		}
	}
	for _, entry := range r.all {
		if entry.id == keyID {
			continue
		}
		if plain, openErr := openWithAEAD(entry.aead, raw, keyID); openErr == nil {
			return plain, nil
		}
	}
	return "", ErrDecryptFailed
}

// EncryptFromEnv 在配置了环境变量密钥时执行业务明文加密；
// 未配置密钥且未开启强门禁时按降级兼容模式保留明文（若明文恰以密文前缀开头则拒绝无钥降级以防读侧歧义）。
func EncryptFromEnv(plaintext string) (string, error) {
	required, reqErr := parseStrictEnvBool(RequiredEnv)
	if reqErr != nil {
		return "", reqErr
	}
	ring, err := FromEnv()
	if errors.Is(err, ErrKeyNotConfigured) {
		if required {
			return "", err
		}
		if IsEncrypted(plaintext) {
			return "", fmt.Errorf("未配置 %s 时不允许写入含 %s 前缀的文本", PrimaryKeyEnv, ciphertextPrefix)
		}
		return plaintext, nil
	}
	if err != nil {
		return "", err
	}
	return ring.Encrypt(plaintext)
}

// DecryptFromEnv 使用环境变量密钥解密密保问题，并对历史未加密明文做无感兼容。
func DecryptFromEnv(stored string) (string, error) {
	if !IsEncrypted(stored) {
		return stored, nil
	}
	ring, err := FromEnv()
	if err != nil {
		return "", err
	}
	return ring.Decrypt(stored)
}

// MaskQuestions 对竖线分隔的密保问题生成后台列表脱敏掩码（如 "第一所学校是？" -> "第一****是？"）；
// 若密文因未配密钥或密钥不匹配而无法解密，则返回固定占位掩码，严防原始密文直接暴露到管理列表。
func MaskQuestions(stored string) string {
	trimmed := strings.TrimSpace(stored)
	if trimmed == "" {
		return ""
	}
	plain, err := DecryptFromEnv(trimmed)
	if err != nil {
		return "******（已加密）"
	}
	segments := strings.Split(plain, "|")
	masked := make([]string, 0, len(segments))
	for _, seg := range segments {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		masked = append(masked, maskSingleQuestion(seg))
	}
	if len(masked) == 0 {
		return "******"
	}
	return strings.Join(masked, " | ")
}

func maskSingleQuestion(question string) string {
	runes := []rune(question)
	n := len(runes)
	hasQuestionMark := n > 0 && (runes[n-1] == '？' || runes[n-1] == '?')
	switch {
	case n <= 2:
		return "****"
	case n <= 5:
		return string(runes[:1]) + "****" + string(runes[n-1:])
	case n == 6:
		if hasQuestionMark {
			return string(runes[:1]) + "****" + string(runes[n-2:])
		}
		return string(runes[:1]) + "****" + string(runes[n-1:])
	default:
		suffixLen := 1
		if hasQuestionMark {
			suffixLen = 2
		}
		return string(runes[:2]) + "****" + string(runes[n-suffixLen:])
	}
}

func openWithAEAD(aead cipher.AEAD, sealed []byte, aad string) (string, error) {
	nonceSize := aead.NonceSize()
	if len(sealed) < nonceSize+aead.Overhead() {
		return "", ErrDecryptFailed
	}
	nonce, ciphertext := sealed[:nonceSize], sealed[nonceSize:]
	plain, err := aead.Open(nil, nonce, ciphertext, []byte(aad))
	if err != nil || !utf8.Valid(plain) {
		return "", ErrDecryptFailed
	}
	return string(plain), nil
}

func buildKeyEntry(keyBytes []byte) (keyEntry, error) {
	cloned := append([]byte(nil), keyBytes...)
	block, err := aes.NewCipher(cloned)
	if err != nil {
		return keyEntry{}, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return keyEntry{}, err
	}
	digest := sha256.Sum256(cloned)
	id := hex.EncodeToString(digest[:4])
	return keyEntry{id: id, raw: cloned, aead: aead}, nil
}

func parseKeyMaterial(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, ErrKeyNotConfigured
	}
	if len(trimmed) == aesKeyBytes*2 {
		if decoded, err := hex.DecodeString(trimmed); err == nil && len(decoded) == aesKeyBytes {
			return decoded, nil
		}
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if decoded, err := enc.DecodeString(trimmed); err == nil && len(decoded) == aesKeyBytes {
			return decoded, nil
		}
	}
	if len(trimmed) == aesKeyBytes {
		return []byte(trimmed), nil
	}
	return nil, ErrInvalidKey
}

func parseStrictEnvBool(key string) (bool, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	switch strings.ToLower(raw) {
	case "", "0", "false", "f", "no", "n", "off":
		return false, nil
	case "1", "true", "t", "yes", "y", "on":
		return true, nil
	default:
		return false, fmt.Errorf("%s 取值非法：%q（仅支持布尔值 true/false）", key, raw)
	}
}
