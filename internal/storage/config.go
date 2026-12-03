package storage

import (
	"fmt"
	"strings"
)

// Config selects and configures a Store backend ("local", "s3", "minio", or "oss").
type Config struct {
	Backend  string // local | s3 | minio | oss
	LocalDir string
	S3       S3Config
}

// NewFromConfig constructs a configured Store implementation.
func NewFromConfig(cfg Config) (Store, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Backend)) {
	case "", "local":
		return NewLocalStore(cfg.LocalDir)
	case "s3":
		return NewS3Store(cfg.S3)
	case "minio":
		return NewMinIOStore(cfg.S3)
	case "oss":
		return NewOSSStore(cfg.S3)
	default:
		return nil, fmt.Errorf("storage: unsupported backend %q (want local|s3|minio|oss)", cfg.Backend)
	}
}
