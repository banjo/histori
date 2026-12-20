//go:build race

package ingest

// raceEnabled: the race detector slows the pure-Go SQLite about 20x, so
// timing bounds only hold without it.
const raceEnabled = true
