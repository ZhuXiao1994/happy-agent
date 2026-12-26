//go:build !windows

package main

func detectProcessIntegrity() (bool, string) {
	return false, ""
}
