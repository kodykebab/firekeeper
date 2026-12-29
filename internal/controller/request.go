package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"connectrpc.com/connect"
	"golang.org/x/time/rate"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// changeRequest is a request that a client may repeat with the same ID.
type changeRequest interface {
	proto.Message
	GetChange() *pb.Change
}

// change runs a change at most once and fills the reply. The nodes in the result need a new intent.
func (c *Controller) change(ctx context.Context, request changeRequest, reply proto.Message, operation func(*store.Tx) (nodeIDs []string, err error)) error {
	content, err := proto.MarshalOptions{Deterministic: true}.Marshal(request)
	if err != nil {
		return err
	}
	return c.changeWithContent(ctx, request, content, reply, operation)
}

// changeWithContent is change for a request whose content must not be hashed as it is.
func (c *Controller) changeWithContent(ctx context.Context, request changeRequest, content []byte, reply proto.Message, operation func(*store.Tx) ([]string, error)) error {
	actor := callerOf(ctx)
	if !c.limits.allow(actor.ID) {
		return connect.NewError(connect.CodeResourceExhausted, errors.New("too many change requests, try again in a second"))
	}
	var nodeIDs []string
	// The procedure belongs to the content, because two methods can have equal messages.
	content = append([]byte(request.ProtoReflect().Descriptor().FullName()+"\x00"), content...)
	err := c.store.Change(ctx, store.Request{
		Actor: actor.ID, ActorName: actor.Name, ID: request.GetChange().GetRequestId(), Content: content,
	}, &savedReply{reply}, func(tx *store.Tx) (err error) {
		if nodeIDs, err = operation(tx); err != nil {
			return err
		}
		for _, nodeID := range nodeIDs {
			if _, err := c.nodeIntent(tx, nodeID); err != nil {
				return err
			}
		}
		if len(nodeIDs) > 0 {
			nodeIDs, err = withRouting(tx, nodeIDs)
		}
		return err
	})
	if err != nil {
		return err
	}
	for _, nodeID := range nodeIDs {
		c.fleet.intentChanged(nodeID)
	}
	c.fleet.ring()
	return nil
}

// savedReply stores a protobuf message as JSON.
type savedReply struct{ proto.Message }

var _ interface {
	json.Marshaler
	json.Unmarshaler
} = (*savedReply)(nil)

func (r *savedReply) MarshalJSON() ([]byte, error) { return protojson.Marshal(r.Message) }

func (r *savedReply) UnmarshalJSON(content []byte) error {
	return protojson.Unmarshal(content, r.Message)
}

// limits holds the change limit of each caller.
type limits struct {
	mutex   sync.Mutex
	callers map[string]*rate.Limiter
}

func (l *limits) allow(actor string) bool {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if l.callers == nil {
		l.callers = map[string]*rate.Limiter{}
	}
	limiter := l.callers[actor]
	if limiter == nil {
		limiter = rate.NewLimiter(10, 20)
		l.callers[actor] = limiter
	}
	return limiter.Allow()
}

func invalid(format string, values ...any) error {
	return fmt.Errorf("%w: %s", store.ErrInvalid, fmt.Sprintf(format, values...))
}
