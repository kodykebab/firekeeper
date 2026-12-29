package controller

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/github"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

type gitHubService struct{ *Controller }

func (s gitHubService) Get(ctx context.Context, _ *connect.Request[pb.GitHubServiceGetRequest]) (*connect.Response[pb.GitHubServiceGetResponse], error) {
	account, err := s.gitHubAccount(ctx)
	return connect.NewResponse(&pb.GitHubServiceGetResponse{Connected: account.Token != ""}), err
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
		commit.WorkloadID, commit.Source = workload.Intent.WorkloadID, ""
		return nil, tx.SaveCommit(commit)
	})
	s.commits.lookNow()
	return connect.NewResponse(response), err
}

func (s deployService) GetCommitLog(ctx context.Context, request *connect.Request[pb.GetCommitLogRequest]) (*connect.Response[pb.GetCommitLogResponse], error) {
	response := &pb.GetCommitLogResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		workload, _, err := s.deployable(ctx, tx, request.Msg.GetWorkloadId(), store.RoleOperator)
		if err != nil {
			return err
		}
		response.Log, err = tx.CommitLog(workload.Intent.WorkloadID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	})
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
	if commit.Refusal != "" {
		view.Problem = commit.Refusal
	}
	_, view.Building = s.commits.building.Load(intent.WorkloadID)
	return view, nil
}
