package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"nelan/internal/store"
	"nelan/internal/vpn"
)

const testEasyConnectSession = `{"protocol":"easyconnect","gateway":"vpn.example.org:443","twf_id":"twf-saved"}`

func TestEasyConnectSavedSessionPreservedOnTransientFailure(t *testing.T) {
	for _, tc := range []struct {
		name        string
		loginErr    error
		wantSession bool
		wantProblem string
	}{
		{name: "transient error keeps session", loginErr: errors.New("temporary network failure"), wantSession: true, wantProblem: "temporary network failure"},
		{name: "expired session clears session", loginErr: vpn.ErrSessionExpired, wantSession: false, wantProblem: "登录会话已过期"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vault := newMaxSizedBaseSecrets(mygo.MaxSecretSize)
			path := filepath.Join(t.TempDir(), "config.json")
			first, err := Open(path, vault, nil)
			if err != nil {
				t.Fatal(err)
			}
			p := store.Profile{
				ID: "ec", Name: "Campus EC", Protocol: store.ProtocolEasyConnect,
				Gateway: "vpn.example.org", Username: "alice", Remember: true, AutoLogin: true,
			}
			if err := first.SaveProfileWithCredentials(p, "", "", false); err != nil {
				t.Fatal(err)
			}
			first.Close()
			if err := vault.Set("ec.session", []byte(testEasyConnectSession)); err != nil {
				t.Fatal(err)
			}

			called := make(chan vpn.Settings, 1)
			s, err := Open(path, vault, func(_ context.Context, settings vpn.Settings, _ func(context.Context, vpn.Challenge) (vpn.Answer, error)) (Session, error) {
				called <- settings
				return nil, tc.loginErr
			})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			s.StartAutoLogin()
			waitProfileStatus(t, s, "ec", Offline)

			select {
			case settings := <-called:
				if !settings.ResumeOnly || settings.Password != "" || string(settings.Resume) != testEasyConnectSession {
					t.Fatalf("unexpected EasyConnect resume settings: resumeOnly=%v passwordSet=%v resume=%q", settings.ResumeOnly, settings.Password != "", settings.Resume)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("connector was not called")
			}

			got := s.State().Profiles[0]
			if !strings.Contains(got.Problem, tc.wantProblem) {
				t.Fatalf("problem = %q, want %q", got.Problem, tc.wantProblem)
			}
			saved, getErr := vault.Get("ec.session")
			if tc.wantSession {
				if getErr != nil || string(saved) != testEasyConnectSession {
					t.Fatalf("saved session = %q, %v; want preserved", saved, getErr)
				}
			} else if getErr == nil {
				t.Fatalf("expired session was not cleared: %q", saved)
			}
		})
	}
}

func TestEasyConnectStartupResumesSavedSessionWithoutPassword(t *testing.T) {
	vault := newMaxSizedBaseSecrets(mygo.MaxSecretSize)
	path := filepath.Join(t.TempDir(), "config.json")
	first, err := Open(path, vault, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := store.Profile{
		ID: "ec", Name: "Campus EC", Protocol: store.ProtocolEasyConnect,
		Gateway: "vpn.example.org", Username: "alice", Remember: true, AutoLogin: true,
	}
	if err := first.SaveProfileWithCredentials(p, "", "", false); err != nil {
		t.Fatal(err)
	}
	first.Close()
	if err := vault.Set("ec.session", []byte(testEasyConnectSession)); err != nil {
		t.Fatal(err)
	}

	var got vpn.Settings
	called := false
	s, err := Open(path, vault, func(_ context.Context, settings vpn.Settings, _ func(context.Context, vpn.Challenge) (vpn.Answer, error)) (Session, error) {
		called = true
		got = settings
		return &snapshotSession{clientData: []byte(testEasyConnectSession)}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.StartAutoLogin()
	waitProfileStatus(t, s, "ec", Online)
	if !called {
		t.Fatal("connector was not called")
	}
	if !got.ResumeOnly || got.Password != "" || string(got.Resume) != testEasyConnectSession {
		t.Fatalf("startup did not use saved EasyConnect session: resumeOnly=%v passwordSet=%v resume=%q", got.ResumeOnly, got.Password != "", got.Resume)
	}
}
