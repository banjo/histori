package model

import (
	"reflect"
	"testing"
)

func TestSetMeta(t *testing.T) {
	m := map[string]string{}
	SetMeta(m, MetaGitBranch, "")
	SetMeta(m, MetaProvider, "anthropic")
	SetCount(m, MetaTokensIn, 0)
	SetCount(m, MetaTokensOut, -3)
	SetCount(m, MetaToolCalls, 42)
	SetCost(m, MetaCostUSD, 1.23)
	SetCost(m, "zero", 0)
	SetCost(m, "tiny", 1e-9)
	SetCost(m, "whole", 2)
	SetFlag(m, MetaArchived, false)
	SetFlag(m, MetaCostEstimated, true)
	want := map[string]string{MetaProvider: "anthropic", MetaToolCalls: "42", MetaCostUSD: "1.23",
		"whole": "2", MetaCostEstimated: "1"}
	if !reflect.DeepEqual(m, want) {
		t.Fatalf("got %v, want %v", m, want)
	}
	// A session with no data keeps its hash: nothing was written.
	empty := map[string]string{}
	SetMeta(empty, MetaAgent, "")
	SetCount(empty, MetaTokensIn, 0)
	SetCost(empty, MetaCostUSD, 0)
	if len(empty) != 0 {
		t.Fatalf("empty values written: %v", empty)
	}
	if MetaHash(Session{Meta: empty}) != MetaHash(Session{}) {
		t.Fatal("empty meta changed the hash")
	}
}
