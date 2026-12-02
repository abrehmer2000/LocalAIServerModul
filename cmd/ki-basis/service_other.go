//go:build !windows && !linux && !darwin

package main

import "errors"

func runService(o serviceOptions) error { return runInConsole(o) }

func installService(serviceOptions) error {
	return errors.New("services are not supported on this platform")
}

func uninstallService(serviceOptions) error {
	return errors.New("services are not supported on this platform")
}
