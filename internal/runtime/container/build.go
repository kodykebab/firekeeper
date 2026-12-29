package container

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/registry"
	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/runtime"
)

// keepBuild is how long the layers of the newest build stay for the next one.
const keepBuild = 7 * 24 * time.Hour

const cleanBuildTimeout = time.Minute

// Build implements runtime.Containers.
func (d *Driver) Build(ctx context.Context, request runtime.BuildRequest) (string, error) {
	repository := d.registry.Address + "/" + request.WorkloadID
	image := repository + ":" + request.ID
	source, dockerfile := request.Archive, request.Dockerfile
	if request.Buildpacks {
		withDockerfile, err := withBuildpacks(source, request.Environment)
		if err != nil {
			return "", err
		}
		source, dockerfile = withDockerfile, buildpacksName
		defer func() {
			clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanBuildTimeout)
			defer cancel()
			if err := d.removeStages(clean); err != nil {
				fmt.Fprintln(request.Log, "The node could not delete the layers of the build:", err)
			}
		}()
	}
	result, err := d.client.ImageBuild(ctx, source, client.ImageBuildOptions{
		Tags: []string{image}, Dockerfile: dockerfile, Remove: true, ForceRemove: true,
		// Equal limits switch swap off.
		Memory: request.MemoryBytes, MemorySwap: request.MemoryBytes,
	})
	if err != nil {
		return "", err
	}
	defer result.Body.Close()
	if err := copyMessages(request.Log, result.Body); err != nil {
		return "", fmt.Errorf("the build failed: %w", err)
	}
	digest, err := d.push(ctx, image)
	if err != nil {
		return "", fmt.Errorf("the image was not saved: %w", err)
	}
	if err := d.forgetBuilds(ctx, repository, image); err != nil {
		fmt.Fprintln(request.Log, "The node could not delete the image of an earlier build:", err)
	}
	return digest, nil
}

// forgetBuilds removes the tags of earlier builds. The newest of each workload stays for a while, because its layers make
// the next build fast.
func (d *Driver) forgetBuilds(ctx context.Context, repository, newest string) error {
	images, err := d.client.ImageList(ctx, client.ImageListOptions{})
	if err != nil {
		return err
	}
	for _, found := range images.Items {
		old := time.Since(time.Unix(found.Created, 0)) > keepBuild
		var names []string
		kept := false
		for _, tag := range found.RepoTags {
			switch {
			case d.isBuilt(tag) && !d.isBuildTag(tag):
			case tag != newest && d.isBuildTag(tag) && (old || strings.HasPrefix(tag, repository+":")):
				names = append(names, tag)
			default:
				kept = true
			}
		}
		if len(names) > 0 && !kept {
			// Podman keeps an image that was also pulled, until this name is gone too.
			for _, digest := range found.RepoDigests {
				if d.isBuilt(digest) {
					names = append(names, digest)
				}
			}
		}
		for _, name := range names {
			// The runtime refuses while a container needs the image. Then a later build or the end of the container removes it.
			if err := d.removeBuilt(ctx, name); err != nil && !errdefs.IsConflict(err) && !errdefs.IsNotFound(err) {
				return err
			}
		}
	}
	return nil
}

func (d *Driver) push(ctx context.Context, image string) (digest string, err error) {
	login, err := d.login()
	if err != nil {
		return "", err
	}
	response, err := d.client.ImagePush(ctx, image, client.ImagePushOptions{RegistryAuth: login})
	if err != nil {
		return "", err
	}
	defer response.Close()
	if err := copyMessages(io.Discard, response); err != nil {
		return "", err
	}
	return d.pushedDigest(ctx, image)
}

// pushedDigest asks the registry, because the runtimes report the digest in different ways.
func (d *Driver) pushedDigest(ctx context.Context, image string) (string, error) {
	path := strings.TrimPrefix(image, d.registry.Address+"/")
	repository, tag, _ := strings.Cut(path, ":")
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, "http://"+d.registry.Address+"/v2/"+repository+"/manifests/"+tag, nil)
	if err != nil {
		return "", err
	}
	request.SetBasicAuth("firekeeper", d.registry.Password)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", err
	}
	response.Body.Close()
	digest := response.Header.Get("Docker-Content-Digest")
	if response.StatusCode != http.StatusOK || digest == "" {
		return "", fmt.Errorf("the registry answers with status %d", response.StatusCode)
	}
	return digest, nil
}

func (d *Driver) login() (string, error) {
	content, err := json.Marshal(registry.AuthConfig{Username: "firekeeper", Password: d.registry.Password, ServerAddress: d.registry.Address})
	return base64.URLEncoding.EncodeToString(content), err
}

// removeBuilt removes an image and the images of its build steps. It fails while a container needs the image. Docker can
// remove the steps itself, but then it leaves some behind and deletes others that a newer build still uses.
func (d *Driver) removeBuilt(ctx context.Context, image string) error {
	steps := d.buildSteps(ctx, image)
	if _, err := d.client.ImageRemove(ctx, image, client.ImageRemoveOptions{}); err != nil {
		return err
	}
	images, err := d.client.ImageList(ctx, client.ImageListOptions{})
	if err != nil {
		return err
	}
	var needed []string
	for _, found := range images.Items {
		if slices.ContainsFunc(found.RepoTags, d.isBuilt) {
			needed = append(needed, d.buildSteps(ctx, found.ID)...)
		}
	}
	for _, step := range steps {
		if !slices.Contains(needed, step) {
			d.client.ImageRemove(ctx, step, client.ImageRemoveOptions{})
		}
	}
	return nil
}

// buildSteps lists the unnamed images below an image, the newest first. Only the node that built the image has them.
func (d *Driver) buildSteps(ctx context.Context, image string) []string {
	var steps []string
	for {
		var content bytes.Buffer
		details, err := d.client.ImageInspect(ctx, image, client.ImageInspectWithRawResponse(&content))
		if err != nil || len(steps) > 0 && len(details.RepoTags)+len(details.RepoDigests) > 0 {
			return steps[:max(len(steps)-1, 0)]
		}
		// The client library leaves this field out.
		var above struct{ Parent string }
		if err := json.Unmarshal(content.Bytes(), &above); err != nil || above.Parent == "" {
			return steps
		}
		image = above.Parent
		steps = append(steps, image)
	}
}

// isBuildTag tells the tag of a build from the digest of a pull. The runtimes list both as tags.
func (d *Driver) isBuildTag(name string) bool {
	return d.isBuilt(name) && !strings.Contains(name, "@")
}

func (d *Driver) isBuilt(image string) bool {
	return d.registry.Address != "" && strings.HasPrefix(image, d.registry.Address+"/")
}

// pullBuilt pulls from the loopback address. The compatible call of Podman insists on TLS, so its own call comes first.
func (d *Driver) pullBuilt(ctx context.Context, image string) error {
	login, err := d.login()
	if err != nil {
		return err
	}
	query := url.Values{"reference": {image}, "tlsVerify": {"false"}, "quiet": {"true"}}
	response, err := d.request(ctx, http.MethodPost, "/v4.0.0/libpod/images/pull?"+query.Encode(), http.Header{"X-Registry-Auth": {login}})
	if err != nil {
		return err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
		return copyMessages(io.Discard, response.Body)
	case http.StatusNotFound: // this is Docker
		return d.pullWithLogin(ctx, image, login)
	}
	content, _ := io.ReadAll(io.LimitReader(response.Body, 4<<10))
	return fmt.Errorf("the runtime answers with status %d: %s", response.StatusCode, content)
}

func (d *Driver) pullWithLogin(ctx context.Context, image, login string) error {
	response, err := d.client.ImagePull(ctx, image, client.ImagePullOptions{RegistryAuth: login})
	if err != nil {
		return refused(err)
	}
	defer response.Close()
	return response.Wait(ctx)
}

// allowLoopbackRegistry sets a parameter that only Podman reads. Docker accepts HTTP on loopback without it.
// Firekeeper pushes only to its own loopback address.
func allowLoopbackRegistry(request *http.Request) error {
	if strings.HasSuffix(request.URL.Path, "/push") {
		query := request.URL.Query()
		query.Set("tlsVerify", "false")
		request.URL.RawQuery = query.Encode()
	}
	return nil
}

// copyMessages writes the text of a progress stream and returns the error that the stream reports.
func copyMessages(to io.Writer, from io.Reader) error {
	decoder := json.NewDecoder(from)
	for {
		var message struct {
			Stream   string          `json:"stream"`
			Status   string          `json:"status"`
			ID       string          `json:"id"`
			Progress json.RawMessage `json:"progressDetail"`
			Error    string          `json:"error"`
		}
		if err := decoder.Decode(&message); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		text := message.Stream
		// A progress bar would fill the log.
		if message.Status != "" && len(message.Progress) <= len("{}") {
			text = strings.TrimSpace(message.ID+" "+message.Status) + "\n"
		}
		if message.Error != "" {
			return errors.New(strings.TrimSpace(message.Error))
		}
		if text != "" {
			if _, err := io.WriteString(to, text); err != nil {
				return err
			}
		}
	}
}
