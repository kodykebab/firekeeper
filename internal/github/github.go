// Package github reads repositories through the API of GitHub. The only thing that it writes is the status of a commit.
package github

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// URL is the address of the public API.
const URL = "https://api.github.com"

const (
	callTimeout   = 15 * time.Second
	maximumAnswer = 4 << 20
	maximumDetail = 200 // letters
)

// ErrToken means that GitHub does not accept the token.
var ErrToken = errors.New("GitHub refuses the token")

var errLimit = errors.New("GitHub accepts no more calls for now")

// Refusal is an answer of GitHub that a repeat does not change.
type Refusal string

func (r Refusal) Error() string { return string(r) }

// Account calls the API. Without a token, it reaches only public repositories, 60 times an hour.
type Account struct {
	URL   string
	Token string
}

// Check reports whether GitHub accepts the token.
func (a Account) Check(ctx context.Context) error {
	_, err := a.read(ctx, "/rate_limit", "application/vnd.github+json")
	return err
}

var commitID = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// Commit returns the newest commit of a branch. An empty name means the default branch.
func (a Account) Commit(ctx context.Context, repository, branch string) (string, error) {
	reference := "HEAD"
	if branch != "" {
		reference = "heads/" + branch
	}
	content, err := a.read(ctx, "/repos/"+repository+"/commits/"+url.PathEscape(reference), "application/vnd.github.sha")
	var status statusError
	switch {
	case errors.As(err, &status) && status == http.StatusUnprocessableEntity:
		return "", Refusal("the repository " + repository + " has no branch " + branch)
	case errors.As(err, &status) && status == http.StatusNotFound:
		return "", Refusal("GitHub shows no repository " + repository + ". A private one needs a token that can read it")
	case err != nil:
		return "", err
	}
	if commit := string(content); commitID.MatchString(commit) {
		return commit, nil
	}
	return "", errors.New("GitHub sent no commit")
}

// CommitDetails says what a commit is about.
type CommitDetails struct {
	Title  string
	Author string
}

// Details returns the first line of the message and the author of a commit.
func (a Account) Details(ctx context.Context, repository, commit string) (CommitDetails, error) {
	content, err := a.read(ctx, "/repos/"+repository+"/git/commits/"+commit, "application/vnd.github+json")
	if err != nil {
		return CommitDetails{}, err
	}
	var answer struct {
		Message string
		Author  struct{ Name string }
	}
	if err := json.Unmarshal(content, &answer); err != nil {
		return CommitDetails{}, err
	}
	title, _, _ := strings.Cut(answer.Message, "\n")
	return CommitDetails{Title: shorten(strings.TrimSpace(title)), Author: shorten(answer.Author.Name)}, nil
}

func shorten(text string) string {
	if letters := []rune(text); len(letters) > maximumDetail {
		return string(letters[:maximumDetail-1]) + "…"
	}
	return text
}

// PullRequest is a change that somebody proposes.
type PullRequest struct {
	Number int
	Title  string
	State  string
	Head   struct {
		SHA  string
		Repo *struct {
			FullName string `json:"full_name"`
		}
	}
}

// IsOpen reports whether nobody merged or closed it.
func (p PullRequest) IsOpen() bool { return p.State == "open" }

// IsClosed reports whether somebody merged or closed it.
func (p PullRequest) IsClosed() bool { return p.State == "closed" }

// IsFrom reports whether the change is in the repository itself, so its author may push there.
func (p PullRequest) IsFrom(repository string) bool {
	return p.Head.Repo != nil && strings.EqualFold(p.Head.Repo.FullName, repository)
}

// CanTest requires a known head in this repository and an immutable commit ID.
func (p PullRequest) CanTest(repository string) bool {
	return p.Number > 0 && p.IsOpen() && p.IsFrom(repository) && commitID.MatchString(p.Head.SHA)
}

// PullRequests returns the newest open ones that go into a branch. An empty name means every branch.
func (a Account) PullRequests(ctx context.Context, repository, branch string) (requests []PullRequest, err error) {
	query := url.Values{"state": {"open"}, "sort": {"created"}, "direction": {"desc"}, "per_page": {"100"}}
	if branch != "" {
		query.Set("base", branch)
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	for page := 1; ; page++ {
		query.Set("page", strconv.Itoa(page))
		var batch []PullRequest
		if err := a.readObject(ctx, "/repos/"+repository+"/pulls?"+query.Encode(), &batch); err != nil {
			return nil, err
		}
		for _, request := range batch {
			if request.CanTest(repository) {
				request.Title = shorten(request.Title)
				requests = append(requests, request)
			}
		}
		if len(batch) < 100 {
			return requests, nil
		}
	}
}

// PullRequest returns one pull request.
func (a Account) PullRequest(ctx context.Context, repository string, number int) (request PullRequest, err error) {
	err = a.readObject(ctx, fmt.Sprintf("/repos/%s/pulls/%d", repository, number), &request)
	return request, err
}

func (a Account) readObject(ctx context.Context, path string, target any) error {
	content, err := a.read(ctx, path, "application/vnd.github+json")
	if status := statusError(0); errors.As(err, &status) && status == http.StatusNotFound {
		return Refusal("GitHub shows no such pull request. A private repository needs a token with the permission to read pull requests")
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(content, target)
}

// File returns the content of a small file at a commit, or nil when there is none.
func (a Account) File(ctx context.Context, repository, commit, name string) ([]byte, error) {
	path := (&url.URL{Path: "/repos/" + repository + "/contents/" + name}).EscapedPath()
	content, err := a.read(ctx, path+"?ref="+commit, "application/vnd.github.raw+json")
	if status := statusError(0); errors.As(err, &status) && status == http.StatusNotFound {
		return nil, nil
	}
	return content, err
}

// Entry is a file or a directory of a repository.
type Entry struct {
	Name string
	Type string
}

// Directory lists a directory at a commit. Empty means the top of the repository.
func (a Account) Directory(ctx context.Context, repository, commit, directory string) (entries []Entry, err error) {
	path := (&url.URL{Path: "/repos/" + repository + "/contents/" + directory}).EscapedPath()
	content, err := a.read(ctx, path+"?ref="+commit, "application/vnd.github+json")
	if status := statusError(0); errors.As(err, &status) && status == http.StatusNotFound {
		return nil, Refusal("the repository " + repository + " has no directory " + directory)
	}
	if err != nil {
		return nil, err
	}
	if len(content) == 0 || content[0] != '[' {
		return nil, Refusal(directory + " is a file and not a directory")
	}
	return entries, json.Unmarshal(content, &entries)
}

// Status is the mark that GitHub shows next to a commit. A newer one with the same context replaces it.
type Status struct {
	State       string `json:"state"`
	Context     string `json:"context"`
	Description string `json:"description"`
	TargetURL   string `json:"target_url,omitempty"`
}

// ErrStatus means that GitHub takes no status for this commit, such as after too many of them.
var ErrStatus = errors.New("GitHub takes no status for this commit")

// SetStatus may run twice without harm.
func (a Account) SetStatus(ctx context.Context, repository, commit string, status Status) error {
	body, err := json.Marshal(status)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	response, err := a.send(ctx, http.MethodPost, "/repos/"+repository+"/statuses/"+commit, "application/vnd.github+json", body)
	const permission = "The token needs the permission Commit statuses with Read and write"
	code, refusal := statusError(0), Refusal("")
	switch {
	case errors.As(err, &code) && code == http.StatusUnprocessableEntity:
		return ErrStatus
	case errors.As(err, &code) && code == http.StatusNotFound:
		return Refusal("GitHub takes no status for " + repository + ". " + permission)
	case errors.As(err, &refusal):
		return Refusal(string(refusal) + ". " + permission)
	case err != nil:
		return err
	}
	return response.Body.Close()
}

// IsPrivate reports whether only invited people can see the repository.
func (a Account) IsPrivate(ctx context.Context, repository string) (bool, error) {
	content, err := a.read(ctx, "/repos/"+repository, "application/vnd.github+json")
	if err != nil {
		return false, err
	}
	var answer struct{ Visibility string }
	return json.Unmarshal(content, &answer) == nil && answer.Visibility == "private", nil
}

// Archive returns the files of a commit as a tar archive with one top directory. The context limits the whole download.
func (a Account) Archive(ctx context.Context, repository, commit string) (io.ReadCloser, error) {
	response, err := a.send(ctx, http.MethodGet, "/repos/"+repository+"/tarball/"+commit, "application/vnd.github+json", nil)
	if err != nil {
		return nil, err
	}
	content, err := gzip.NewReader(response.Body)
	if err != nil {
		return nil, errors.Join(err, response.Body.Close())
	}
	return struct {
		io.Reader
		io.Closer
	}{content, response.Body}, nil
}

func (a Account) read(ctx context.Context, path, accept string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	response, err := a.send(ctx, http.MethodGet, path, accept, nil)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	return io.ReadAll(http.MaxBytesReader(nil, response.Body, maximumAnswer))
}

type statusError int

func (s statusError) Error() string { return fmt.Sprintf("GitHub answered with the status %d", int(s)) }

func (a Account) send(ctx context.Context, method, path, accept string, body []byte) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, a.URL+path, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("the name of the repository is not valid")
	}
	request.Header.Set("Accept", accept)
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	request.Header.Set("User-Agent", "firekeeper")
	if a.Token != "" {
		request.Header.Set("Authorization", "Bearer "+a.Token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		// The error of the client has the whole URL, and the one of a download holds a token.
		if failed, ok := errors.AsType[*url.Error](err); ok {
			err = failed.Err
		}
		return nil, fmt.Errorf("cannot reach GitHub: %w", err)
	}
	if response.StatusCode == http.StatusOK || response.StatusCode == http.StatusCreated {
		return response, nil
	}
	defer response.Body.Close()
	return nil, problem(response)
}

func problem(response *http.Response) error {
	switch {
	case response.StatusCode == http.StatusUnauthorized:
		return ErrToken
	case response.Header.Get("X-RateLimit-Remaining") == "0" || response.StatusCode == http.StatusTooManyRequests:
		return errLimit
	case response.StatusCode == http.StatusForbidden:
		var answer struct{ Message string }
		json.NewDecoder(io.LimitReader(response.Body, maximumAnswer)).Decode(&answer)
		if strings.Contains(strings.ToLower(answer.Message), "rate limit") {
			return errLimit // the limit for many calls at once has no other sign
		}
		return Refusal("GitHub refuses the call: " + strings.TrimSpace(answer.Message))
	}
	return statusError(response.StatusCode)
}
