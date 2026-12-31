package controller

import (
	"context"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const (
	maximumSleepAfter = 7 * 24 * time.Hour
	maximumIgnored    = 64
)

// SleepTimes are the times around the sleep of a host.
type SleepTimes struct {
	// MinimumAfter is the shortest time that a host must be unused.
	MinimumAfter time.Duration
	// TestPause lets the host fall asleep completely before the first packet of a wake test.
	TestPause time.Duration
	// Wake is how long a host gets packets before it counts as lost.
	Wake time.Duration
}

func (c Configuration) sleepTimes() SleepTimes {
	if c.SleepTimes != nil {
		return *c.SleepTimes
	}
	return SleepTimes{MinimumAfter: 5 * time.Minute, TestPause: 20 * time.Second, Wake: 90 * time.Second}
}

// SetHostSleep changes when a host sleeps.
func (s nodeService) SetHostSleep(ctx context.Context, request *connect.Request[pb.SetHostSleepRequest]) (*connect.Response[pb.SetHostSleepResponse], error) {
	response := &pb.SetHostSleepResponse{}
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		node, err := tx.Node(request.Msg.GetId())
		if err != nil {
			return nil, err
		}
		sleep := model.HostSleep{After: request.Msg.GetAfter().AsDuration(), Ignored: request.Msg.GetIgnored()}
		message := "the host never sleeps"
		if sleep.After != 0 {
			if err := s.checkHostSleep(tx, node, sleep); err != nil {
				return nil, err
			}
			message = fmt.Sprintf("the host sleeps when nothing needs it for %s", model.Duration(sleep.After))
		}
		if err := tx.SaveHostSleep(node.ID, sleep); err != nil {
			return nil, err
		}
		return []string{node.ID}, tx.AddEvent(store.Event{Kind: "node.sleep_changed", Node: node.Name, Message: message})
	})
	return connect.NewResponse(response), err
}

func (s nodeService) checkHostSleep(tx *store.Tx, node store.Node, sleep model.HostSleep) error {
	minimum := s.configuration.sleepTimes().MinimumAfter
	if sleep.After < minimum || sleep.After > maximumSleepAfter {
		return invalid("the time before the host sleeps must be between %s and %s", minimum, maximumSleepAfter)
	}
	if len(sleep.Ignored) > maximumIgnored {
		return invalid("the list of ignored workloads can have at most %d names", maximumIgnored)
	}
	obstacles, err := s.sleepObstacles(tx, node)
	if err != nil || len(obstacles) == 0 {
		return err
	}
	return invalid("the host of %s cannot sleep: %s", node.Name, obstacles[0])
}

// sleepObstacles names what the controller knows against a sleep of the host. The agent knows what runs there.
func (c *Controller) sleepObstacles(tx *store.Tx, node store.Node) ([]string, error) {
	obstacles, err := c.wakeObstacles(tx, node)
	if err == nil && !node.WakeTest.Passed(node.Information.NetworkCard) {
		obstacles = append(obstacles, "no wake test passed with its network card. Run `fk node test-wake "+node.Name+"`")
	}
	return obstacles, err
}

// wakeObstacles names why other parts of the cluster need this host all the time, or why nobody could wake it.
func (c *Controller) wakeObstacles(tx *store.Tx, node store.Node) (obstacles []string, err error) {
	nodes, err := tx.Nodes()
	if err != nil {
		return nil, err
	}
	obstacles, err = c.fixedRoles(tx, node, nodes)
	if err != nil {
		return nil, err
	}
	card := node.Information.NetworkCard
	if card.IsZero() {
		return append(obstacles, "its agent found no Ethernet card with an address in a private network"), nil
	}
	// Two hosts that sleep could not wake each other, so the sender must never sleep.
	if !slices.ContainsFunc(c.wakeSenders(nodes, node), func(sender store.Node) bool { return sender.Sleep.After == 0 }) {
		obstacles = append(obstacles, "no other node that stays awake is connected in the network "+card.Network.Masked().String())
	}
	return obstacles, nil
}

func (c *Controller) fixedRoles(tx *store.Tx, node store.Node, nodes []store.Node) (obstacles []string, err error) {
	targets, err := c.backupTargets(tx)
	if err != nil {
		return nil, err
	}
	if router := routerNode(nodes); router != nil && router.ID == node.ID {
		obstacles = append(obstacles, "it runs the router, which wakes the other hosts")
	}
	if keeper := imageKeeper(nodes); keeper != nil && keeper.ID == node.ID {
		obstacles = append(obstacles, "it keeps the images of the deployed apps")
	}
	for _, name := range slices.Sorted(maps.Keys(targets)) {
		if directory := targets[name].Directory; directory != nil && directory.NodeID == node.ID {
			obstacles = append(obstacles, "it keeps the backups of the target "+name)
		}
	}
	card := node.Information.NetworkCard
	if node.Information.HasController || slices.ContainsFunc(c.addresses(), func(address string) bool {
		parsed, err := netip.ParseAddrPort(address)
		return err == nil && parsed.Addr() == card.Network.Addr()
	}) {
		obstacles = append(obstacles, "the controller runs there")
	}

	return obstacles, nil
}

// wakeSenders returns the connected nodes that seem to be in the LAN of a node.
func (c *Controller) wakeSenders(nodes []store.Node, target store.Node) []store.Node {
	return slices.DeleteFunc(slices.Clone(nodes), func(node store.Node) bool {
		return node.ID == target.ID || !node.Information.NetworkCard.Near(target.Information.NetworkCard) || !c.fleet.node(node.ID).online()
	})
}

func (c *Controller) hostSleepView(tx *store.Tx, node store.Node, live nodeState) (*pb.HostSleep, error) {
	view := &pb.HostSleep{Ignored: node.Sleep.Ignored, Test: &pb.WakeTest{Running: c.fleet.tests(node.ID)}}
	if test := node.WakeTest; !test.At.IsZero() {
		view.Test.At, view.Test.Took, view.Test.Problem = wire.FromTime(test.At), durationpb.New(test.Took), test.Problem
	}
	if node.Sleep.After == 0 {
		return view, nil
	}
	view.After = durationpb.New(node.Sleep.After)
	if !live.online() {
		return view, nil
	}
	obstacles, err := c.sleepObstacles(tx, node)
	view.Obstacles = append(obstacles, live.sleepObstacles...)
	return view, err
}

// sendSleepPolicy allows the sleep only while somebody else can wake the host.
func (s *agentSession) sendSleepPolicy(ctx context.Context) error {
	policy := &pb.SleepPolicy{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		node, err := tx.Node(s.node.ID)
		if err != nil || node.Sleep.After == 0 || node.Epoch != s.epoch {
			return err
		}
		obstacles, err := s.sleepObstacles(tx, node)
		if err == nil && len(obstacles) == 0 {
			policy.After, policy.Ignored = durationpb.New(node.Sleep.After), node.Sleep.Ignored
		}
		return err
	})
	if err != nil || proto.Equal(policy, s.policy) {
		return err
	}
	s.policy = policy
	return s.stream.Send(&pb.SessionResponse{Message: &pb.SessionResponse_SleepPolicy{SleepPolicy: policy}})
}
