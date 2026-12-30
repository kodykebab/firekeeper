package controller

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/github"
	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/source"
	"github.com/kodykebab/firekeeper/internal/wire"
)

type gitHubService struct{ *Controller }

func (s gitHubService) Get(ctx context.Context, _ *connect.Request[pb.GitHubServiceGetRequest]) (*connect.Response[pb.GitHubServiceGetResponse], error) {
	response := &pb.GitHubServiceGetResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		token, err := tx.GitHubToken()
		if err != nil {
			return err
		}
		response.Connected = token != nil
		response.CommitStatuses, err = tx.SendsCommitStatuses()
		return err
	})
	if response.CommitStatuses {
		s.commits.statusProblems.Range(func(_, problem any) bool {
			response.StatusProblems = append(response.StatusProblems, problem.(string))
			return true
		})
		slices.Sort(response.StatusProblems)
	}
	return connect.NewResponse(response), err
}

// SetCommitStatuses may run twice without harm, so it needs no request record.
func (s gitHubService) SetCommitStatuses(ctx context.Context, request *connect.Request[pb.SetCommitStatusesRequest]) (*connect.Response[pb.SetCommitStatusesResponse], error) {
	enabled := request.Msg.GetEnabled()
	err := s.store.Write(ctx, callerOf(ctx).Name, func(tx *store.Tx) error {
		before, err := tx.SendsCommitStatuses()
		if err != nil || before == enabled {
			return err
		}
		event := store.Event{Kind: "github.statuses", Message: "GitHub gets no result of a deploy any more"}
		if enabled {
			event.Message = "GitHub shows the result of each deploy next to its commit"
		}
		if err := tx.SetCommitStatuses(enabled); errors.Is(err, store.ErrNotFound) {
			return invalid("the commit statuses need a token for GitHub")
		} else if err != nil {
			return err
		}
		return tx.AddEvent(event)
	})
	return connect.NewResponse(&pb.SetCommitStatusesResponse{}), err
}

// Connect may run twice without harm, so it needs no request record. The same holds for Disconnect.
func (s gitHubService) Connect(ctx context.Context, request *connect.Request[pb.GitHubServiceConnectRequest]) (*connect.Response[pb.GitHubServiceConnectResponse], error) {
	token := strings.TrimSpace(request.Msg.GetToken())
	if token == "" || len(token) > 1024 || strings.ContainsFunc(token, func(letter rune) bool { return letter <= ' ' || letter > '~' }) {
		return nil, invalid("this is not a token of GitHub")
	}
	if err := (github.Account{URL: s.gitHubURL(), Token: token}).Check(ctx); err != nil {
		if errors.Is(err, github.ErrToken) {
			return nil, invalid("%v", err)
		}
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}
	return connect.NewResponse(&pb.GitHubServiceConnectResponse{}), s.saveToken(ctx, s.secrets.seal(gitHubTokenName, []byte(token)),
		store.Event{Kind: "github.connected", Message: "saved a token for the repositories on GitHub"})
}

func (s gitHubService) Disconnect(ctx context.Context, _ *connect.Request[pb.GitHubServiceDisconnectRequest]) (*connect.Response[pb.GitHubServiceDisconnectResponse], error) {
	return connect.NewResponse(&pb.GitHubServiceDisconnectResponse{}), s.saveToken(ctx, nil,
		store.Event{Kind: "github.disconnected", Message: "removed the token for the repositories on GitHub"})
}

func (s gitHubService) saveToken(ctx context.Context, encrypted []byte, event store.Event) error {
	err := s.store.Write(ctx, callerOf(ctx).Name, func(tx *store.Tx) error {
		return errors.Join(tx.SaveGitHubToken(encrypted), tx.AddEvent(event))
	})
	s.commits.lookNow()
	return err
}

// Inspect asks GitHub a few times, so a person starts it and no page repeats it.
func (s gitHubService) Inspect(ctx context.Context, request *connect.Request[pb.InspectRequest]) (*connect.Response[pb.InspectResponse], error) {
	repository, directory := request.Msg.GetRepository(), request.Msg.GetDirectory()
	if err := manifest.CheckRepository(repository, directory); err != nil {
		return nil, invalid("%v", err)
	}
	account, err := s.gitHubAccount(ctx)
	if err != nil {
		return nil, err
	}
	response, err := inspect(ctx, account, repository, request.Msg.GetBranch(), directory)
	if isRefusal(err) {
		return nil, invalid("%v", err)
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}
	return connect.NewResponse(response), nil
}

func inspect(ctx context.Context, account github.Account, repository, branch, directory string) (*pb.InspectResponse, error) {
	commit, err := account.Commit(ctx, repository, branch)
	if err != nil {
		return nil, err
	}
	entries, err := account.Directory(ctx, repository, commit, directory)
	if err != nil {
		return nil, err
	}
	var files, directories []string
	for _, entry := range entries {
		switch {
		case entry.Type == "file":
			files = append(files, entry.Name)
		case entry.Type == "dir" && !strings.HasPrefix(entry.Name, "."):
			directories = append(directories, path.Join(directory, entry.Name))
		}
	}
	read := func(name string) ([]byte, error) {
		return account.File(ctx, repository, commit, path.Join(directory, name))
	}
	found, err := source.Inspect(files, read)
	if err != nil {
		return nil, err
	}
	response := &pb.InspectResponse{HasDockerfile: found.Dockerfile, Language: found.Language, Functions: found.Functions, Port: uint32(found.Port), MemoryMib: int32(found.MemoryMiB)}
	for _, need := range found.Needs {
		response.Needs = append(response.Needs, &pb.DatabaseNeed{Database: pb.Database(pb.Database_value["DATABASE_"+strings.ToUpper(string(need.Database))]), File: need.File})
	}
	if found.ComposeFile != "" {
		content, err := read(found.ComposeFile)
		if err != nil {
			return nil, err
		}
		response.Compose = &pb.ComposeFile{Name: found.ComposeFile, Content: strings.ToValidUTF8(string(content), "")}
	}
	if !found.Buildable() {
		response.Directories = directories
	}
	return response, nil
}

// BuildCommit forgets the source of the last build, so the next look builds the newest commit.
func (s deployService) BuildCommit(ctx context.Context, request *connect.Request[pb.BuildCommitRequest]) (*connect.Response[pb.BuildCommitResponse], error) {
	response := &pb.BuildCommitResponse{}
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		workload, _, err := s.deployable(ctx, tx, request.Msg.GetWorkloadId(), store.RoleOperator)
		if err != nil {
			return nil, err
		}
		if repositoryOf(workload.Intent) == nil {
			return nil, invalid("%s/%s has no repository in its manifest", workload.Intent.Stack, workload.Intent.Name)
		}
		saved, err := tx.Commits()
		if err != nil {
			return nil, err
		}
		commit := saved[workload.Intent.WorkloadID]
		if commit.Unconfirmed && s.buildingCommit(workload.Intent.WorkloadID) {
			return nil, invalid("a pre-deploy command is in progress")
		}
		commit.WorkloadID, commit.Source, commit.Unconfirmed = workload.Intent.WorkloadID, "", false
		return nil, tx.SaveCommit(commit)
	})
	s.commits.lookNow()
	return connect.NewResponse(response), err
}

// commitView returns nil for an app without a repository.
func (s deployService) commitView(tx *store.Tx, intent model.Intent) (*pb.Commit, error) {
	repository := repositoryOf(intent)
	if repository == nil {
		return nil, nil
	}
	saved, err := tx.Commits()
	if err != nil {
		return nil, err
	}
	commit := saved[intent.WorkloadID]
	view := &pb.Commit{
		Repository: repository.Name, Branch: repository.Branch, Directory: repository.Directory, PullRequest: int32(repository.PullRequest), Id: commit.ID, Problem: commit.Problem,
		TriedAt: wire.FromTime(commit.TriedAt), RetryAt: wire.FromTime(commit.RetryAt),
	}
	if commit.WaitingFor != "" {
		if checks := intent.Container.Build.WaitFor; checks != nil && commit.Source == sourceOf(intent) {
			view.WaitingFor = commit.WaitingFor
			view.WaitUntil = wire.FromTime(commit.TriedAt.Add(time.Duration(checks.Timeout)))
		} else {
			view.Id, view.TriedAt = "", nil
		}
	}
	if commit.Refusal != "" {
		view.Problem = commit.Refusal
	}
	view.Building = s.buildingCommit(intent.WorkloadID)
	if view.Building && commit.Unconfirmed {
		view.Problem = ""
	}
	return view, nil
}
