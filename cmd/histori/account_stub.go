package main

import "context"

// accountIDKey returns the record ID key derived from the account master
// key, once `histori setup` has run. Replaced in Phase 2.
func (a *app) accountIDKey(context.Context) ([]byte, bool, error) { return nil, false, nil }
