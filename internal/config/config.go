package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

// ProviderConfig holds credentials for a standard OpenAI-compatible endpoint.
type ProviderConfig struct {
	APIKey string `mapstructure:"api_key" yaml:"api_key"`
}

// AzureProviderConfig holds credentials and endpoint info for Azure OpenAI.
type AzureProviderConfig struct {
	APIKey     string `mapstructure:"api_key"     yaml:"api_key"`
	BaseURL    string `mapstructure:"base_url"    yaml:"base_url"`
	APIVersion string `mapstructure:"api_version" yaml:"api_version"`
}

// OAuthOpenAIProviderConfig holds credentials for an OAuth2-protected
// OpenAI-compatible API endpoint. Authentication uses OAuth2 client credentials
// (any compliant token endpoint) plus an optional api-key header.
type OAuthOpenAIProviderConfig struct {
	Endpoint     string `mapstructure:"endpoint"       yaml:"endpoint"`
	APIKey       string `mapstructure:"api_key"        yaml:"api_key"`
	TokenURL     string `mapstructure:"token_url"      yaml:"token_url"`
	ClientID     string `mapstructure:"client_id"      yaml:"client_id"`
	ClientSecret string `mapstructure:"client_secret"  yaml:"client_secret"`
	Scope        string `mapstructure:"scope"          yaml:"scope"`
	APIVersion   string `mapstructure:"api_version"    yaml:"api_version"`
	// Routing controls the API path convention.
	// "azure" (default): /openai/deployments/{model}/embeddings?api-version=...
	// "openai": /v1/embeddings (standard OpenAI paths)
	Routing string `mapstructure:"routing" yaml:"routing,omitempty"`

	// TLS options — use when the endpoint uses a private/corporate CA.
	TLSInsecureSkipVerify bool   `mapstructure:"tls_insecure_skip_verify" yaml:"tls_insecure_skip_verify"`
	TLSCACertFile         string `mapstructure:"tls_ca_cert_file"         yaml:"tls_ca_cert_file,omitempty"`
}

// ProvidersConfig holds configuration for all supported LLM/embedding providers.
type ProvidersConfig struct {
	OpenAI      ProviderConfig            `mapstructure:"openai"       yaml:"openai"`
	Azure       AzureProviderConfig       `mapstructure:"azure"        yaml:"azure"`
	OAuthOpenAI OAuthOpenAIProviderConfig `mapstructure:"oauth_openai" yaml:"oauth_openai"`
}

type ConfluenceConfig struct {
	BaseURL               string `mapstructure:"base_url"                 yaml:"base_url"`
	Username              string `mapstructure:"username"                 yaml:"username"`
	APIToken              string `mapstructure:"api_token"                yaml:"api_token"`
	PAT                   string `mapstructure:"pat"                      yaml:"pat"`
	TLSInsecureSkipVerify bool   `mapstructure:"tls_insecure_skip_verify" yaml:"tls_insecure_skip_verify"`
	// APIVersion selects the Confluence REST API version: "v1" (Data Center /rest/api/)
	// or "v2" (Cloud/modern DC, /wiki/api/v2/). Defaults to "v2".
	APIVersion string `mapstructure:"api_version"              yaml:"api_version,omitempty"`
}

type DBConfig struct {
	BinaryCandidates bool   `mapstructure:"binary_candidates" yaml:"binary_candidates,omitempty"`
	Path             string `mapstructure:"path" yaml:"path"`
}

type EmbedderConfig struct {
	Dimensions int    `mapstructure:"dimensions" yaml:"dimensions,omitempty"`
	Provider   string `mapstructure:"provider" yaml:"provider"`
	Model      string `mapstructure:"model"    yaml:"model"`
}

type ChunkerConfig struct {
	ChunkSize    int `mapstructure:"chunk_size"    yaml:"chunk_size"`
	ChunkOverlap int `mapstructure:"chunk_overlap" yaml:"chunk_overlap"`
}

type VisionConfig struct {
	Enabled  bool    `mapstructure:"enabled"   yaml:"enabled"`
	Provider string  `mapstructure:"provider"  yaml:"provider"`
	Model    string  `mapstructure:"model"     yaml:"model"`
	DPI      float64 `mapstructure:"dpi"       yaml:"dpi"`
}

type SourceConfig struct {
	Type       string   `mapstructure:"type"                 yaml:"type"`
	Path       string   `mapstructure:"path,omitempty"       yaml:"path,omitempty"`
	Recursive  bool     `mapstructure:"recursive,omitempty"  yaml:"recursive,omitempty"`
	Extensions []string `mapstructure:"extensions,omitempty" yaml:"extensions,omitempty"`
	Space      string   `mapstructure:"space,omitempty"      yaml:"space,omitempty"`
	PageID     string   `mapstructure:"page_id,omitempty"    yaml:"page_id,omitempty"`
}

type Config struct {
	Workers    int              `mapstructure:"workers" yaml:"workers,omitempty"`
	Rerank     RerankConfig     `mapstructure:"rerank" yaml:"rerank,omitempty"`
	Providers  ProvidersConfig  `mapstructure:"providers"   yaml:"providers"`
	Confluence ConfluenceConfig `mapstructure:"confluence"  yaml:"confluence"`
	DB         DBConfig         `mapstructure:"db"          yaml:"db"`
	Embedder   EmbedderConfig   `mapstructure:"embedder"    yaml:"embedder"`
	Chunker    ChunkerConfig    `mapstructure:"chunker"     yaml:"chunker"`
	Vision     VisionConfig     `mapstructure:"vision"      yaml:"vision"`
	Sources    []SourceConfig   `mapstructure:"sources"     yaml:"sources"`
}

type RerankConfig struct {
	URL   string `mapstructure:"url" yaml:"url"`
	Model string `mapstructure:"model" yaml:"model"`
}

// Path returns the active configuration path. KB_CONFIG_PATH overrides the
// default ~/.kb/config.yaml location for loading and saving configuration.
func Path() string {
	if path := os.Getenv("KB_CONFIG_PATH"); path != "" {
		return expandHome(path)
	}
	return filepath.Join(mustHomeDir(), ".kb", "config.yaml")
}

func newViper() *viper.Viper {
	v := viper.New()
	v.SetDefault("workers", 2)
	v.SetDefault("embedder.provider", "openai")
	v.SetDefault("embedder.model", "text-embedding-3-large")
	v.SetDefault("chunker.chunk_size", 512)
	v.SetDefault("chunker.chunk_overlap", 50)
	v.SetDefault("db.path", filepath.Join(mustHomeDir(), ".kb", "kb.db"))
	v.SetDefault("vision.enabled", false)
	v.SetDefault("vision.provider", "openai")
	v.SetDefault("vision.model", "gpt-4o")
	v.SetDefault("vision.dpi", 150.0)
	v.SetDefault("providers.azure.api_version", "2024-02-15-preview")

	v.SetEnvPrefix("KB")
	v.BindEnv("providers.openai.api_key", "KB_OPENAI_API_KEY")       //nolint:errcheck
	v.BindEnv("providers.azure.api_key", "KB_AZURE_API_KEY")         //nolint:errcheck
	v.BindEnv("providers.azure.base_url", "KB_AZURE_BASE_URL")       //nolint:errcheck
	v.BindEnv("providers.azure.api_version", "KB_AZURE_API_VERSION") //nolint:errcheck

	v.SetDefault("providers.oauth_openai.api_version", "2024-02-15-preview")
	v.SetDefault("providers.oauth_openai.routing", "azure")

	v.BindEnv("providers.oauth_openai.endpoint", "KB_OAUTH_OPENAI_ENDPOINT")                                 //nolint:errcheck
	v.BindEnv("providers.oauth_openai.api_key", "KB_OAUTH_OPENAI_API_KEY")                                   //nolint:errcheck
	v.BindEnv("providers.oauth_openai.token_url", "KB_OAUTH_OPENAI_TOKEN_URL")                               //nolint:errcheck
	v.BindEnv("providers.oauth_openai.client_id", "KB_OAUTH_OPENAI_CLIENT_ID")                               //nolint:errcheck
	v.BindEnv("providers.oauth_openai.client_secret", "KB_OAUTH_OPENAI_CLIENT_SECRET")                       //nolint:errcheck
	v.BindEnv("providers.oauth_openai.scope", "KB_OAUTH_OPENAI_SCOPE")                                       //nolint:errcheck
	v.BindEnv("providers.oauth_openai.api_version", "KB_OAUTH_OPENAI_API_VERSION")                           //nolint:errcheck
	v.BindEnv("providers.oauth_openai.routing", "KB_OAUTH_OPENAI_ROUTING")                                   //nolint:errcheck
	v.BindEnv("providers.oauth_openai.tls_insecure_skip_verify", "KB_OAUTH_OPENAI_TLS_INSECURE_SKIP_VERIFY") //nolint:errcheck
	v.BindEnv("providers.oauth_openai.tls_ca_cert_file", "KB_OAUTH_OPENAI_TLS_CA_CERT_FILE")                 //nolint:errcheck

	v.BindEnv("confluence.api_token", "KB_CONFLUENCE_API_TOKEN")                               //nolint:errcheck
	v.BindEnv("confluence.pat", "KB_CONFLUENCE_PAT")                                           //nolint:errcheck
	v.BindEnv("confluence.tls_insecure_skip_verify", "KB_CONFLUENCE_TLS_INSECURE_SKIP_VERIFY") //nolint:errcheck
	v.BindEnv("db.path", "KB_DB_PATH")                                                         //nolint:errcheck

	return v
}

// expandHome replaces a leading ~/ with the current user's home directory.
func expandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

func mustHomeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

// Load reads config from Path with env-var overrides.
func Load() (*Config, error) {
	return LoadFrom(Path())
}

// LoadFrom reads config from the given file path with env-var overrides.
func LoadFrom(path string) (*Config, error) {
	v := newViper()
	v.SetConfigFile(path)

	if err := v.ReadInConfig(); err != nil {
		if !os.IsNotExist(err) {
			// File exists but couldn't be read
			if _, statErr := os.Stat(path); statErr == nil {
				return nil, err
			}
			// File doesn't exist — use defaults + env vars only
		}
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, err
	}
	cfg.DB.Path = expandHome(cfg.DB.Path)
	if cfg.Embedder.Model == "" {
		cfg.Embedder.Model = "text-embedding-3-large"
	}
	if cfg.Workers < 1 || cfg.Workers > 32 || cfg.Embedder.Dimensions < 0 || cfg.Embedder.Dimensions > 8192 || cfg.DB.Path == "" {
		return nil, fmt.Errorf("check db.path, embedder.model, dimensions (0-8192) and workers (1-32)")
	}
	if cfg.Chunker.ChunkSize < 8 || cfg.Chunker.ChunkSize > 2048 || cfg.Chunker.ChunkOverlap < 0 || cfg.Chunker.ChunkOverlap >= cfg.Chunker.ChunkSize {
		return nil, fmt.Errorf("chunk_size must be 8-2048 and overlap between 0 and chunk_size-1")
	}
	if cfg.Vision.Enabled && (cfg.Vision.DPI < 36 || cfg.Vision.DPI > 300) {
		return nil, fmt.Errorf("vision.dpi must be 36-300")
	}
	for i := range cfg.Sources {
		cfg.Sources[i].Path = expandHome(cfg.Sources[i].Path)
	}
	return &cfg, nil
}

// InitDefault writes a default config file to Path.
func InitDefault() error {
	path := Path()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		return nil // already exists
	}
	content := `# kb configuration

providers:
  openai:
    api_key: ""  # or set KB_OPENAI_API_KEY env var

  azure:         # optional — only fill in if using Azure OpenAI
    api_key: ""  # or set KB_AZURE_API_KEY env var
    base_url: "" # e.g. https://my-resource.openai.azure.com/
    api_version: "2024-02-15-preview"  # or set KB_AZURE_API_VERSION

  oauth_openai:   # optional — OAuth2-protected OpenAI-compatible endpoint
    endpoint: ""       # e.g. https://api.my-gateway.example.com  (KB_OAUTH_OPENAI_ENDPOINT)
    api_key: ""        # KB_OAUTH_OPENAI_API_KEY (optional — sent as api-key header)
    token_url: ""      # OAuth2 token endpoint  (KB_OAUTH_OPENAI_TOKEN_URL)
    client_id: ""      # KB_OAUTH_OPENAI_CLIENT_ID
    client_secret: ""  # KB_OAUTH_OPENAI_CLIENT_SECRET
    scope: ""          # e.g. api://your-app-id/.default  (KB_OAUTH_OPENAI_SCOPE)
    api_version: "2024-02-15-preview"  # KB_OAUTH_OPENAI_API_VERSION
    routing: "azure"   # "azure" (deployment paths) or "openai" (standard /v1 paths)  (KB_OAUTH_OPENAI_ROUTING)
    # tls_insecure_skip_verify: false
    # tls_ca_cert_file: ""             # path to PEM CA cert  (KB_OAUTH_OPENAI_TLS_CA_CERT_FILE)

confluence:
  base_url: ""
  username: ""       # Cloud: Confluence username/email
  api_token: ""      # Cloud: API token (or KB_CONFLUENCE_API_TOKEN)
  pat: ""            # Data Center: Personal Access Token (or KB_CONFLUENCE_PAT)

db:
  path: ~/.kb/kb.db  # or set KB_DB_PATH env var
  binary_candidates: false # opt-in approximate shortlist, then exact cosine

workers: 2

embedder:
  provider: openai   # "openai" | "azure" | "oauth_openai"
  model: text-embedding-3-large
  # dimensions: 1024 # only for a new index and supported providers

# rerank: {url: https://example.com/v2/rerank, model: my-model}

chunker:
  chunk_size: 512
  chunk_overlap: 50

vision:
  enabled: false     # true to describe PDF images via Vision model
  provider: openai   # "openai" | "azure"
  model: gpt-4o      # for Azure: use the deployment name
  dpi: 150

# sources are auto-registered when you run: kb ingest file <path> / kb ingest confluence --space <KEY>
sources: []
`
	return os.WriteFile(path, []byte(content), 0600)
}

// Save writes the config back to disk using yaml tags for correct key names.
func Save(cfg *Config) error {
	path := Path()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	b, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	return writeAtomic(path, b)
}

// SaveSources changes only the on-disk source list, never persisting env overrides.
func SaveSources(sources []SourceConfig) error {
	path := Path()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var root yaml.Node
	if len(raw) > 0 {
		if err := yaml.Unmarshal(raw, &root); err != nil {
			return err
		}
	}
	if len(root.Content) == 0 {
		root.Content = []*yaml.Node{{Kind: yaml.MappingNode}}
	}
	m := root.Content[0]
	if m.Kind != yaml.MappingNode {
		return fmt.Errorf("expected YAML mapping")
	}
	var value yaml.Node
	if err := value.Encode(sources); err != nil {
		return err
	}
	for i := 0; i < len(m.Content); i += 2 {
		if m.Content[i].Value == "sources" {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			break
		}
	}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "sources"}, &value)
	b, err := yaml.Marshal(m)
	if err != nil {
		return err
	}
	return writeAtomic(path, b)
}
func writeAtomic(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".kb-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
