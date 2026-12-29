package controller

import (
	"context"
	"errors"
	"slices"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

// addLinks tells a node where the links of its stacks lead, and which nodes may use its workloads.
func addLinks(tx *store.Tx, message *pb.Routing, nodes []store.Node, nodeID string) error {
	links, err := tx.Links()
	if err != nil || len(links) == 0 {
		return err
	}
	for _, link := range links {
		target, err := linkTarget(tx, link.Link)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		from := slices.IndexFunc(nodes, func(node store.Node) bool { return node.ID == link.NodeID && node.Approved })
		to := slices.IndexFunc(nodes, func(node store.Node) bool { return node.ID == target.NodeID && node.Approved })
		if from < 0 || to < 0 {
			continue
		}
		if nodeID == link.NodeID {
			place := &pb.LinkTarget{
				Stack: link.Stack, Name: link.Link.Name, Port: uint32(link.Port),
				WorkloadId: target.Intent.WorkloadID, NodeKey: nodes[to].Key, Addresses: nodes[to].Information.Addresses,
			}
			if nodes[to].Sleep.After != 0 {
				place.NetworkCard = wire.FromNetworkCard(nodes[to].Information.NetworkCard)
			}
			message.Links = append(message.Links, place)
		}
		if nodeID == target.NodeID {
			message.LinkSources = append(message.LinkSources, &pb.LinkSource{NodeKey: nodes[from].Key, WorkloadId: target.Intent.WorkloadID, Port: uint32(link.Port)})
		}
	}
	return nil
}

func linkTarget(tx *store.Tx, link model.Link) (store.Workload, error) {
	workloads, err := tx.Workloads(link.Stack)
	if err != nil {
		return store.Workload{}, err
	}
	for _, workload := range workloads {
		if workload.Intent.Name == link.Workload && workload.Intent.Desired != model.DesiredRemoved {
			return workload, nil
		}
	}
	return store.Workload{}, store.ErrNotFound
}

// planLinks compares the links with the saved ones and warns about what a person can overlook.
func (p *stackPlan) planLinks(tx *store.Tx, saved []model.Link) error {
	p.linksChanged = !slices.Equal(saved, p.links)
	for _, link := range p.links {
		if slices.ContainsFunc(p.changes, func(change plannedChange) bool { return change.intent.Name == link.Name }) {
			return invalid("the link %s of %s has the name of a workload in the same stack", link.Name, p.name)
		}
		_, err := linkTarget(tx, link)
		if errors.Is(err, store.ErrNotFound) {
			p.warnings = append(p.warnings, "the link "+link.Name+" leads nowhere until the workload "+link.Stack+"/"+link.Workload+" exists")
		} else if err != nil {
			return err
		}
	}
	if p.linksChanged && len(p.links) > 0 && p.backup != nil && !p.backup.SkipCheck {
		p.warnings = append(p.warnings, "the weekly check of the backups starts the apps without their links. Set `check: false` in `backup` when an app does not start without them")
	}
	return nil
}

// allowLinks needs the same right for each new link as `fk forward`, because both open a port of the other workload.
func (p *stackPlan) allowLinks(ctx context.Context, tx *store.Tx) error {
	saved, err := tx.Stack(p.name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	for _, link := range p.links {
		if slices.Contains(saved.Links, link) {
			continue
		}
		target, err := linkTarget(tx, link)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err := callerOf(ctx).require(store.RoleOperator, target.NodeID, link.Stack); err != nil {
			return err
		}
	}
	return nil
}

func linkViews(tx *store.Tx, links []model.Link) (views []*pb.Link, err error) {
	for _, link := range links {
		view := &pb.Link{Name: link.Name, Workload: link.Stack + "/" + link.Workload, Port: uint32(link.Port)}
		if _, err := linkTarget(tx, link); errors.Is(err, store.ErrNotFound) {
			view.Problem = "this workload does not exist"
		} else if err != nil {
			return nil, err
		}
		views = append(views, view)
	}
	return views, nil
}
