package controller

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
)

// Names in the secret box. A user cannot give a secret such a name.
const (
	backupTargetName     = "backup/target/"
	backupRepositoryName = "backup/repository/"
)

func (c *Controller) backupTargets(tx *store.Tx) (map[string]model.BackupTarget, error) {
	saved, err := tx.BackupTargets()
	if err != nil {
		return nil, err
	}
	targets := map[string]model.BackupTarget{}
	for _, target := range saved {
		content, err := c.secrets.open(backupTargetName+target.Name, target.Content)
		if err != nil {
			return nil, fmt.Errorf("the backup target %s cannot be decrypted: %w", target.Name, err)
		}
		var decoded model.BackupTarget
		if err := json.Unmarshal(content, &decoded); err != nil {
			return nil, err
		}
		targets[target.Name] = decoded
	}
	return targets, nil
}

// addBackupRepository gives a stack its place and its own key in the target.
func (c *Controller) addBackupRepository(tx *store.Tx, stack, target string) error {
	path := stack + "-" + strings.ToLower(rand.Text()[:8])
	return tx.AddBackupRepository(store.BackupRepository{
		Stack: stack, Target: target, Path: path, Password: c.secrets.seal(backupRepositoryName+path, []byte(rand.Text()+rand.Text())),
	})
}

// backupPlan returns what a node does for its own stacks, for others that use its directories, and for open requests.
func (c *Controller) backupPlan(tx *store.Tx, nodeID string) (plan model.BackupPlan, err error) {
	repositories, err := tx.BackupRepositories()
	if err != nil || len(repositories) == 0 {
		return plan, err
	}
	targets, err := c.backupTargets(tx)
	if err != nil {
		return plan, err
	}
	requests, err := tx.BackupRequests()
	if err != nil {
		return plan, err
	}
	all, err := tx.Nodes()
	if err != nil {
		return plan, err
	}
	nodes := map[string]store.Node{}
	for _, node := range all {
		nodes[node.ID] = node
	}
	for _, saved := range repositories {
		repository, err := c.openRepository(saved, targets[saved.Target], nodes)
		if err != nil {
			return plan, err
		}
		var users []string
		stack, err := tx.Stack(saved.Stack)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return plan, err
		}
		if stack.Backup != nil && stack.Backup.Target == saved.Target {
			users = append(users, stack.NodeID)
			if stack.NodeID == nodeID {
				entry, err := c.stackBackup(tx, stack, nodes[nodeID], repository)
				if err != nil {
					return plan, err
				}
				plan.Stacks = append(plan.Stacks, entry)
			}
		}
		for _, request := range requests {
			if request.Stack != saved.Stack || request.Target != saved.Target || !request.FinishedAt.IsZero() {
				continue
			}
			users = append(users, request.NodeID)
			if request.NodeID == nodeID {
				request.Repository = repository
				plan.Requests = append(plan.Requests, request.BackupRequest)
			}
		}
		if directory := targets[saved.Target].Directory; directory != nil && directory.NodeID == nodeID && len(users) > 0 {
			kept := model.KeptRepository{Path: saved.Path, Volume: model.Volume{Name: saved.Target, Directory: directory.Directory, FilesystemUUID: directory.FilesystemUUID}}
			for _, user := range users {
				kept.NodeKeys = append(kept.NodeKeys, nodes[user].Key)
			}
			plan.Kept = append(plan.Kept, kept)
		}
	}
	return plan, nil
}

func (c *Controller) openRepository(saved store.BackupRepository, target model.BackupTarget, nodes map[string]store.Node) (model.BackupRepository, error) {
	password, err := c.secrets.open(backupRepositoryName+saved.Path, saved.Password)
	if err != nil {
		return model.BackupRepository{}, fmt.Errorf("the key of the backups of %s cannot be decrypted: %w", saved.Stack, err)
	}
	repository := model.BackupRepository{Path: saved.Path, Password: string(password), S3: target.S3, SFTP: target.SFTP}
	if target.Directory != nil {
		keeper := nodes[target.Directory.NodeID]
		repository.Node = &model.BackupNode{Key: keeper.Key, Addresses: keeper.Information.Addresses}
	}
	return repository, nil
}

func (c *Controller) stackBackup(tx *store.Tx, stack store.Stack, node store.Node, repository model.BackupRepository) (model.StackBackup, error) {
	workloads, err := tx.Workloads(stack.Name)
	if err != nil {
		return model.StackBackup{}, err
	}
	text, err := exportStack(stack, node, workloads)
	if err != nil {
		return model.StackBackup{}, err
	}
	policy, dumps := stack.Backup, stack.Backup.Dumps
	move, err := tx.Move(stack.Name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return model.StackBackup{}, err
	}
	if err == nil && !move.Finished() && move.Step != store.MoveBackup {
		text, dumps = move.Manifest, nil // the containers are gone, and the volumes are complete
	}
	return model.StackBackup{
		Stack: stack.Name, Repository: repository, At: policy.At, Keep: policy.Keep, FreezeLimit: policy.FreezeLimit, Dumps: dumps, Manifest: text, SkipCheck: policy.SkipCheck,
		Volumes: slices.DeleteFunc(slices.Clone(stack.Volumes), func(volume model.Volume) bool { return slices.Contains(policy.Exclude, volume.Name) }),
	}, nil
}

func exportStack(stack store.Stack, node store.Node, workloads []store.Workload) (string, error) {
	text, err := manifest.Export(manifestOf(stack, node, workloads))
	return string(text), err
}

func manifestOf(stack store.Stack, node store.Node, workloads []store.Workload) manifest.Stack {
	exported := manifest.Stack{Placement: stack.Placement, Name: stack.Name, Node: node.Name, Volumes: stack.Volumes, Backup: stack.Backup, Links: stack.Links, Previews: stack.Previews, ReplaceOnUnreachable: stack.ReplaceOnUnreachable}
	if stack.ReplaceOnUnreachable {
		exported.Node = "" // it can change at any time
	}
	for _, workload := range workloads {
		if workload.Intent.Desired != model.DesiredRemoved {
			exported.Workloads = append(exported.Workloads, manifest.Workload{Intent: workload.Intent, StateSet: workload.Intent.Desired == model.DesiredStopped})
		}
	}
	return exported
}

// takeBackupReport saves the state of the backups of a node and notes what the user should know.
func (s *agentSession) takeBackupReport(ctx context.Context, message *pb.BackupReport) error {
	var report model.BackupReport
	if err := json.Unmarshal(message.GetContent(), &report); err != nil {
		return err
	}
	finished := false
	err := s.store.Write(ctx, actorController, func(tx *store.Tx) error {
		repositories, err := tx.BackupRepositories()
		if err != nil {
			return err
		}
		for _, status := range report.Statuses {
			index := slices.IndexFunc(repositories, func(saved store.BackupRepository) bool { return saved.Path == status.Path })
			if index < 0 {
				continue
			}
			if err := s.saveBackupStatus(tx, repositories[index], status); err != nil {
				return err
			}
		}
		requests, err := tx.BackupRequests()
		if err != nil {
			return err
		}
		for _, result := range report.Requests {
			index := slices.IndexFunc(requests, func(request store.BackupRequest) bool { return request.ID == result.ID && request.FinishedAt.IsZero() })
			if !result.Done || index < 0 || requests[index].NodeID != s.node.ID {
				continue
			}
			finished = true
			if err := tx.FinishBackupRequest(result.ID, s.node.ID, result.Error); err != nil {
				return err
			}
			if err := tx.AddEvent(requestEvent(requests[index], s.node.Name, result.Error)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if finished {
		// The node with the directory must take the right of the request back.
		s.fleet.allIntentsChanged()
	}
	s.fleet.ring()
	return nil
}

// saveBackupStatus ignores a node that the stack left.
func (s *agentSession) saveBackupStatus(tx *store.Tx, saved store.BackupRepository, status model.BackupStatus) error {
	stack, err := tx.Stack(saved.Stack)
	if errors.Is(err, store.ErrNotFound) || err == nil && (stack.NodeID != s.node.ID || stack.Backup == nil || stack.Backup.Target != saved.Target) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(status.Backups) == 0 {
		status.Backups = saved.Status.Backups // the node has not read the repository yet
	}
	if err := tx.SaveBackupStatus(status); err != nil {
		return err
	}
	event := store.Event{Node: s.node.Name, Stack: saved.Stack}
	if len(saved.Status.Backups) > 0 && len(status.Backups) > 0 {
		present := make(map[string]bool, len(status.Backups))
		for _, point := range status.Backups {
			present[point.ID] = true
		}
		missing := 0
		for _, point := range saved.Status.Backups {
			if !present[point.ID] {
				missing++
			}
		}
		if missing > 0 {
			event.Kind, event.Message = "backup.retention", fmt.Sprintf("%s no longer lists %d previous recovery point(s), %d remain", saved.Target, missing, len(status.Backups))
			if err := tx.AddEvent(event); err != nil {
				return err
			}
		}
	}
	if check := status.Check; check != nil && (saved.Status.Check == nil || !saved.Status.Check.At.Equal(check.At)) {
		event.Kind, event.Message = "backup.checked", "the apps started from the backup "+check.BackupID
		if check.Error != "" {
			event.Severity, event.Message = store.SeverityError, "the check of the backup "+check.BackupID+" failed: "+check.Error
		}
		if err := tx.AddEvent(event); err != nil {
			return err
		}
		event.Severity = ""
	}
	switch {
	case status.Error != "" && status.Error != saved.Status.Error:
		event.Kind, event.Severity, event.Message = "backup.failed", store.SeverityError, "the backup failed: "+status.Error
	case status.Error == "" && saved.Status.Error != "" && status.Running == "":
		event.Kind, event.Message = "backup.works", "the backup works again"
	default:
		return nil
	}
	return tx.AddEvent(event)
}

func requestEvent(request store.BackupRequest, node, problem string) store.Event {
	event := store.Event{Node: node, Stack: request.Stack}
	switch request.Action {
	case model.BackupCreate:
		event.Kind, event.Message = "backup.created", "the requested backup is complete"
	case model.BackupRestore:
		event.Kind, event.Message = "backup.restored", "the volumes are back at the backup "+request.BackupID
	case model.BackupExtract:
		event.Kind, event.Message = "backup.extracted", "the backup "+request.BackupID+" is in "+request.Directory
	case model.BackupTry:
		event.Kind, event.Message = "backup.tried", "the requested check of the backup is complete"
	case model.BackupDiscard:
		event.Kind, event.Message = "backup.discarded", "deleted the data that a restore had replaced"
	}
	if problem != "" {
		event.Severity, event.Message = store.SeverityError, "the request "+strings.ToLower(string(request.Action))+" failed: "+problem
	}
	return event
}

// staleBackup is the age from which on a user should look at the backups.
const staleBackup = 48 * time.Hour

// staleBackups returns the stacks whose newest backup is too old, with their node.
func (c *Controller) staleBackups(ctx context.Context) (stale map[string]string, err error) {
	stale = map[string]string{}
	return stale, c.store.Read(ctx, func(tx *store.Tx) error {
		repositories, err := tx.BackupRepositories()
		if err != nil {
			return err
		}
		for _, saved := range repositories {
			stack, err := tx.Stack(saved.Stack)
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			used := stack.Backup != nil && stack.Backup.Target == saved.Target
			if used && len(saved.Status.Backups) > 0 && time.Since(saved.Status.Backups[0].At) > staleBackup {
				stale[stack.Name] = stack.NodeID
			}
		}
		return nil
	})
}
