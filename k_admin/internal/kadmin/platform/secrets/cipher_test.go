package secrets

import (
	"errors"
	"strings"
	"testing"
)

func TestKeyRingEncryptDecryptRotationAndWrongKey(t *testing.T) {
	keyV1 := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	keyV2 := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	wrongKey := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	ringV1, err := NewKeyRing(keyV1)
	if err != nil {
		t.Fatalf("NewKeyRing v1: %v", err)
	}
	plain := "第一所学校是？|母亲的名字是？|最喜欢的运动？"
	cipherV1, err := ringV1.Encrypt(plain)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if !IsEncrypted(cipherV1) || strings.Contains(cipherV1, "学校") {
		t.Fatalf("ciphertext leaked plaintext or missing prefix: %q", cipherV1)
	}
	if len(cipherV1) > 500 {
		t.Fatalf("ciphertext len=%d exceeds ptmj_security.question varchar(500)", len(cipherV1))
	}

	got, err := ringV1.Decrypt(cipherV1)
	if err != nil || got != plain {
		t.Fatalf("Decrypt = (%q, %v), want %q", got, err, plain)
	}

	// 错误密钥必须触发认证失败并拒绝解密。
	ringWrong, err := NewKeyRing(wrongKey)
	if err != nil {
		t.Fatalf("NewKeyRing wrong: %v", err)
	}
	if _, err := ringWrong.Decrypt(cipherV1); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("wrong key Decrypt error = %v, want ErrDecryptFailed", err)
	}

	// 密钥轮换：以 V2 为主密钥、V1 为退役密钥时，既能解密 V1 密文，也能将其重加密升级为 V2 密文。
	ringRotated, err := NewKeyRing(keyV2, keyV1)
	if err != nil {
		t.Fatalf("NewKeyRing rotated: %v", err)
	}
	gotRotated, err := ringRotated.Decrypt(cipherV1)
	if err != nil || gotRotated != plain {
		t.Fatalf("rotated Decrypt = (%q, %v), want %q", gotRotated, err, plain)
	}
	cipherV2, err := ringRotated.Rewrap(cipherV1)
	if err != nil {
		t.Fatalf("re-encrypt under V2: %v", err)
	}
	if !ringRotated.IsEncryptedWithPrimary(cipherV2) {
		t.Fatalf("expected cipherV2 to carry primary key ID %s: %q", ringRotated.PrimaryKeyID(), cipherV2)
	}
	if _, err := ringV1.Decrypt(cipherV2); !errors.Is(err, ErrDecryptFailed) {
		t.Fatal("old key ring must not decrypt V2 ciphertext")
	}

	// 用户若手工输入带 "enc:v1:" 字样的普通文本作为问题，业务加密入口必须按纯明文加密并原样解密还原。
	literalPrefixed := "enc:v1:用户的奇怪问题？|问题二？|问题三？"
	sealedLiteral, err := ringV1.Encrypt(literalPrefixed)
	if err != nil {
		t.Fatalf("Encrypt literal prefixed plaintext: %v", err)
	}
	if gotLiteral, decErr := ringV1.Decrypt(sealedLiteral); decErr != nil || gotLiteral != literalPrefixed {
		t.Fatalf("Decrypt literal prefixed = (%q, %v), want %q", gotLiteral, decErr, literalPrefixed)
	}

	// 渐进式读时兼容：不带前缀的历史明文记录可直接透传读取。
	legacyPlain := "旧密保一|旧密保二|旧密保三"
	if gotLegacy, err := ringV1.Decrypt(legacyPlain); err != nil || gotLegacy != legacyPlain {
		t.Fatalf("legacy plaintext Decrypt = (%q, %v)", gotLegacy, err)
	}
}

func TestMaskQuestionsAndEnvValidation(t *testing.T) {
	keyHex := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	t.Setenv(PrimaryKeyEnv, keyHex)
	if err := ValidateEnv(); err != nil {
		t.Fatalf("ValidateEnv valid key: %v", err)
	}

	cipherText, err := EncryptFromEnv("第一所学校是？|宠物的名字？|出生城市是哪里？")
	if err != nil {
		t.Fatalf("EncryptFromEnv: %v", err)
	}
	masked := MaskQuestions(cipherText)
	if strings.Contains(masked, "学校") || strings.Contains(masked, "宠物") || !strings.Contains(masked, "****") {
		t.Fatalf("MaskQuestions(%q) = %q, did not properly mask", cipherText, masked)
	}
	if masked != "第一****是？ | 宠****字？ | 出生****里？" {
		t.Fatalf("MaskQuestions = %q", masked)
	}

	// 非法长度密钥必须在启动校验阶段失败。
	t.Setenv(PrimaryKeyEnv, "too-short")
	if err := ValidateEnv(); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("ValidateEnv short key error = %v, want ErrInvalidKey", err)
	}

	// 强门禁模式下缺失主密钥必须在启动校验阶段失败。
	t.Setenv(PrimaryKeyEnv, "")
	t.Setenv(RequiredEnv, "true")
	if err := ValidateEnv(); err == nil {
		t.Fatal("ValidateEnv missing key under KADMIN_SECURITY_ENC_REQUIRED=true must fail")
	}

	// 非法布尔配置值或仅配置旧密钥缺失主密钥同样必须在启动校验阶段拒绝。
	t.Setenv(RequiredEnv, "tru")
	if err := ValidateEnv(); err == nil {
		t.Fatal("ValidateEnv typo boolean must fail")
	}
	t.Setenv(RequiredEnv, "false")
	t.Setenv(OldKeysEnv, keyHex)
	if err := ValidateEnv(); err == nil {
		t.Fatal("ValidateEnv old keys without primary key must fail")
	}
}
