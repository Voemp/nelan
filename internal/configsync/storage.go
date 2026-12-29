package configsync

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"nelan/internal/store"
)

// Storage uses the application's SecretStore, including its encrypted overflow
// for large baselines. Dir is a namespace only. No active YAML is opened here.
type Storage struct {
	Dir     string
	Secrets store.Secrets
}

func (s Storage) key(kind, source, module string) string {
	return fmt.Sprintf("nelan.sync.%s.%x", kind, sha256.Sum256([]byte(filepath.Clean(s.Dir)+"\x00"+source+"\x00"+module)))
}

func (s Storage) read(key string) ([]byte, error) {
	if s.Secrets == nil {
		return nil, errors.New("未连接本机凭据库")
	}
	b, err := s.Secrets.Get(key)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("无法读取同步凭据或基线，请检查凭据库")
	}
	return bytes.Clone(b), nil
}

func (s Storage) write(key string, b []byte) error {
	if s.Secrets == nil {
		return errors.New("未连接本机凭据库")
	}
	if len(b) == 0 {
		if err := s.Secrets.Delete(key); err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
			return errors.New("无法移除同步记录")
		}
	} else if err := s.Secrets.Set(key, bytes.Clone(b)); err != nil {
		return errors.New("无法保存同步记录，请检查凭据库")
	}
	return nil
}

// Baseline returns nil, nil for a new tracking relationship. A storage failure
// must not be treated as a first sync.
func (s Storage) Baseline(source, module string) ([]byte, error) {
	if source == "" {
		return nil, errors.New("缺少上游来源标识")
	}
	return s.read(s.key("base", source, module))
}

// SetBaseline is an explicit action, independent of comparison, preview or PUT.
// The caller supplies the mutually agreed YAML, or nil to forget it.
func (s Storage) SetBaseline(source, module string, raw []byte) error {
	if source == "" || strings.ContainsRune(source+module, 0) {
		return errors.New("上游来源或模块标识无效")
	}
	if raw != nil {
		if _, err := parse(raw); err != nil {
			return err
		}
	}
	return s.write(s.key("base", source, module), raw)
}

// SetToken stores a token only for the named owner/repository. An empty token
// explicitly revokes the local authorization.
func (s Storage) SetToken(repo, token string) error {
	if !validRepo(repo) || strings.ContainsAny(token, " \t\n\r\x00") || len(token) > 4096 {
		return errors.New("请核对仓库和 GitHub 授权令牌")
	}
	return s.write(s.key("token", strings.ToLower(repo), ""), []byte(token))
}

// NewBackupKey returns a portable key the user can keep off the repository.
func NewBackupKey() string {
	key := make([]byte, 32)
	rand.Read(key)
	return base64.StdEncoding.EncodeToString(key)
}

// SetBackupKey accepts a base64-encoded AES-256 key or an empty string to
// remove it. It is never generated or replaced as a side effect of downloading.
func (s Storage) SetBackupKey(target Repository, encoded string) error {
	if err := target.Validate(); err != nil {
		return err
	}
	key, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if encoded != "" && (err != nil || len(key) != 32 || base64.StdEncoding.EncodeToString(key) != encoded) {
		return errors.New("请使用生成的 32 字节 Base64 备份密钥")
	}
	return s.write(s.key("backup", target.Source(), ""), key)
}

// The header is authenticated. The nonce is generated and prefixed by Go's
// AEAD. A portable backup can be restored at a different file location.
const header = "NELAN-YAML-AES256-GCM/1\n"

func backupCipher(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errors.New("请先为该文件保存备份密钥")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func decodeBackup(key, raw []byte) ([]byte, error) {
	aead, err := backupCipher(key)
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, nil, raw[len(header):], []byte(header))
	if err != nil {
		return nil, errors.New("备份认证失败，请核对密钥和文件完整性")
	}
	return plain, nil
}
