package main

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
)

// Help groups of the top-level commands, in the order --help lists them.
const (
	groupSearch      = "search"
	groupSync        = "sync"
	groupSetup       = "setup"
	groupMaintenance = "maintenance"
)

var helpGroups = []*cobra.Group{
	{ID: groupSearch, Title: "Search:"},
	{ID: groupSync, Title: "Sync:"},
	{ID: groupSetup, Title: "Setup:"},
	{ID: groupMaintenance, Title: "Maintenance:"},
}

// commandGroup assigns each top-level command to a help group. A command
// missing here fails TestHelpTree.
var commandGroup = map[string]string{
	"browse":     groupSearch,
	"list":       groupSearch,
	"search":     groupSearch,
	"show":       groupSearch,
	"resume":     groupSearch,
	"tag":        groupSearch,
	"mcp":        groupSearch,
	"sync":       groupSync,
	"watch":      groupSync,
	"login":      groupSync,
	"logout":     groupSync,
	"setup":      groupSync,
	"device":     groupSync,
	"devices":    groupSync,
	"status":     groupSync,
	"init":       groupSetup,
	"config":     groupSetup,
	"settings":   groupSetup,
	"host":       groupSetup,
	"service":    groupSetup,
	"ingest":     groupMaintenance,
	"forget":     groupMaintenance,
	"stats":      groupMaintenance,
	"tools":      groupMaintenance,
	"serve":      groupMaintenance,
	"version":    groupMaintenance,
	"man":        groupMaintenance,
	"commands":   groupMaintenance,
	"upgrade":    groupMaintenance,
	"logs":       groupMaintenance,
	"completion": groupSetup,
}

// examples holds the Example text of each runnable command, keyed by its
// path below the root ("host tag add"). "$" stands for the binary name.
var examples = map[string]string{
	"version":               "$ version\n$ --version",
	"man":                   "$ man > " + brand.Name + ".1\n$ man | man -l -",
	"completion bash":       "$ completion bash > ~/.local/share/bash-completion/completions/" + brand.Name,
	"completion zsh":        "$ completion zsh > \"${fpath[1]}/_" + brand.Name + "\"",
	"completion fish":       "$ completion fish > ~/.config/fish/completions/" + brand.Name + ".fish",
	"completion powershell": "$ completion powershell | Out-String | Invoke-Expression",
	"ingest":                "$ ingest\n$ ingest --only hermes\n$ ingest --rebuild",
	"watch":                 "$ watch\n$ watch --no-sync --debounce 5s",
	"list":                  "$ list\n$ list --platform discord --since 7d\n$ list --tag work --json",
	"search":                "$ search \"rate limit\"\n$ search deploy --harness opencode --since 30d\n$ search docker --json",
	"show":                  "$ show 3f2a\n$ show 3f2a --full\n$ show 3f2a --json",
	"resume":                "$ resume 3f2a\n$ resume disc0001 --in hermes\n$ resume 3f2a --print",
	"commands":              "$ commands\n$ commands --json",
	"upgrade":               "$ upgrade --check\n$ upgrade\n$ upgrade --yes --version v0.1.2",
	"init":                  "$ init\n$ init --yes --host-name laptop --adapters hermes,opencode --tag work --no-service\n$ init --yes --server https://sync.example.com --json",
	"settings":              "$ settings\n$ config set adapters.hermes.include_cron true",
	"browse":                "$ browse\n$ browse atuin --platform discord\n$ show \"$($ browse --print)\"",
	"mcp":                   "# started by your MCP client over stdio\n$ mcp",
	"config":                "$ config show",
	"config show":           "$ config show",
	"config get":            "$ config get adapters.hermes.include_cron\n$ config get server.url --json",
	"config set":            "$ config set adapters.hermes.include_cron true\n$ config set adapters.hermes.sources discord cli\n$ config set 'adapters.opencode.tools.\"mcp__*\".output' clip:8192",
	"config unset":          "$ config unset adapters.hermes.sources",
	"config list":           "$ config list\n$ config list --json",
	"config path":           "$ config path",
	"config edit":           "# opens $VISUAL or $EDITOR\n$ config edit",
	"serve":                 "$ serve --addr :8080 --data /srv/" + brand.Name,
	"serve user add":        "$ serve user add you@example.com",
	"serve user list":       "$ serve user list",
	"serve invite create":   "$ serve invite create --note friend --ttl 72h",
	"login":                 "$ login https://" + brand.Name + ".example.com\n$ login --no-browser",
	"logout":                "$ logout",
	"devices":               "$ devices",
	"setup":                 "# first machine: create the key and write down the recovery words\n$ setup\n# other machines\n$ setup --code <code>\n$ setup --recovery",
	"device add":            "$ device add\n$ device add --no-qr",
	"sync":                  "$ sync\n$ sync --no-ingest",
	"sync status":           "$ sync status\n$ sync status --json",
	"sync push":             "$ sync push\n$ sync push off\n$ sync push on",
	"sync backfill":         "$ sync backfill --dry-run\n$ sync backfill\n$ sync backfill --yes",
	"sync unpush":           "$ sync unpush 3f2a\n$ sync unpush --stopped --yes",
	"status":                "$ status\n$ status --short\n$ status --json --offline",
	"forget":                "$ forget 3f2a\n$ forget 3f2a --yes",
	"logs":                  "$ logs\n$ logs --errors -n 20\n$ logs -f",
	"stats":                 "$ stats\n$ stats --harness opencode --top 0\n$ stats --json",
	"host tag add":          "$ host tag add work\n$ host tag add work laptop --apply-existing",
	"host tag rm":           "$ host tag rm laptop\n$ host tag rm laptop --keep-existing",
	"host tag ls":           "$ host tag ls\n$ host tag ls --json",
	"tag add":               "$ tag add 3f2a important",
	"tag rm":                "$ tag rm 3f2a important",
	"tools":                 "$ tools\n$ tools --harness opencode --json",
	"service install":       "$ service install\n$ service install --linger",
	"service uninstall":     "$ service uninstall",
	"service status":        "$ service status",
	"service logs":          "$ service logs\n$ service logs -f -n 200",
	"service start":         "$ service start",
	"service stop":          "$ service stop",
	"service restart":       "$ service restart",
}

// decorateHelp adds the groups and examples to the tree.
func decorateHelp(root *cobra.Command) {
	root.AddGroup(helpGroups...)
	root.SetHelpCommandGroupID(groupMaintenance)
	root.SetCompletionCommandGroupID(groupSetup)
	for _, c := range root.Commands() {
		if g, ok := commandGroup[c.Name()]; ok {
			c.GroupID = g
		}
	}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		key := strings.TrimPrefix(strings.TrimPrefix(c.CommandPath(), root.Name()), " ")
		if ex, ok := examples[key]; ok && c.Example == "" {
			c.Example = exampleText(ex)
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
}

// exampleText expands a leading "$ " (and "$($ " for command
// substitution) to the binary name and indents like cobra.
func exampleText(ex string) string {
	lines := strings.Split(ex, "\n")
	for i, l := range lines {
		l = strings.ReplaceAll(l, "$($ ", "$("+brand.Name+" ")
		if rest, ok := strings.CutPrefix(l, "$ "); ok {
			l = brand.Name + " " + rest
		}
		lines[i] = "  " + l
	}
	return strings.Join(lines, "\n")
}
