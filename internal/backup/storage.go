package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/kopia/kopia/repo/blob"
	"github.com/kopia/kopia/repo/blob/retrying"
	"github.com/kopia/kopia/repo/blob/s3"
	"github.com/kopia/kopia/repo/blob/sftp"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/kodykebab/firekeeper/internal/model"
)

// agentStorageType is the name of the storage in the configuration of Kopia.
const agentStorageType = "firekeeper"

type agentOptions struct {
	Socket string `json:"socket"`
}

func init() {
	blob.AddSupportedStorage(agentStorageType, agentOptions{}, func(_ context.Context, options *agentOptions, _ bool) (blob.Storage, error) {
		return retrying.NewWrapper(agentStorage{agent: dialAgent(options.Socket), options: *options}), nil
	})
}

// agentStorage keeps the blobs of a repository in a directory of a node. The agent knows which one.
type agentStorage struct {
	blob.DefaultProviderImplementation
	agent   agentClient
	options agentOptions
}

func blobPath(id blob.ID) string { return blobsPath + url.PathEscape(string(id)) }

func (s agentStorage) call(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	response, err := s.agent.call(ctx, method, path, body)
	var status StatusError
	if errors.As(err, &status) {
		switch status.Code {
		case http.StatusNotFound:
			return nil, blob.ErrBlobNotFound
		case http.StatusRequestedRangeNotSatisfiable:
			return nil, blob.ErrInvalidRange
		}
	}
	return response, err
}

func (s agentStorage) metadata(response *http.Response, err error) (metadata blob.Metadata, _ error) {
	if err != nil {
		return metadata, err
	}
	defer response.Body.Close()
	return metadata, json.NewDecoder(response.Body).Decode(&metadata)
}

func (s agentStorage) PutBlob(ctx context.Context, id blob.ID, data blob.Bytes, options blob.PutOptions) error {
	if options.HasRetentionOptions() || options.DoNotRecreate {
		return blob.ErrUnsupportedPutBlobOption
	}
	if !options.SetModTime.IsZero() {
		return blob.ErrSetTimeUnsupported
	}
	var content bytes.Buffer
	if _, err := data.WriteTo(&content); err != nil {
		return err
	}
	metadata, err := s.metadata(s.call(ctx, http.MethodPut, blobPath(id), &content))
	if err == nil && options.GetModTime != nil {
		*options.GetModTime = metadata.Timestamp
	}
	return err
}

func (s agentStorage) GetBlob(ctx context.Context, id blob.ID, offset, length int64, output blob.OutputBuffer) error {
	output.Reset()
	response, err := s.call(ctx, http.MethodGet, fmt.Sprintf("%s?offset=%d&length=%d", blobPath(id), offset, length), nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if _, err := io.Copy(output, response.Body); err != nil {
		return err
	}
	return blob.EnsureLengthExactly(output.Length(), length)
}

func (s agentStorage) GetMetadata(ctx context.Context, id blob.ID) (blob.Metadata, error) {
	return s.metadata(s.call(ctx, http.MethodGet, blobPath(id)+"?metadata=true", nil))
}

func (s agentStorage) DeleteBlob(ctx context.Context, id blob.ID) error {
	response, err := s.call(ctx, http.MethodDelete, blobPath(id), nil)
	if err != nil {
		return err
	}
	return response.Body.Close()
}

func (s agentStorage) ListBlobs(ctx context.Context, prefix blob.ID, found func(blob.Metadata) error) error {
	response, err := s.call(ctx, http.MethodGet, blobsPath+"?prefix="+url.QueryEscape(string(prefix)), nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	var list []blob.Metadata
	// An array that ends early does not decode, so a lost connection never looks like a short list.
	if err := json.NewDecoder(response.Body).Decode(&list); err != nil {
		return err
	}
	for _, metadata := range list {
		if err := found(metadata); err != nil {
			return err
		}
	}
	return nil
}

func (s agentStorage) ConnectionInfo() blob.ConnectionInfo {
	return blob.ConnectionInfo{Type: agentStorageType, Config: &s.options}
}

func (s agentStorage) Close(context.Context) error {
	s.agent.http.CloseIdleConnections()
	return nil
}

func (s agentStorage) DisplayName() string { return "the agent" }

// connection returns where the repository is, in the form that Kopia saves in its configuration.
func (h *Helper) connection(repository model.BackupRepository) blob.ConnectionInfo {
	switch {
	case repository.S3 != nil:
		target := repository.S3
		endpoint, plain := strings.CutPrefix(target.Endpoint, "http://")
		return blob.ConnectionInfo{Type: "s3", Config: &s3.Options{
			BucketName: target.Bucket, Prefix: target.Prefix + repository.Path + "/", Region: target.Region,
			Endpoint: strings.TrimPrefix(endpoint, "https://"), DoNotUseTLS: plain,
			AccessKeyID: target.AccessKey, SecretAccessKey: target.SecretKey,
		}}
	case repository.SFTP != nil:
		target := repository.SFTP
		return blob.ConnectionInfo{Type: "sftp", Config: &sftp.Options{
			Path: path.Join(target.Directory, repository.Path), Host: target.Host, Port: target.Port, Username: target.User, KeyData: target.PrivateKey,
			KnownHostsData: knownhosts.Normalize(net.JoinHostPort(target.Host, strconv.Itoa(target.Port))) + " " + target.HostKey + "\n",
		}}
	}
	return blob.ConnectionInfo{Type: agentStorageType, Config: &agentOptions{Socket: h.socket()}}
}
