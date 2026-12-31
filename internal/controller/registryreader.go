package controller

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/distribution/reference"
	"github.com/kodykebab/firekeeper/internal/controller/store"
)

// A tag family keeps spelling, precision and variant. Never switch e.g. alpine to debian.
var releaseTag = regexp.MustCompile(`^(v?)([0-9]{1,9}(?:\.[0-9]{1,9}){0,3})(-(?:alpine[0-9.]*|bookworm|trixie|slim|apache|management|bullseye|noble|ubuntu|debian))?$`)

type versionTag struct {
	name           string
	numbers        []int
	prefix, suffix string
}

func parseRelease(name string) versionTag {
	parts := releaseTag.FindStringSubmatch(name)
	if parts == nil {
		return versionTag{}
	}
	t := versionTag{name: name, prefix: parts[1], suffix: parts[3]}
	for part := range strings.SplitSeq(parts[2], ".") {
		if len(part) > 1 && part[0] == '0' {
			return versionTag{}
		}
		n, _ := strconv.Atoi(part)
		t.numbers = append(t.numbers, n)
	}
	return t
}

type registryReader struct {
	client           http.Client
	host, path, auth string
	current          versionTag
}

func publicRegistry(image string) (registryReader, error) {
	named, err := reference.ParseNormalizedNamed(image)
	tagged, ok := named.(reference.Tagged)
	if err != nil || !ok {
		return registryReader{}, errors.New("choose a numeric version tag to check for releases")
	}
	r := registryReader{path: reference.Path(named), current: parseRelease(tagged.Tag())}
	if r.current.name == "" {
		return r, errors.New("choose a stable numeric tag with a supported variant")
	}
	// Never follow registry challenges or redirects to an address supplied by a workload.
	switch reference.Domain(named) {
	case "docker.io":
		r.host = "registry-1.docker.io"
		r.auth = "https://auth.docker.io/token?service=registry.docker.io"
	case "ghcr.io":
		r.host = "ghcr.io"
		r.auth = "https://ghcr.io/token?service=ghcr.io"
	default:
		return r, errors.New("automatic checks support public Docker Hub and GHCR images")
	}
	r.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return r, nil
}

func (r registryReader) get(ctx context.Context, address, token string, dst any) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return "", errors.New("invalid registry address")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/json")
	}
	res, err := r.client.Do(req)
	if err != nil {
		return "", errors.New("cannot reach the registry. Check connectivity and retry")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("registry returned HTTP %d. Check public access and rate limits", res.StatusCode)
	}
	if res.Header.Get("Link") != "" {
		return "", errors.New("registry tag list is incomplete")
	}
	limit := 1 << 20
	if token == "" {
		limit = 64 << 10
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, int64(limit)+1))
	if err != nil || len(raw) > limit || json.Unmarshal(raw, dst) != nil {
		return "", errors.New("invalid or oversized registry response")
	}
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
	if claim := res.Header.Get("Docker-Content-Digest"); claim != "" && claim != digest {
		return "", errors.New("registry digest mismatch")
	}
	return digest, nil
}

func (r registryReader) check(ctx context.Context, check *store.ImageCheck) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var auth struct{ Token string }
	if _, err := r.get(ctx, r.auth+"&scope="+url.QueryEscape("repository:"+r.path+":pull"), "", &auth); err != nil {
		return err
	}
	if auth.Token == "" {
		return errors.New("the registry refused anonymous access")
	}
	base := "https://" + r.host + "/v2/" + r.path
	var list struct{ Tags []string }
	if _, err := r.get(ctx, base+"/tags/list?n=10000", auth.Token, &list); err != nil {
		return err
	}
	if len(list.Tags) == 0 || len(list.Tags) > 10000 {
		return errors.New("empty or incomplete tag list")
	}
	var newer []versionTag
	for _, tag := range list.Tags {
		t := parseRelease(tag)
		if t.prefix == r.current.prefix && t.suffix == r.current.suffix && len(t.numbers) == len(r.current.numbers) && slices.Compare(t.numbers, r.current.numbers) > 0 {
			newer = append(newer, t)
		}
	}
	slices.SortFunc(newer, func(a, b versionTag) int { return slices.Compare(b.numbers, a.numbers) })
	if r.host == "ghcr.io" {
		parts := strings.Split(r.path, "/")
		if len(parts) >= 2 {
			check.Releases = "https://github.com/" + parts[0] + "/" + parts[1] + "/releases"
		}
	} else {
		check.Releases = "https://hub.docker.com/r/" + r.path + "/tags"
	}
	// Check a bounded number of newer releases in case the newest dropped a platform.
	for _, tag := range newer[:min(3, len(newer))] {
		var index struct {
			Manifests []struct {
				Digest   string
				Platform struct{ OS, Architecture string }
			}
			Annotations map[string]string
		}
		digest, err := r.get(ctx, base+"/manifests/"+tag.name, auth.Token, &index)
		if err != nil {
			return err
		}
		for _, m := range index.Manifests {
			if m.Platform.OS == "linux" && m.Platform.Architecture == check.Architecture && platformDigest.MatchString(m.Digest) {
				repository, _ := reference.ParseNormalizedNamed(check.Current)
				check.Candidate = repository.Name() + ":" + tag.name + "@" + digest
				check.Major = tag.numbers[0] != r.current.numbers[0]
				if source := index.Annotations["org.opencontainers.image.source"]; releaseSource.MatchString(source) {
					check.Releases = strings.TrimSuffix(source, ".git") + "/releases"
				}
				return nil
			}
		}
	}
	if len(newer) > 0 {
		return errors.New("no verified Linux " + check.Architecture + " image among the newest releases")
	}
	return nil
}

var platformDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
var releaseSource = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9_-]+/[A-Za-z0-9_.-]+$`)
