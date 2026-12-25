package app

import (
	"errors"

	"github.com/egoist/mygo"

	"nelan/internal/store"
)

// commitProfileLocked invalidates credentials before publishing a new identity.
// Keep the old values only in memory so an error writing either store can be
// rolled back without ever including a secret in config.json.
func (s *Service) commitProfileLocked(next store.Config, id string, resetLogin bool, spa *string, password string, sshPassword *string) (err error) {
	if s.secrets == nil && spa != nil && *spa != "" {
		return errors.New("系统凭据库不可用，无法保存安全码")
	}
	if s.secrets == nil && sshPassword != nil && *sshPassword != "" {
		return errors.New("系统凭据库不可用，无法保存 SSH 跳板密码")
	}
	type edit struct {
		key   string
		value []byte // empty means delete
	}
	var edits, undo []edit
	if s.secrets != nil {
		if spa != nil {
			edits = append(edits, edit{id + ".spa", []byte(*spa)})
		}
		if sshPassword != nil {
			edits = append(edits, edit{id + sshJumpKeySuffix, []byte(*sshPassword)})
		}
		index := s.profileIndex(id)
		clearLogin := resetLogin && index >= 0 && s.config.Profiles[index].Remember
		if clearLogin || password != "" {
			edits = append(edits, edit{id + ".password", []byte(password)})
		}
		if clearLogin {
			edits = append(edits, edit{id + ".session", nil})
		}
	}
	apply := func(e edit) error {
		if len(e.value) == 0 {
			return s.secrets.Delete(e.key)
		}
		return s.secrets.Set(e.key, e.value)
	}
	defer func() {
		if err != nil {
			for i := len(undo) - 1; i >= 0; i-- {
				if apply(undo[i]) != nil {
					err = errors.Join(err, errors.New("未能完整还原原有凭据，请检查系统凭据库"))
				}
			}
		}
	}()
	for _, e := range edits {
		old, readErr := s.secrets.Get(e.key)
		if readErr != nil && !errors.Is(readErr, mygo.ErrSecretNotFound) {
			return errors.New("无法读取原有凭据，请检查系统凭据库")
		}
		if len(old) == 0 && len(e.value) == 0 {
			continue
		}
		// A vault operation may update one representation before failing
		// to remove the other. Include that operation in the rollback too.
		undo = append(undo, edit{e.key, old})
		if apply(e) != nil {
			if e.key == id+".password" && password != "" {
				return errors.New("无法保存密码，请允许访问系统凭据库，或取消勾选记住登录信息")
			}
			if e.key == id+sshJumpKeySuffix && sshPassword != nil && *sshPassword != "" {
				return errors.New("无法保存 SSH 跳板密码，请检查系统凭据库")
			}
			return errors.New("无法更新登录凭据或安全码，请检查系统凭据库")
		}
	}
	previous := s.connections[id]
	if resetLogin {
		delete(s.connections, id)
	}
	if err = s.commitLocked(next); err != nil && resetLogin && previous != nil {
		s.connections[id] = previous
	}
	return err
}

// A missing item is normal. Never pass through a vault error (which may
// contain sensitive data) or treat a locked vault as an empty password.
func (s *Service) loginSecretLocked(key, label string) ([]byte, error) {
	if s.secrets == nil {
		return nil, nil
	}
	value, err := s.secrets.Get(key)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("无法读取已保存的" + label + "，请解锁系统凭据库并允许 nelan 访问后重试")
	}
	return value, nil
}
