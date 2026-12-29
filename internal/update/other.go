//go:build !windows

package update

import (
	"context"
	"errors"
	"os"
)

func Start(ctx context.Context, stop context.CancelFunc, exe, version, ready string, skip bool) error {
	if !skip {
		go checkForUpdate(ctx, version, latestReleaseURL, os.Stdout)
	}
	return nil
}

func Install(string, string, []string) error {
	return errors.New("仅 Windows 支持自动更新")
}
