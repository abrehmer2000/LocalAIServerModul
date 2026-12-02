//go:build !linux && !darwin

package main

import "errors"

func runElevated(string, []string) ([]byte, error) { return nil, errors.New("elevation_unsupported") }

func startRoleService(string) {}
