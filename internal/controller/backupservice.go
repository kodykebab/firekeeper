package controller

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
	"google.golang.org/protobuf/proto"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

var (
	targetName     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)
	filesystemUUID = regexp.MustCompile(`^[0-9a-fA-F-]{4,36}$`)
)

type backupService struct{ *Controller }

func (s backupService) ListBackups(ctx context.Context, request *connect.Request[pb.ListBackupsRequest]) (*connect.Response[pb.ListBackupsResponse], error) {
	response := &pb.ListBackupsResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		repositories, err := tx.BackupRepositories()
		if err != nil {
			return err
		}
		requests, err := tx.BackupRequests()
		if err != nil {
			return err
		}
		names, err := tx.StackNames()
		if err != nil {
			return err
		}
		for _, repository := range repositories {
			if !slices.Contains(names, repository.Stack) {
				names = append(names, repository.Stack)
			}
		}
		slices.Sort(names)
		for _, name := range names {
			view, nodeID, err := stackBackups(tx, name, repositories, requests)
			if err != nil {
				return err
			}
			if callerOf(ctx).can(store.RoleViewer, nodeID, name) {
				if request.Msg.GetRecovery() {
					view.Protection, err = s.protection(tx, callerOf(ctx), view)
					if err != nil {
						return err
					}
				}
				response.Stacks = append(response.Stacks, view)
			}
		}
		if request.Msg.GetRecovery() && callerOf(ctx).can(store.RoleAdmin, "", "") {
			return s.recoveryHosts(tx, response)
		}
		return nil
	})
	if err == nil && request.Msg.GetRecovery() && callerOf(ctx).can(store.RoleAdmin, "", "") {
		response.Snapshot = s.snapshotHealth()
		response.Guide = recoveryGuide(response)
	}
	return connect.NewResponse(response), err
}

func stackBackups(tx *store.Tx, name string, repositories []store.BackupRepository, requests []store.BackupRequest) (*pb.StackBackups, string, error) {
	view := &pb.StackBackups{Stack: name}
	stack, err := tx.Stack(name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, "", err
	}
	if err == nil {
		node, err := tx.Node(stack.NodeID)
		if err != nil {
			return nil, "", err
		}
		view.Node = node.Name
	}
	for _, volume := range stack.Volumes {
		view.Volumes = append(view.Volumes, volume.Name)
	}
	if stack.Backup != nil {
		view.Target, view.At, view.ExcludedVolumes = stack.Backup.Target, stack.Backup.At, stack.Backup.Exclude
		view.SkipsCheck = stack.Backup.SkipCheck
	}
	for _, repository := range repositories {
		if repository.Stack != name {
			continue
		}
		status := repository.Status
		if repository.Target == view.Target {
			view.Running, view.RunningSince = backupAction(status.Running), wire.FromTime(status.Since)
			view.Error, view.FailedAt = status.Error, wire.FromTime(status.FailedAt)
			view.ReplacedAt = wire.FromTime(status.ReplacedAt)
			if check := status.Check; check != nil {
				view.Check = &pb.BackupCheck{At: wire.FromTime(check.At), BackupId: check.BackupID, Error: check.Error, NoRoom: check.NoRoom}
			}
			if status.NextAt.After(time.Now()) {
				view.NextAt = wire.FromTime(status.NextAt)
			}
		}
		for _, backup := range status.Backups {
			view.Backups = append(view.Backups, &pb.Backup{
				Id: backup.ID, At: wire.FromTime(backup.At), Files: backup.Files, SizeBytes: backup.SizeBytes,
				Volumes: backup.Volumes, Dumps: backup.Dumps, Target: repository.Target,
			})
		}
	}
	slices.SortStableFunc(view.Backups, func(a, b *pb.Backup) int { return b.GetAt().AsTime().Compare(a.GetAt().AsTime()) })
	for _, request := range requests {
		if request.Stack != name {
			continue
		}
		node, err := tx.Node(request.NodeID)
		if err != nil {
			return nil, "", err
		}
		view.Request = &pb.BackupRequest{
			Id: request.ID, Action: backupAction(request.Action), Node: node.Name, Actor: request.Actor, CreatedAt: wire.FromTime(request.CreatedAt),
			FinishedAt: wire.FromTime(request.FinishedAt), Error: request.Error, BackupId: request.BackupID, Directory: request.Directory,
		}
	}
	return view, stack.NodeID, nil
}

func backupAction(action model.BackupAction) pb.BackupAction {
	return pb.BackupAction(pb.BackupAction_value["BACKUP_ACTION_"+string(action)])
}

func (s backupService) StartBackup(ctx context.Context, request *connect.Request[pb.StartBackupRequest]) (*connect.Response[pb.StartBackupResponse], error) {
	response := &pb.StartBackupResponse{}
	err := s.ask(ctx, request.Msg, response, request.Msg.GetStack(), store.RoleOperator, func(_ *store.Tx, stack store.Stack) (wanted store.BackupRequest, err error) {
		wanted.Action = model.BackupCreate
		return wanted, nil
	}, &response.RequestId)
	return connect.NewResponse(response), err
}

func (s backupService) CheckBackup(ctx context.Context, request *connect.Request[pb.CheckBackupRequest]) (*connect.Response[pb.CheckBackupResponse], error) {
	response := &pb.CheckBackupResponse{}
	err := s.ask(ctx, request.Msg, response, request.Msg.GetStack(), store.RoleOperator, func(_ *store.Tx, stack store.Stack) (wanted store.BackupRequest, err error) {
		if len(stack.Volumes) == 0 {
			return wanted, invalid("the stack %s has no volume, so there is nothing to check", stack.Name)
		}
		wanted.Action = model.BackupTry
		return wanted, nil
	}, &response.RequestId)
	return connect.NewResponse(response), err
}

func (s backupService) RestoreBackup(ctx context.Context, request *connect.Request[pb.RestoreBackupRequest]) (*connect.Response[pb.RestoreBackupResponse], error) {
	response := &pb.RestoreBackupResponse{}
	err := s.ask(ctx, request.Msg, response, request.Msg.GetStack(), store.RoleAdmin, func(tx *store.Tx, stack store.Stack) (wanted store.BackupRequest, err error) {
		return restoreRequest(tx, stack, request.Msg.GetBackupId())
	}, &response.RequestId)
	return connect.NewResponse(response), err
}

// restoreRequest puts a backup back into the volumes of its stack.
func restoreRequest(tx *store.Tx, stack store.Stack, backupID string) (wanted store.BackupRequest, err error) {
	backup, target, err := findBackup(tx, stack.Name, backupID)
	if err != nil {
		return wanted, err
	}
	wanted.Action, wanted.BackupID, wanted.Target = model.BackupRestore, backup.ID, target
	for _, name := range backup.Volumes {
		index := slices.IndexFunc(stack.Volumes, func(volume model.Volume) bool { return volume.Name == name })
		if index < 0 {
			return wanted, invalid("the backup has the volume %s, and the stack does not. Restore it into a directory instead", name)
		}
		wanted.Volumes = append(wanted.Volumes, stack.Volumes[index])
	}
	if len(wanted.Volumes) == 0 {
		return wanted, invalid("the backup has no volume. Restore it into a directory to get its dumps")
	}
	return wanted, nil
}

func (s backupService) DiscardReplaced(ctx context.Context, request *connect.Request[pb.DiscardReplacedRequest]) (*connect.Response[pb.DiscardReplacedResponse], error) {
	response := &pb.DiscardReplacedResponse{}
	err := s.ask(ctx, request.Msg, response, request.Msg.GetStack(), store.RoleAdmin, func(_ *store.Tx, stack store.Stack) (wanted store.BackupRequest, err error) {
		wanted.Action, wanted.Volumes = model.BackupDiscard, stack.Volumes
		return wanted, nil
	}, &response.RequestId)
	return connect.NewResponse(response), err
}

// ask saves a request for the node of a stack. The function fills what is special about it.
func (s backupService) ask(ctx context.Context, message changeRequest, response proto.Message, name string, role store.Role, fill func(*store.Tx, store.Stack) (store.BackupRequest, error), requestID *string) error {
	err := s.change(ctx, message, response, func(tx *store.Tx) ([]string, error) {
		stack, node, _, err := s.stack(ctx, tx, name, role)
		if err != nil {
			return nil, err
		}
		if err := s.checkHold(node); err != nil {
			return nil, err
		}
		if stack.Backup == nil {
			return nil, invalid("the manifest of the stack %s has no `backup`", name)
		}
		wanted, err := fill(tx, stack)
		if err != nil {
			return nil, err
		}
		wanted.Stack, wanted.NodeID = stack.Name, node.ID
		if wanted.Target == "" {
			wanted.Target = stack.Backup.Target
		}
		*requestID, err = addBackupRequest(tx, wanted, node.Name)
		return []string{node.ID}, err
	})
	if err == nil {
		s.fleet.allIntentsChanged() // the node with the directory must allow the request
	}
	return err
}

// ExtractBackup also works for a stack that no longer exists.
func (s backupService) ExtractBackup(ctx context.Context, request *connect.Request[pb.ExtractBackupRequest]) (*connect.Response[pb.ExtractBackupResponse], error) {
	response, message := &pb.ExtractBackupResponse{}, request.Msg
	err := s.change(ctx, message, response, func(tx *store.Tx) ([]string, error) {
		node, err := tx.Node(message.GetNode())
		if err != nil {
			return nil, err
		}
		var stackNode string
		if stack, err := tx.Stack(message.GetStack()); err == nil {
			stackNode = stack.NodeID
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		// The caller sees the data of the stack and writes to any directory of the node.
		if err := errors.Join(callerOf(ctx).require(store.RoleAdmin, stackNode, message.GetStack()), callerOf(ctx).require(store.RoleAdmin, node.ID, "")); err != nil {
			return nil, connect.NewError(connect.CodePermissionDenied, errDenied)
		}
		if !node.Approved {
			return nil, invalid("the node %s is not approved", node.Name)
		}
		if err := checkDirectory(message.GetDirectory()); err != nil {
			return nil, err
		}
		backup, target, err := findBackup(tx, message.GetStack(), message.GetBackupId())
		if err != nil {
			return nil, err
		}
		response.RequestId, err = addBackupRequest(tx, store.BackupRequest{NodeID: node.ID, Target: target, BackupRequest: model.BackupRequest{
			Action: model.BackupExtract, Stack: message.GetStack(), BackupID: backup.ID, Node: node.Name, Directory: message.GetDirectory(),
		}}, node.Name)
		return []string{node.ID}, err
	})
	if err == nil {
		s.fleet.allIntentsChanged()
	}
	return connect.NewResponse(response), err
}

func checkDirectory(directory string) error {
	if !path.IsAbs(directory) || path.Clean(directory) != directory || directory == "/" {
		return invalid("the directory must be a clean absolute path below /")
	}
	return nil
}

func findBackup(tx *store.Tx, stack, id string) (model.Backup, string, error) {
	repositories, err := tx.BackupRepositories()
	if err != nil {
		return model.Backup{}, "", err
	}
	for _, repository := range repositories {
		if repository.Stack != stack {
			continue
		}
		index := slices.IndexFunc(repository.Status.Backups, func(backup model.Backup) bool { return backup.ID == id })
		if index >= 0 {
			return repository.Status.Backups[index], repository.Target, nil
		}
	}
	return model.Backup{}, "", store.ErrNotFound
}

// addBackupRequest allows one open request for each stack and node.
func addBackupRequest(tx *store.Tx, wanted store.BackupRequest, node string) (string, error) {
	requests, err := tx.BackupRequests()
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(requests, func(open store.BackupRequest) bool {
		return open.Stack == wanted.Stack && open.NodeID == wanted.NodeID && open.FinishedAt.IsZero()
	}) {
		return "", connect.NewError(connect.CodeFailedPrecondition, errors.New("the node "+node+" still works on an earlier request for the stack "+wanted.Stack))
	}
	wanted.ID = uuid.NewString()
	if err := tx.AddBackupRequest(wanted); err != nil {
		return "", err
	}
	message := "requested: " + strings.ToLower(string(wanted.Action))
	if wanted.BackupID != "" {
		message += " " + wanted.BackupID
	}
	if wanted.Directory != "" {
		message += " into " + wanted.Directory
	}
	return wanted.ID, tx.AddEvent(store.Event{Kind: "backup.requested", Node: node, Stack: wanted.Stack, Message: message})
}

func (s backupService) ListBackupTargets(ctx context.Context, _ *connect.Request[pb.ListBackupTargetsRequest]) (*connect.Response[pb.ListBackupTargetsResponse], error) {
	response := &pb.ListBackupTargetsResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		targets, err := tx.BackupTargets()
		if err != nil {
			return err
		}
		decoded, err := s.backupTargets(tx)
		if err != nil {
			return err
		}
		repositories, err := tx.BackupRepositories()
		if err != nil {
			return err
		}
		for _, target := range targets {
			view, err := targetView(tx, target.Name, decoded[target.Name], repositories)
			if err != nil {
				return err
			}
			response.Targets = append(response.Targets, view)
		}
		return nil
	})
	return connect.NewResponse(response), err
}

// targetView leaves out the secrets.
func targetView(tx *store.Tx, name string, target model.BackupTarget, repositories []store.BackupRepository) (*pb.BackupTarget, error) {
	view := &pb.BackupTarget{Name: name}
	switch {
	case target.Directory != nil:
		node, err := tx.Node(target.Directory.NodeID)
		if err != nil {
			return nil, err
		}
		view.Place = &pb.BackupTarget_Directory{Directory: &pb.DirectoryTarget{Node: node.Name, Directory: target.Directory.Directory, FilesystemUuid: target.Directory.FilesystemUUID}}
	case target.S3 != nil:
		view.Place = &pb.BackupTarget_S3{S3: &pb.S3Target{
			Endpoint: target.S3.Endpoint, Bucket: target.S3.Bucket, Prefix: target.S3.Prefix, Region: target.S3.Region, AccessKey: target.S3.AccessKey,
		}}
	case target.SFTP != nil:
		view.Place = &pb.BackupTarget_Sftp{Sftp: &pb.SftpTarget{
			Host: target.SFTP.Host, Port: uint32(target.SFTP.Port), User: target.SFTP.User, Directory: target.SFTP.Directory, HostKey: target.SFTP.HostKey,
		}}
	}
	for _, repository := range repositories {
		if repository.Target != name {
			continue
		}
		view.Repositories++
		stack, err := tx.Stack(repository.Stack)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if stack.Backup != nil && stack.Backup.Target == name {
			view.Stacks = append(view.Stacks, stack.Name)
		}
	}
	return view, nil
}

func (s backupService) SetBackupTarget(ctx context.Context, request *connect.Request[pb.SetBackupTargetRequest]) (*connect.Response[pb.SetBackupTargetResponse], error) {
	wanted, response := request.Msg.GetTarget(), &pb.SetBackupTargetResponse{}
	if !targetName.MatchString(wanted.GetName()) {
		return nil, invalid("the name of a target has 1 to 32 lowercase letters, digits or hyphens")
	}
	message, err := proto.MarshalOptions{Deterministic: true}.Marshal(request.Msg)
	if err != nil {
		return nil, err
	}
	// A plain hash of the request would let a reader of the database check a guess of the key.
	err = s.changeWithContent(ctx, request.Msg, s.secrets.derive("backup-target", message), response, func(tx *store.Tx) ([]string, error) {
		saved, err := s.backupTargets(tx)
		if err != nil {
			return nil, err
		}
		target, err := toTarget(tx, wanted, saved[wanted.GetName()])
		if err != nil {
			return nil, err
		}
		content, err := json.Marshal(target)
		if err != nil {
			return nil, err
		}
		if err := tx.SaveBackupTarget(store.BackupTarget{Name: wanted.GetName(), Content: s.secrets.seal(backupTargetName+wanted.GetName(), content)}); err != nil {
			return nil, err
		}
		return nil, tx.AddEvent(store.Event{Kind: "backup.target", Message: "saved the backup target " + wanted.GetName()})
	})
	if err == nil {
		s.fleet.allIntentsChanged()
	}
	return connect.NewResponse(response), err
}

// toTarget checks a target. An empty secret means the saved one.
func toTarget(tx *store.Tx, wanted *pb.BackupTarget, saved model.BackupTarget) (target model.BackupTarget, err error) {
	switch place := wanted.GetPlace().(type) {
	case *pb.BackupTarget_Directory:
		node, err := tx.Node(place.Directory.GetNode())
		if errors.Is(err, store.ErrNotFound) {
			return target, invalid("the node %q does not exist", place.Directory.GetNode())
		}
		if err != nil {
			return target, err
		}
		if !filesystemUUID.MatchString(place.Directory.GetFilesystemUuid()) {
			return target, invalid("the target needs the UUID of its filesystem. Run on the node: sudo firekeeper-agent backup-target create DIRECTORY")
		}
		target.Directory = &model.DirectoryTarget{NodeID: node.ID, Directory: place.Directory.GetDirectory(), FilesystemUUID: place.Directory.GetFilesystemUuid()}
		return target, checkDirectory(place.Directory.GetDirectory())
	case *pb.BackupTarget_S3:
		target.S3 = &model.S3Target{
			Endpoint: place.S3.GetEndpoint(), Bucket: place.S3.GetBucket(), Prefix: place.S3.GetPrefix(), Region: place.S3.GetRegion(),
			AccessKey: place.S3.GetAccessKey(), SecretKey: place.S3.GetSecretKey(),
		}
		if target.S3.SecretKey == "" && saved.S3 != nil && saved.S3.Endpoint == target.S3.Endpoint {
			target.S3.SecretKey = saved.S3.SecretKey
		}
		if target.S3.Endpoint == "" || target.S3.Bucket == "" || target.S3.AccessKey == "" || target.S3.SecretKey == "" {
			return target, invalid("an S3 target needs an endpoint, a bucket, an access key and a secret key")
		}
		return target, nil
	case *pb.BackupTarget_Sftp:
		target.SFTP = &model.SFTPTarget{
			Host: place.Sftp.GetHost(), Port: int(place.Sftp.GetPort()), User: place.Sftp.GetUser(), Directory: place.Sftp.GetDirectory(),
			PrivateKey: place.Sftp.GetPrivateKey(), HostKey: strings.TrimSpace(place.Sftp.GetHostKey()),
		}
		if target.SFTP.Port == 0 {
			target.SFTP.Port = 22
		}
		if target.SFTP.PrivateKey == "" && saved.SFTP != nil && saved.SFTP.Host == target.SFTP.Host {
			target.SFTP.PrivateKey = saved.SFTP.PrivateKey
		}
		return target, checkSFTP(target.SFTP)
	}
	return target, invalid("a target needs a directory, S3 or SFTP")
}

func checkSFTP(target *model.SFTPTarget) error {
	if target.Host == "" || strings.ContainsAny(target.Host, " \t\r\n,") || target.Port > 65535 || target.User == "" || target.Directory == "" {
		return invalid("an SFTP target needs a host, a user and a directory")
	}
	if _, err := ssh.ParseRawPrivateKey([]byte(target.PrivateKey)); err != nil {
		return invalid("the private key of the SFTP target cannot be used: %v", err)
	}
	key, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(target.HostKey))
	if err != nil || len(rest) > 0 {
		return invalid("the host key must be one public key of the server, such as \"ssh-ed25519 AAAA...\". Get it with: ssh-keyscan -t ed25519 HOST")
	}
	// The user can paste a line of ssh-keyscan, which starts with the host.
	target.HostKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	return nil
}

func (s backupService) RemoveBackupTarget(ctx context.Context, request *connect.Request[pb.RemoveBackupTargetRequest]) (*connect.Response[pb.RemoveBackupTargetResponse], error) {
	name, response := request.Msg.GetName(), &pb.RemoveBackupTargetResponse{}
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		repositories, err := tx.BackupRepositories()
		if err != nil {
			return nil, err
		}
		view, err := targetView(tx, name, model.BackupTarget{}, repositories)
		if err != nil {
			return nil, err
		}
		if len(view.Stacks) > 0 {
			return nil, invalid("these stacks still use the target: %s", strings.Join(view.Stacks, ", "))
		}
		if view.Repositories != request.Msg.GetRepositories() {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the target holds backups. Firekeeper forgets their keys, so nobody can read them any more"))
		}
		if err := tx.RemoveBackupTarget(name); err != nil {
			return nil, err
		}
		return nil, tx.AddEvent(store.Event{Kind: "backup.target", Message: "removed the backup target " + name})
	})
	if err == nil {
		s.fleet.allIntentsChanged()
	}
	return connect.NewResponse(response), err
}
