package cmd

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/user/kb/internal/config"
	"github.com/user/kb/internal/store"
)

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show knowledge base statistics",
	RunE:  runStatus,
}

func openStore() (store.Store, error) {
	return store.OpenWithOptions(cfg.DB.Path, cfg.Embedder.Dimensions, cfg.Embedder.Provider+":"+cfg.Embedder.Model, cfg.DB.BinaryCandidates)
}

func runStatus(cmd *cobra.Command, args []string) error {
	st, err := openStore()
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()

	stats, err := st.Stats(context.Background())
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(stats, "", "  ")
	fmt.Println(string(b))
	return nil
}

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Manage configuration",
}

var configInitCmd = &cobra.Command{
	Use:   "init",
	Short: "Create default config file (or use KB_CONFIG_PATH)",
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := config.InitDefault(); err != nil {
			return err
		}
		fmt.Printf("Config created at %s\n", config.Path())
		return nil
	},
}

func init() {
	rootCmd.AddCommand(&cobra.Command{Use: "doctor", Short: "Check SQLite and index consistency", RunE: func(cmd *cobra.Command, _ []string) error {
		st, err := openStore()
		if err != nil {
			return err
		}
		defer st.Close()
		if err := st.Check(cmd.Context()); err != nil {
			return err
		}
		fmt.Println("SQLite and index counts OK")
		return nil
	}})
	configCmd.AddCommand(configInitCmd)
}
