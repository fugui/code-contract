package security

import "code-contract/pkg/secretbox"

// EnvContractCryptoKey 系统主密钥环境变量名（用于敏感配置 AES-256-GCM 加解密）
const EnvContractCryptoKey = secretbox.EnvContractCryptoKey

// EncryptSecret 使用环境变量 CONTRACT_CRYPTO_KEY 派生的 AES-256-GCM 密钥加密敏感文本。
func EncryptSecret(plaintext string) (string, error) {
	return secretbox.EncryptSecret(plaintext)
}

// EncryptSecretWithKey 使用指定密钥材料执行 AES-256-GCM 加密（带随机 96-bit Nonce）。
func EncryptSecretWithKey(plaintext, keyMaterial string) (string, error) {
	return secretbox.EncryptSecretWithKey(plaintext, keyMaterial)
}

// DecryptSecret 使用环境变量 CONTRACT_CRYPTO_KEY 解密 AES-256-GCM 密文。
func DecryptSecret(ciphertext string) (string, error) {
	return secretbox.DecryptSecret(ciphertext)
}

// DecryptSecretWithKey 使用指定密钥材料解密 AES-256-GCM 密文。
func DecryptSecretWithKey(ciphertext, keyMaterial string) (string, error) {
	return secretbox.DecryptSecretWithKey(ciphertext, keyMaterial)
}

// ConstantTimeCompare 对两段令牌/摘要执行常量时间比对，抵御时序侧信道攻击。
func ConstantTimeCompare(a, b string) bool {
	return secretbox.ConstantTimeCompare(a, b)
}
