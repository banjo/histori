// Package wizard holds the forms and views of `histori init`: the config
// questions, yes/no steps and the recovery key screen.
package wizard

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/huh/v2"

	"github.com/banjo/histori/internal/adapters"
	"github.com/banjo/histori/internal/model"
)

// Detected is what init found on this machine, by adapter name.
type Detected map[string]bool

// Answers are the config questions' answers.
type Answers struct {
	HostName      string
	Adapters      []string
	HermesSources []string
	IncludeCron   bool
	// Tags is the host tags, space- or comma-separated.
	Tags string
}

// TagList parses Tags.
func (a Answers) TagList() ([]string, error) {
	return model.NormalizeTags(strings.Fields(strings.ReplaceAll(a.Tags, ",", " ")))
}

// BasicsForm asks for the host name and the agents to index.
func BasicsForm(ans *Answers, det Detected) *huh.Form {
	found := func(ok bool) string {
		if ok {
			return "found"
		}
		return "not found"
	}
	var opts []huh.Option[string]
	for _, n := range adapters.Names() {
		opts = append(opts, huh.NewOption(adapters.Label(n)+" ("+found(det[n])+")", n).Selected(slices.Contains(ans.Adapters, n)))
	}
	return huh.NewForm(huh.NewGroup(
		huh.NewInput().Title("Name of this machine").Description("shown on its sessions on every machine").
			Value(&ans.HostName).Validate(func(s string) error {
			if strings.TrimSpace(s) == "" {
				return fmt.Errorf("a name is needed")
			}
			return nil
		}),
		huh.NewMultiSelect[string]().Title("Which agents should be indexed?").
			Options(opts...).Value(&ans.Adapters),
	))
}

// HermesForm asks for the Hermes sources and cron (only asked when
// Hermes is indexed). sources are the sources to offer.
func HermesForm(ans *Answers, sources []string) *huh.Form {
	var opts []huh.Option[string]
	for _, s := range sources {
		opts = append(opts, huh.NewOption(s, s).Selected(slices.Contains(ans.HermesSources, s)))
	}
	return huh.NewForm(huh.NewGroup(
		huh.NewMultiSelect[string]().Title("Hermes sources to index").Options(opts...).Value(&ans.HermesSources),
		huh.NewConfirm().Title("Also index Hermes cron sessions?").Value(&ans.IncludeCron),
	))
}

// TagsForm asks for the host tags.
func TagsForm(ans *Answers) *huh.Form {
	return huh.NewForm(huh.NewGroup(
		huh.NewInput().Title("Tags for every session from this machine (optional)").
			Description("e.g. work laptop; separate with spaces").Value(&ans.Tags).
			Validate(func(s string) error {
				_, err := Answers{Tags: s}.TagList()
				return err
			}),
	))
}

// ConfigForms are the config questions in order; the Hermes step is
// skipped when Hermes is not indexed.
func ConfigForms(ans *Answers, det Detected, sources []string) []func() *huh.Form {
	return []func() *huh.Form{
		func() *huh.Form { return BasicsForm(ans, det) },
		func() *huh.Form {
			if !slices.Contains(ans.Adapters, "hermes") {
				return nil
			}
			return HermesForm(ans, sources)
		},
		func() *huh.Form { return TagsForm(ans) },
	}
}

// Confirm is a yes/no question.
func Confirm(title, desc string, v *bool) *huh.Form {
	return huh.NewForm(huh.NewGroup(huh.NewConfirm().Title(title).Description(desc).Value(v)))
}

// Ask is a one-line question.
func Ask(title string, v *string, validate func(string) error) *huh.Form {
	in := huh.NewInput().Title(title).Value(v)
	if validate != nil {
		in = in.Validate(validate)
	}
	return huh.NewForm(huh.NewGroup(in))
}

// Sync setup choices.
const (
	SetupNew      = "new"
	SetupCode     = "code"
	SetupRecovery = "recovery"
	SetupLater    = "later"
)

// SetupChoice asks how this machine gets the account key.
func SetupChoice(v *string) *huh.Form {
	return huh.NewForm(huh.NewGroup(huh.NewSelect[string]().Title("How should this machine get the account key?").
		Options(huh.NewOption("This is my first machine: create a new key", SetupNew),
			huh.NewOption("I have a pairing code from `device add`", SetupCode),
			huh.NewOption("Type my 24-word recovery key", SetupRecovery),
			huh.NewOption("Later", SetupLater)).Value(v)))
}
