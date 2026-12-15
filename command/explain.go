package command

import (
	"context"
	"fmt"

	"wisp/lib/client"
	"wisp/lib/common/errs"
)

const explainUsage = "usage: wisp explain <task | %N | pane id>"

// RunExplain is `wisp explain <task | %N | pane id>`: a pane's recent status
// events and where they came from, for a status that looks wrong, as
// wispd reads them (GET /v1/explain/{ref}).
func RunExplain(args []string) error {
	if len(args) != 1 {
		return errs.UsageText(explainUsage)
	}
	ctx := context.Background()
	c, err := daemon(ctx)
	if err != nil {
		return err
	}
	got, err := c.Explain(ctx, client.ReadBudget, args[0])
	sayLines(err, got.Lines)
	if err != nil {
		return client.FromWire(err)
	}
	for _, p := range got.Panes {
		where := p.TmuxPane
		if where == "" {
			where = "gone"
		}
		agent := p.Agent
		if agent == "" {
			agent = "no agent"
		}
		fmt.Printf("pane %s (%s, window %s, %s): %s", p.ID, where, p.Window, agent, p.Status)
		if !p.Since.IsZero() {
			fmt.Printf(" since %s", p.Since.Local().Format("Jan 2 15:04:05"))
		}
		fmt.Println()
		for _, e := range p.Events {
			fmt.Printf("  %s  %-6s %s → %s\n", e.At.Local().Format("Jan 2 15:04:05"), e.Source, e.From, e.To)
		}
	}
	return nil
}
