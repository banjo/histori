package main

import (
	"context"
	"path/filepath"
	"time"

	"github.com/banjo/histori/internal/status"
	"github.com/banjo/histori/internal/upgrade"
)

// upgradeHintTimeout bounds the release check status makes.
const upgradeHintTimeout = 2 * time.Second

// installInfo is this binary's resolved path, install kind and version.
func installInfo() (path string, kind upgrade.Kind) {
	if exe, err := upgradeExecutable(); err == nil {
		if abs, err := filepath.Abs(exe); err == nil {
			path = abs
			if r, err := filepath.EvalSymlinks(abs); err == nil {
				path = r
			}
		}
	}
	ld, mod := buildVersion()
	return path, upgrade.Classify(path, ld, mod)
}

// upgradeCachePath is the release-check cache in the data dir ("" when
// the config cannot be loaded).
func (a *app) upgradeCachePath() string {
	dir, err := a.dataDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, upgrade.CacheFile)
}

// saveUpgradeCheck records a release check (by status or upgrade). The
// cache file is written only if the data dir exists; the result is also
// kept for the rest of this invocation, so the dashboard does not ask
// again every refresh on a machine without a data dir.
func (a *app) saveUpgradeCheck(prev upgrade.Cache, latest upgrade.Version, err error) upgrade.Cache {
	c := prev.Checked(upgradeNow(), latest, err)
	a.upgradeCheck = &c
	if p := a.upgradeCachePath(); p != "" {
		_ = c.Save(p)
	}
	return c
}

// upgradeHint is status's Deps.Upgrade: nil when upgrade.notify is off or
// for a development build, so neither the cache nor the network is
// touched then.
func (a *app) upgradeHint() func(ctx context.Context, offline bool) *status.Upgrade {
	cfg, err := a.config()
	if err != nil || !cfg.Upgrade.NotifyOn() {
		return nil
	}
	_, kind := installInfo()
	cur, err := upgrade.ParseVersion(shownVersion())
	if kind == upgrade.KindDev || err != nil {
		return nil
	}
	return func(ctx context.Context, offline bool) *status.Upgrade {
		c, ok := a.loadUpgradeCheck()
		if !offline && (!ok || c.Stale(upgradeNow())) {
			cctx, cancel := context.WithTimeout(ctx, upgradeHintTimeout)
			v, err := upgradeSource().Latest(cctx)
			cancel()
			c, ok = a.saveUpgradeCheck(c, v, err), true
		}
		if !ok || c.Latest == "" {
			return nil
		}
		latest, err := upgrade.ParseVersion(c.Latest)
		if err != nil {
			return nil
		}
		at := c.CheckedAt
		return &status.Upgrade{Current: cur.String(), Latest: latest.String(), Available: cur.Less(latest),
			CheckedAt: &at, Command: kind.Command()}
	}
}

// loadUpgradeCheck is this invocation's last check, else the cache file.
func (a *app) loadUpgradeCheck() (upgrade.Cache, bool) {
	if a.upgradeCheck != nil {
		return *a.upgradeCheck, true
	}
	p := a.upgradeCachePath()
	if p == "" {
		return upgrade.Cache{}, false
	}
	return upgrade.LoadCache(p)
}
