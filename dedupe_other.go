//go:build !darwin && !linux

package main

func dedupe(root string, dry, verbose, onlyNew bool) {
	die("dedupe needs macOS or Linux")
}

func stats(root string) {
	die("stats needs macOS or Linux")
}

func lock(root string) (func(), bool) { return func() {}, true }
