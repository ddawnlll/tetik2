package marketdata

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// archiveConfig mirrors config/archive.toml after validation.
type archiveConfig struct {
	dbPath           string
	cellMS           int64
	maxSymbols       int
	weightPercent    int
	maxDiskMiB       int64
	requestTimeoutMS int64
	retryAttempts    int
	retryBaseMS      int64
	retryMaxMS       int64
}

type rawArchive struct {
	DBPath           *string `toml:"db_path"`
	CellMS           *int64  `toml:"cell_ms"`
	MaxSymbols       *int64  `toml:"max_symbols"`
	WeightPercent    *int64  `toml:"weight_percent"`
	MaxDiskMiB       *int64  `toml:"max_disk_mib"`
	RequestTimeoutMS *int64  `toml:"request_timeout_ms"`
	RetryAttempts    *int64  `toml:"retry_attempts"`
	RetryBaseMS      *int64  `toml:"retry_base_ms"`
	RetryMaxMS       *int64  `toml:"retry_max_ms"`
}

func decodeConfig(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	decoder := toml.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func loadArchiveConfig(directory string) (*archiveConfig, error) {
	path := filepath.Join(directory, "archive.toml")
	var raw rawArchive
	if err := decodeConfig(path, &raw); err != nil {
		return nil, err
	}
	if raw.DBPath == nil {
		return nil, fmt.Errorf("%s: missing db_path", path)
	}
	if raw.CellMS == nil {
		return nil, fmt.Errorf("%s: missing cell_ms", path)
	}
	if raw.MaxSymbols == nil {
		return nil, fmt.Errorf("%s: missing max_symbols", path)
	}
	if raw.WeightPercent == nil {
		return nil, fmt.Errorf("%s: missing weight_percent", path)
	}
	if raw.MaxDiskMiB == nil {
		return nil, fmt.Errorf("%s: missing max_disk_mib", path)
	}
	if raw.RequestTimeoutMS == nil {
		return nil, fmt.Errorf("%s: missing request_timeout_ms", path)
	}
	if raw.RetryAttempts == nil {
		return nil, fmt.Errorf("%s: missing retry_attempts", path)
	}
	if raw.RetryBaseMS == nil {
		return nil, fmt.Errorf("%s: missing retry_base_ms", path)
	}
	if raw.RetryMaxMS == nil {
		return nil, fmt.Errorf("%s: missing retry_max_ms", path)
	}
	cfg := &archiveConfig{
		dbPath:           *raw.DBPath,
		cellMS:           *raw.CellMS,
		maxSymbols:       int(*raw.MaxSymbols),
		weightPercent:    int(*raw.WeightPercent),
		maxDiskMiB:       *raw.MaxDiskMiB,
		requestTimeoutMS: *raw.RequestTimeoutMS,
		retryAttempts:    int(*raw.RetryAttempts),
		retryBaseMS:      *raw.RetryBaseMS,
		retryMaxMS:       *raw.RetryMaxMS,
	}
	if err := validateArchiveConfig(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

func validateArchiveConfig(cfg *archiveConfig) error {
	if cfg.cellMS != archiveCellMS {
		return fmt.Errorf("cell_ms must be %d in V01, got %d", archiveCellMS, cfg.cellMS)
	}
	if strings.TrimSpace(cfg.dbPath) == "" {
		return fmt.Errorf("db_path is empty")
	}
	if filepath.IsAbs(cfg.dbPath) {
		return fmt.Errorf("db_path must stay inside the working directory")
	}
	if cfg.maxSymbols <= 0 || cfg.maxSymbols > 500 {
		return fmt.Errorf("max_symbols must be 1..=500, got %d", cfg.maxSymbols)
	}
	if cfg.weightPercent <= 0 || cfg.weightPercent > 90 {
		return fmt.Errorf("weight_percent must be 1..=90, got %d", cfg.weightPercent)
	}
	if cfg.maxDiskMiB <= 0 {
		return fmt.Errorf("max_disk_mib must be positive")
	}
	if cfg.requestTimeoutMS < 1_000 {
		return fmt.Errorf("request_timeout_ms must be at least 1000")
	}
	if cfg.retryAttempts <= 0 {
		return fmt.Errorf("retry_attempts must be positive")
	}
	if cfg.retryMaxMS < cfg.retryBaseMS {
		return fmt.Errorf("retry_max_ms must not be below retry_base_ms")
	}
	return nil
}

func (cfg *archiveConfig) maxDiskBytes() int64 {
	return cfg.maxDiskMiB * 1024 * 1024
}

func (cfg *archiveConfig) weightBudget(exchangeLimit int) int {
	share := exchangeLimit * cfg.weightPercent / 100
	if share < 1 {
		return 1
	}
	return share
}

func (cfg *archiveConfig) retryPolicy() retryPolicy {
	return retryPolicy{
		attempts: cfg.retryAttempts,
		baseMS:   cfg.retryBaseMS,
		maxMS:    cfg.retryMaxMS,
		jitter:   true,
	}
}

// labelConfig is the [label] table of dataset.toml.
type labelConfig struct {
	upBP  int64
	bigBP int64
}

// datasetConfig mirrors config/dataset.toml after validation.
type datasetConfig struct {
	dbPath             string
	rawDir             string
	baseURL            string
	quote              string
	maxDiskMiB         int64
	maxUncompressedMiB int64
	requestTimeoutMS   int64
	retryAttempts      int
	retryBaseMS        int64
	retryMaxMS         int64
	label              labelConfig
}

type rawLabel struct {
	UpBP  *int64 `toml:"up_bp"`
	BigBP *int64 `toml:"big_bp"`
}

type rawDataset struct {
	DBPath             *string   `toml:"db_path"`
	RawDir             *string   `toml:"raw_dir"`
	BaseURL            *string   `toml:"base_url"`
	Quote              *string   `toml:"quote"`
	MaxDiskMiB         *int64    `toml:"max_disk_mib"`
	MaxUncompressedMiB *int64    `toml:"max_uncompressed_mib"`
	RequestTimeoutMS   *int64    `toml:"request_timeout_ms"`
	RetryAttempts      *int64    `toml:"retry_attempts"`
	RetryBaseMS        *int64    `toml:"retry_base_ms"`
	RetryMaxMS         *int64    `toml:"retry_max_ms"`
	Label              *rawLabel `toml:"label"`
}

func loadDatasetConfig(directory string) (*datasetConfig, error) {
	path := filepath.Join(directory, "dataset.toml")
	var raw rawDataset
	if err := decodeConfig(path, &raw); err != nil {
		return nil, err
	}
	required := []struct {
		name  string
		value any
	}{
		{"db_path", raw.DBPath},
		{"raw_dir", raw.RawDir},
		{"base_url", raw.BaseURL},
		{"quote", raw.Quote},
		{"max_disk_mib", raw.MaxDiskMiB},
		{"max_uncompressed_mib", raw.MaxUncompressedMiB},
		{"request_timeout_ms", raw.RequestTimeoutMS},
		{"retry_attempts", raw.RetryAttempts},
		{"retry_base_ms", raw.RetryBaseMS},
		{"retry_max_ms", raw.RetryMaxMS},
		{"label", raw.Label},
	}
	for _, field := range required {
		if isNilPointer(field.value) {
			return nil, fmt.Errorf("%s: missing %s", path, field.name)
		}
	}
	if raw.Label.UpBP == nil {
		return nil, fmt.Errorf("%s: missing label.up_bp", path)
	}
	if raw.Label.BigBP == nil {
		return nil, fmt.Errorf("%s: missing label.big_bp", path)
	}
	cfg := &datasetConfig{
		dbPath:             *raw.DBPath,
		rawDir:             *raw.RawDir,
		baseURL:            strings.TrimRight(*raw.BaseURL, "/"),
		quote:              *raw.Quote,
		maxDiskMiB:         *raw.MaxDiskMiB,
		maxUncompressedMiB: *raw.MaxUncompressedMiB,
		requestTimeoutMS:   *raw.RequestTimeoutMS,
		retryAttempts:      int(*raw.RetryAttempts),
		retryBaseMS:        *raw.RetryBaseMS,
		retryMaxMS:         *raw.RetryMaxMS,
		label:              labelConfig{upBP: *raw.Label.UpBP, bigBP: *raw.Label.BigBP},
	}
	if err := validateDatasetConfig(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// isNilPointer reports whether a required decoded field was absent.
func isNilPointer(value any) bool {
	switch typed := value.(type) {
	case *string:
		return typed == nil
	case *int64:
		return typed == nil
	case *rawLabel:
		return typed == nil
	default:
		return false
	}
}

func validateDatasetConfig(cfg *datasetConfig) error {
	if err := relativePath("db_path", cfg.dbPath); err != nil {
		return err
	}
	if err := relativePath("raw_dir", cfg.rawDir); err != nil {
		return err
	}
	if strings.TrimSpace(cfg.baseURL) == "" || !strings.HasPrefix(cfg.baseURL, "https://") {
		return fmt.Errorf("base_url must be an https URL")
	}
	if !uppercaseAsset(cfg.quote) {
		return fmt.Errorf("quote must be an uppercase asset such as USDT")
	}
	if cfg.maxDiskMiB < 64 {
		return fmt.Errorf("max_disk_mib must be at least 64")
	}
	if cfg.maxUncompressedMiB <= 0 || cfg.maxUncompressedMiB > 4096 {
		return fmt.Errorf("max_uncompressed_mib must be in 1..=4096")
	}
	if cfg.label.upBP <= 0 || cfg.label.bigBP <= cfg.label.upBP {
		return fmt.Errorf("label thresholds need 0 < up_bp < big_bp")
	}
	if cfg.label.bigBP > 100_000 {
		return fmt.Errorf("label big_bp must be at most 100000 (1000%%)")
	}
	if cfg.requestTimeoutMS <= 0 {
		return fmt.Errorf("request_timeout_ms must be positive")
	}
	if cfg.retryAttempts <= 0 || cfg.retryBaseMS > cfg.retryMaxMS {
		return fmt.Errorf("retry_attempts must be at least 1 and retry_base_ms at most retry_max_ms")
	}
	return nil
}

func uppercaseAsset(text string) bool {
	if text == "" {
		return false
	}
	for index := 0; index < len(text); index++ {
		if text[index] < 'A' || text[index] > 'Z' {
			return false
		}
	}
	return true
}

func relativePath(name, text string) error {
	if strings.TrimSpace(text) == "" || filepath.IsAbs(text) {
		return fmt.Errorf("%s must stay inside the working directory", name)
	}
	for _, part := range strings.Split(filepath.ToSlash(text), "/") {
		if part == ".." {
			return fmt.Errorf("%s must not contain ..", name)
		}
	}
	return nil
}

func (cfg *datasetConfig) retryPolicy() retryPolicy {
	return retryPolicy{
		attempts: cfg.retryAttempts,
		baseMS:   cfg.retryBaseMS,
		maxMS:    cfg.retryMaxMS,
		jitter:   true,
	}
}

func (cfg *datasetConfig) maxDiskBytes() int64 {
	return cfg.maxDiskMiB * 1024 * 1024
}

func (cfg *datasetConfig) maxUncompressedBytes() int64 {
	return cfg.maxUncompressedMiB * 1024 * 1024
}
