package wecomnotify

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
)

const secretKeySize = 32

// EncryptSecret encrypts a bot Secret with AES-256-GCM. The random nonce is
// prepended to the ciphertext and the whole payload is base64 encoded.
func EncryptSecret(key []byte, plaintext string) (string, error) {
	if len(key) != secretKeySize {
		return "", ErrKeyMissing
	}
	if plaintext == "" {
		return "", nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptSecret reverses EncryptSecret.
func DecryptSecret(key []byte, ciphertext string) (string, error) {
	if ciphertext == "" {
		return "", nil
	}
	if len(key) != secretKeySize {
		return "", ErrKeyMissing
	}
	raw, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return "", errors.New("机器人 Secret 密文格式无效")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("机器人 Secret 密文长度无效")
	}
	nonce, sealed := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		return "", errors.New("机器人 Secret 解密失败，请核对本地加密密钥或重新录入 Secret")
	}
	return string(plain), nil
}

// MaskSecret returns a fixed masked marker, never derived from the secret.
func MaskSecret(configured bool) string {
	if !configured {
		return ""
	}
	return "••••••••（已配置）"
}
