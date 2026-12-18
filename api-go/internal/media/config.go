package media

import (
	"fmt"
	"strconv"
	"strings"
)

// Config is read from the environment by cmd/admin. There are no defaults that point at a real bucket or directory:
// every location must be set. String redacts the secret.
type Config struct {
	Driver          string // "local" or "s3"
	BaseURL         string // public prefix of cover URLs
	LocalPublicDir  string
	LocalPrivateDir string
	S3              S3Config
}

// ConfigFromEnv reads the media variables through getenv. Errors name the variable, never its value.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	cfg := Config{
		Driver:          strings.TrimSpace(getenv("MEDIA_DRIVER")),
		BaseURL:         strings.TrimSpace(getenv("MEDIA_BASE_URL")),
		LocalPublicDir:  strings.TrimSpace(getenv("MEDIA_LOCAL_PUBLIC_DIR")),
		LocalPrivateDir: strings.TrimSpace(getenv("MEDIA_LOCAL_PRIVATE_DIR")),
		S3: S3Config{
			Endpoint:      strings.TrimSpace(getenv("MEDIA_S3_ENDPOINT")),
			Region:        strings.TrimSpace(getenv("MEDIA_S3_REGION")),
			PublicBucket:  strings.TrimSpace(getenv("MEDIA_S3_PUBLIC_BUCKET")),
			PrivateBucket: strings.TrimSpace(getenv("MEDIA_S3_PRIVATE_BUCKET")),
			AccessKey:     getenv("MEDIA_S3_ACCESS_KEY"),
			SecretKey:     getenv("MEDIA_S3_SECRET_KEY"),
		},
	}
	if cfg.BaseURL == "" {
		return Config{}, fmt.Errorf("MEDIA_BASE_URL is not set")
	}
	if v := getenv("MEDIA_S3_PATH_STYLE"); v != "" {
		style, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("MEDIA_S3_PATH_STYLE must be true or false")
		}
		cfg.S3.PathStyle = style
	}
	switch cfg.Driver {
	case "local":
		if cfg.LocalPublicDir == "" || cfg.LocalPrivateDir == "" {
			return Config{}, fmt.Errorf("MEDIA_LOCAL_PUBLIC_DIR and MEDIA_LOCAL_PRIVATE_DIR are required for the local driver")
		}
	case "s3":
		if cfg.S3.Region == "" || cfg.S3.PublicBucket == "" || cfg.S3.PrivateBucket == "" ||
			cfg.S3.AccessKey == "" || cfg.S3.SecretKey == "" {
			return Config{}, fmt.Errorf("MEDIA_S3_REGION, MEDIA_S3_PUBLIC_BUCKET, MEDIA_S3_PRIVATE_BUCKET, MEDIA_S3_ACCESS_KEY and MEDIA_S3_SECRET_KEY are required for the s3 driver")
		}
	default:
		return Config{}, fmt.Errorf("MEDIA_DRIVER must be local or s3")
	}
	return cfg, nil
}

// Open builds the store and the service. It makes no network call.
func (c Config) Open() (*Service, error) {
	var store Store
	var err error
	switch c.Driver {
	case "local":
		store, err = NewLocalStore(c.LocalPublicDir, c.LocalPrivateDir)
	case "s3":
		store, err = NewS3Store(c.S3)
	default:
		err = fmt.Errorf("MEDIA_DRIVER must be local or s3")
	}
	if err != nil {
		return nil, err
	}
	return NewService(store, c.BaseURL, DefaultConcurrency)
}

// String hides the secret so the config can be logged safely.
func (c Config) String() string {
	return fmt.Sprintf("media{driver=%s base=%s}", c.Driver, c.BaseURL)
}
