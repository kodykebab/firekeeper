package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

const unknownCommand = "the pre-deploy command may have run. Check the app node and database before deploying again"

// runBeforeDeploy sends one command to the app node. The normal change request still owns the image switch.
func (s deployService) runBeforeDeploy(ctx context.Context, start *pb.DeployStart, intent model.Intent, deploy *store.Deploy, open *build, commit *newCommit) error {
	var node store.Node
	if err := s.store.Read(ctx, func(tx *store.Tx) error {
		_, target, err := s.deployable(ctx, tx, intent.WorkloadID, store.RoleAdmin)
		node = target
		return err
	}); err != nil {
		return err
	}
	if err := s.awaken(ctx, node); err != nil {
		return err
	}
	ready, cancel := context.WithTimeout(ctx, confirmTimeout)
	defer cancel()
	for {
		changed := s.fleet.changed()
		last, fresh, _ := s.fleet.observed(node.ID, intent.WorkloadID)
		if fresh && last.status.AcceptedGeneration == intent.Generation && last.status.Operation == "" {
			break
		}
		select {
		case <-changed:
		case <-ready.Done():
			return failedBuild("the app node is not ready for the pre-deploy command")
		case err := <-open.failed:
			return err
		}
	}
	select {
	case err := <-open.failed:
		return err
	default:
	}
	actor := callerOf(ctx)
	request := store.Request{Actor: "before-deploy/" + actor.ID, ActorName: actor.Name, ID: start.GetChange().GetRequestId(), Content: []byte(intent.WorkloadID)}
	var previous string
	err := s.store.Change(ctx, request, &previous, func(tx *store.Tx) error {
		if err := checkStopped(tx, deploy.ID); err != nil {
			return err
		}
		workload, target, err := s.deployable(ctx, tx, intent.WorkloadID, store.RoleAdmin)
		if err != nil {
			return err
		}
		if target.ID != node.ID || !target.Information.SupportsBeforeDeploy || workload.Intent.Generation != intent.Generation {
			return failedBuild("the app changed before the pre-deploy command")
		}
		previous = deploy.ID
		if err := tx.StartCommand(*deploy); err != nil {
			return err
		}
		if commit != nil {
			current, err := tx.Commits()
			if err != nil {
				return err
			}
			if current[intent.WorkloadID].Unconfirmed {
				return errBusy
			}
			saved := commit.record
			saved.Unconfirmed, saved.Problem = true, unknownCommand
			return tx.SaveCommit(saved)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if previous != deploy.ID {
		return failedBuild("this request already started a pre-deploy command. Check deployment " + previous)
	}
	deploy.BeforeDeploy = "unknown"
	if commit != nil {
		commit.record.Unconfirmed = true
	}
	s.fleet.ring()
	message := &pb.PrepareDeploy{WorkloadId: intent.WorkloadID, Generation: intent.Generation, DeployId: deploy.ID, Image: deploy.Image}
	if err := s.fleet.send(node.ID, &pb.SessionResponse{Message: &pb.SessionResponse_PrepareDeploy{PrepareDeploy: message}}); err != nil {
		return fmt.Errorf("%s: %w", unknownCommand, err)
	}
	// The agent owns the timeout and a graceful stop. Leave time for its last observation.
	wait, cancelWait := context.WithTimeout(ctx, time.Duration(intent.Container.Build.BeforeDeploy.Timeout)+confirmTimeout)
	defer cancelWait()
	disconnected := s.fleet.disconnected(node.ID)
	for {
		changed := s.fleet.changed()
		last, fresh, _ := s.fleet.observed(node.ID, intent.WorkloadID)
		if fresh && last.status.PreparationID == deploy.ID && last.status.PreparationResult != "" {
			result := last.status.PreparationResult
			if result == "unknown" {
				return errors.New(unknownCommand)
			}
			if commit != nil {
				commit.record.Unconfirmed = false
			}
			if result != "success" {
				deploy.BeforeDeploy = "failed"
				return fmt.Errorf("pre-deploy command failed: %s. Check for partial database changes", result)
			}
			deploy.BeforeDeploy = "succeeded"
			return nil
		}
		select {
		case <-changed:
		case <-wait.Done():
			return fmt.Errorf("no result before the deadline: %s", unknownCommand)
		case <-disconnected:
			return errors.New(unknownCommand)
		}
	}
}
