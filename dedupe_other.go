//go:build !darwin && !linux

package main

func dedupe(c *cache, dry, verbose bool) {
	die("dedupe needs macOS or Linux")
}
