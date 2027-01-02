package settings

import (
	"path/filepath"
	"testing"

	"github.com/krau/SaveAny-Bot/config"
	"github.com/krau/SaveAny-Bot/database"
)

// withTestDatabase opens a fresh database for the test and restores the global
// config snapshot afterwards.
func withTestDatabase(t *testing.T) {
	t.Helper()
	original := config.C()
	t.Cleanup(func() {
		config.Set(original)
		invalidateOwnerCache()
	})
	database.Init(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Error(err)
		}
	})
}

func setWhitelist(ids ...int64) {
	cfg := config.C()
	cfg.Users = nil
	for _, id := range ids {
		cfg.Users = append(cfg.Users, config.UserConfig{ID: id, Enabled: true})
	}
	cfg.Web.OwnerChatID = 0
	config.Set(cfg)
}

func setExplicitOwner(id int64) {
	cfg := config.C()
	cfg.Web.OwnerChatID = id
	config.Set(cfg)
}

func TestOwnerFallsBackToFirstWhitelistedUserByID(t *testing.T) {
	withTestDatabase(t)
	// Created out of chat-id order so creation order and chat-id order differ.
	for _, chatID := range []int64{222, 111} {
		if err := database.CreateUser(t.Context(), chatID); err != nil {
			t.Fatal(err)
		}
	}
	users, err := database.GetAllUsers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 || users[0].ChatID != 222 || users[1].ChatID != 111 {
		t.Fatalf("GetAllUsers() chat ids = %v, want [222 111] ordered by users.id", users)
	}
	setWhitelist(222, 111)

	invalidateOwnerCache()
	owner, source := ResolveOwner(t.Context())
	if owner != 222 || source != OwnerSourceFirstUser {
		t.Fatalf("ResolveOwner() = %d (%s), want 222 (%s)", owner, source, OwnerSourceFirstUser)
	}

	// The capture is persisted, so a later resolution reads it back.
	invalidateOwnerCache()
	owner, source = ResolveOwner(t.Context())
	if owner != 222 || source != OwnerSourcePersisted {
		t.Fatalf("second ResolveOwner() = %d (%s), want 222 (%s)", owner, source, OwnerSourcePersisted)
	}
}

func TestOwnerExplicitSettingWins(t *testing.T) {
	withTestDatabase(t)
	for _, chatID := range []int64{222, 111} {
		if err := database.CreateUser(t.Context(), chatID); err != nil {
			t.Fatal(err)
		}
	}
	setWhitelist(222, 111)
	invalidateOwnerCache()
	if owner, _ := ResolveOwner(t.Context()); owner != 222 {
		t.Fatalf("fallback owner = %d, want 222", owner)
	}

	setExplicitOwner(111)
	owner, source := ResolveOwner(t.Context())
	if owner != 111 || source != OwnerSourceSetting {
		t.Fatalf("ResolveOwner() = %d (%s), want 111 (%s)", owner, source, OwnerSourceSetting)
	}
}

func TestOwnerIgnoresPersistedValueOutsideWhitelist(t *testing.T) {
	withTestDatabase(t)
	if err := database.SetSetting(t.Context(), ownerChatIDKey, "999"); err != nil {
		t.Fatal(err)
	}
	if err := database.CreateUser(t.Context(), 222); err != nil {
		t.Fatal(err)
	}
	setWhitelist(222)

	invalidateOwnerCache()
	owner, source := ResolveOwner(t.Context())
	if owner != 222 || source != OwnerSourceFirstUser {
		t.Fatalf("ResolveOwner() = %d (%s), want 222 (%s)", owner, source, OwnerSourceFirstUser)
	}
	persisted, ok, err := database.GetSetting(t.Context(), ownerChatIDKey)
	if err != nil || !ok {
		t.Fatalf("GetSetting(%q) = %q, %v, %v", ownerChatIDKey, persisted, ok, err)
	}
	if persisted != "222" {
		t.Fatalf("persisted owner = %q, want 222", persisted)
	}
}

func TestOwnerWithoutUsersIsZero(t *testing.T) {
	withTestDatabase(t)
	setWhitelist()

	invalidateOwnerCache()
	owner, source := ResolveOwner(t.Context())
	if owner != 0 || source != OwnerSourceNone {
		t.Fatalf("ResolveOwner() = %d (%s), want 0 (%s)", owner, source, OwnerSourceNone)
	}
}

func TestLoadIgnoresStoredOwnerOutsideWhitelist(t *testing.T) {
	withTestDatabase(t)
	if err := database.CreateUser(t.Context(), 222); err != nil {
		t.Fatal(err)
	}
	if err := database.SetSetting(t.Context(), GroupWeb, `{"owner_chat_id":999}`); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Web.OwnerChatID != 0 {
		t.Fatalf("Load() owner_chat_id = %d, want 0 for a non-whitelisted value", cfg.Web.OwnerChatID)
	}
}

func TestLoadKeepsStoredOwnerInsideWhitelist(t *testing.T) {
	withTestDatabase(t)
	if err := database.CreateUser(t.Context(), 222); err != nil {
		t.Fatal(err)
	}
	if err := database.SetSetting(t.Context(), GroupWeb, `{"owner_chat_id":222}`); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Web.OwnerChatID != 222 {
		t.Fatalf("Load() owner_chat_id = %d, want 222", cfg.Web.OwnerChatID)
	}
}

func TestValidateWebGroupOwner(t *testing.T) {
	base := config.Default(t.TempDir())
	base.Users = []config.UserConfig{{ID: 222, Enabled: true}, {ID: 111}}
	base.Web.Listen = "127.0.0.1:28080"
	base.Web.MaxUploadSizeMB = config.DefaultMaxUploadSizeMB

	cases := []struct {
		name  string
		owner int64
		want  bool
	}{
		{name: "unset", owner: 0, want: true},
		{name: "whitelisted and enabled", owner: 222, want: true},
		{name: "whitelisted but disabled", owner: 111, want: false},
		{name: "unknown", owner: 999, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			cfg.Web.OwnerChatID = tc.owner
			err := validateGroup(&cfg, GroupWeb)
			if tc.want && err != nil {
				t.Fatalf("validateGroup() = %v, want nil", err)
			}
			if !tc.want && err == nil {
				t.Fatal("validateGroup() = nil, want an owner validation error")
			}
		})
	}
}
