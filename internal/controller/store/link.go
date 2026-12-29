package store

import "github.com/kodykebab/firekeeper/internal/model"

// StackLink is a link with the stack that uses it.
type StackLink struct {
	Stack  string
	NodeID string
	model.Link
}

// Links returns the links of all stacks.
func (t *Tx) Links() ([]StackLink, error) {
	rows, err := t.tx.Query(`SELECT links.stack, node_id, links.name, target_stack, target_workload, port
		FROM links JOIN stacks ON stacks.name = links.stack ORDER BY links.stack, links.name`)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(link *StackLink) []any {
		return []any{&link.Stack, &link.NodeID, &link.Name, &link.Link.Stack, &link.Workload, &link.Port}
	})
}

func (t *Tx) stackLinks(stack string) ([]model.Link, error) {
	rows, err := t.tx.Query("SELECT name, target_stack, target_workload, port FROM links WHERE stack = ? ORDER BY name", stack)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(link *model.Link) []any { return []any{&link.Name, &link.Stack, &link.Workload, &link.Port} })
}

func (t *Tx) saveLinks(stack string, links []model.Link) error {
	if _, err := t.tx.Exec("DELETE FROM links WHERE stack = ?", stack); err != nil {
		return err
	}
	for _, link := range links {
		if _, err := t.tx.Exec("INSERT INTO links VALUES (?, ?, ?, ?, ?)", stack, link.Name, link.Stack, link.Workload, link.Port); err != nil {
			return err
		}
	}
	return nil
}
