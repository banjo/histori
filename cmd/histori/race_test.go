//go:build race

package main

// raceEnabled: the race detector slows the pure-Go SQLite about 20x, so
// timing bounds only hold without it.
const raceEnabled = true
