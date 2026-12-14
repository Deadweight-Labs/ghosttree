//go:build race

package server

// The race detector slows the code by a factor the time budgets do not allow for.
const raceEnabled = true
