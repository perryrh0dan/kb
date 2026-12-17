package cmd

import (
	"testing"

	"github.com/user/kb/internal/config"
)

func TestPageRegistration(t *testing.T) {
	t.Setenv("KB_CONFIG_PATH", t.TempDir()+"/kb.yaml")
	old := cfg
	defer func() { cfg = old }()
	cfg = &config.Config{}
	for _, id := range []string{"1", "12", "1", ""} {
		if err := registerSource(config.SourceConfig{Type: "confluence", Space: "ENG", PageID: id}); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Sources) != 3 || loaded.Sources[1].PageID != "12" {
		t.Fatalf("sources: %+v", cfg.Sources)
	}
}
