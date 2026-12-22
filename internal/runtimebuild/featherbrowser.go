package runtimebuild

import (
	"path/filepath"

	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/tools"
)

// newFeatherBrowserTools builds the embedded FeatherBrowser runtime for one
// FeatherAgent runtime. State lives under the FeatherAgent application data
// directory by default and is isolated from a standalone FeatherBrowser
// installation.
func newFeatherBrowserTools(cfg config.Config, workDir string) (*tools.FeatherBrowserTools, error) {
	appData, err := config.UserConfigDir()
	if err != nil {
		return nil, err
	}
	base := filepath.Join(appData, "featheragent", "featherbrowser")
	cacheDir := cfg.Web.CacheDir
	if cacheDir == "" {
		cacheDir = filepath.Join(base, "cache")
	} else if !filepath.IsAbs(cacheDir) {
		cacheDir = filepath.Join(workDir, cacheDir)
	}
	cacheMode := "auto"
	switch cfg.Web.CacheMode {
	case "private":
		cacheMode = "private"
	case "stateless":
		cacheMode = "stateless"
	case "", "persistent":
		cacheMode = "auto"
	}
	opts := tools.FeatherBrowserOptions{
		DataDir:      base,
		CacheDir:     cacheDir,
		CacheMode:    cacheMode,
		Engine:       cfg.Web.Engine,
		Executable:   cfg.Web.BrowserExecutable,
		Offline:      cfg.Web.Offline,
		AllowPrivate: cfg.Web.AllowPrivateNetwork,
		Timeout:      cfg.WebTimeout(),
		CacheTTL:     cfg.WebCacheTTL(),
		MaxChars:     cfg.Web.MaxChars,
	}
	return tools.NewFeatherBrowserTools(opts)
}
