//go:build !race

package main

// raceEnabled 为 false：非 `-race` 构建。见 raceflag_race_test.go。
const raceEnabled = false
