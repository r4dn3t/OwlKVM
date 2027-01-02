package config

import (
	"path/filepath"
	"testing"
)

func TestProfileStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "profiles.yaml")

	st, err := LoadProfileStore(path, "")
	if err != nil {
		t.Fatalf("LoadProfileStore bootstrap failed: %v", err)
	}
	if len(st.Profiles) < 2 {
		t.Fatalf("expected default client + mac-server profiles, got %d", len(st.Profiles))
	}
	if st.Active().Role != "client" {
		t.Fatalf("expected default active role client, got %q", st.Active().Role)
	}

	st.ActiveProfile = "mac-server"
	st.Profiles[1].Token = "secret-test-token"
	if err := SaveProfileStore(path, st); err != nil {
		t.Fatalf("SaveProfileStore failed: %v", err)
	}

	st2, err := LoadProfileStore(path, "")
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if st2.Active().Role != "server" || st2.Active().Token != "secret-test-token" {
		t.Fatalf("unexpected reloaded active profile: %+v", st2.Active())
	}
	sc := st2.Active().ToServerConfig()
	if sc.Token != "secret-test-token" || !sc.TLS.Enabled || sc.Listen != "0.0.0.0:24800" {
		t.Fatalf("unexpected ServerConfig: %+v", sc)
	}
}
