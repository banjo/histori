package main

import (
	"fmt"
	"slices"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/settings"
)

// Follow-up kinds: what saving settings may lead to.
const (
	// FollowHostTags offers the host tag change to existing sessions.
	FollowHostTags = "apply-host-tags"
	// FollowRebuild offers `ingest --rebuild` for ingest-time settings.
	FollowRebuild = "rebuild"
	// FollowRestart offers `service restart` (when the service runs):
	// the watcher reads the config once, at start.
	FollowRestart = "restart-service"
)

// Followup is one thing to offer after settings were saved.
type Followup struct {
	Kind string
	// Add and Remove are the host tag change (FollowHostTags).
	Add, Remove []string
	// Paths are the settings that call for it.
	Paths []string
}

// Message is the follow-up's question or note.
func (f Followup) Message() string {
	switch f.Kind {
	case FollowHostTags:
		return "apply the host tag change to the existing sessions from this machine?"
	case FollowRebuild:
		return fmt.Sprintf("takes effect on next ingest; run `%s ingest --rebuild` to re-apply to old sessions", brand.Name)
	case FollowRestart:
		return fmt.Sprintf("the background service reads the config at start; `%s service restart` applies the change", brand.Name)
	}
	return ""
}

// settingChange is one saved setting with its value before and after
// (nil when unset).
type settingChange struct {
	Setting  settings.Setting
	Old, New any
}

// effects lists the follow-ups of saved changes, in the order to offer
// them: host tags, rebuild, restart. Every change offers the restart.
func effects(changes []settingChange) []Followup {
	var tags, rebuild, restart *Followup
	for _, c := range changes {
		p := c.Setting.Path
		switch c.Setting.Effect {
		case settings.EffectHostTags:
			add, remove := diffTags(asStrings(c.Old), asStrings(c.New))
			if len(add)+len(remove) > 0 {
				if tags == nil {
					tags = &Followup{Kind: FollowHostTags}
				}
				tags.Add, tags.Remove = append(tags.Add, add...), append(tags.Remove, remove...)
				tags.Paths = append(tags.Paths, p)
			}
		case settings.EffectNextIngest:
			if rebuild == nil {
				rebuild = &Followup{Kind: FollowRebuild}
			}
			rebuild.Paths = append(rebuild.Paths, p)
		}
		if restart == nil {
			restart = &Followup{Kind: FollowRestart}
		}
		restart.Paths = append(restart.Paths, p)
	}
	var out []Followup
	for _, f := range []*Followup{tags, rebuild, restart} {
		if f != nil {
			out = append(out, *f)
		}
	}
	return out
}

// diffTags returns the tags in next but not prev, and in prev but not next.
func diffTags(prev, next []string) (add, remove []string) {
	for _, t := range next {
		if !slices.Contains(prev, t) {
			add = append(add, t)
		}
	}
	for _, t := range prev {
		if !slices.Contains(next, t) {
			remove = append(remove, t)
		}
	}
	return add, remove
}

func asStrings(v any) []string {
	switch v := v.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, x := range v {
			out = append(out, fmt.Sprint(x))
		}
		return out
	}
	return nil
}
