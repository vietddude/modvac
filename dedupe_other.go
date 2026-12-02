//go:build !darwin && !linux

package main

import "errors"

func dedupe(c *cache, dryRun, verbose bool) error {
	return errors.New("dedupe is only supported on macOS and Linux")
}
