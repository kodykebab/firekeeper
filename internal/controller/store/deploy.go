package store

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	// keptDeploys is how many builds of a workload stay in its history.
	keptDeploys = 20
	// keptImages is how many images of a workload stay for a rollback. They stay in the history too.
	keptImages = 5
)

// Deploy is one build for a workload. A build that ended in an unknown way has neither an image nor a problem.
type Deploy struct {
	ID         string    `json:"-"`
	WorkloadID string    `json:"-"`
	Actor      string    `json:"-"`
	At         time.Time `json:"-"`
	// Image is empty until the workload gets it.
	Image string `json:"-"`
	// Node is the one that builds.
	Node         string `json:"node,omitempty"`
	Problem      string `json:"problem,omitempty"`
	BeforeDeploy string `json:"before_deploy,omitempty"`
	// Stopped means that a person ended the build.
	Stopped bool      `json:"stopped,omitempty"`
	EndedAt time.Time `json:"ended_at,omitzero"`
	// Source is absent for a directory that a person sent.
	Source *DeployedCommit `json:"source,omitempty"`
}

// DeployedCommit describes the source of a deploy.
type DeployedCommit struct {
	Repository  string `json:"repository"`
	PullRequest int    `json:"pull_request,omitempty"`
	ID          string `json:"id"`
	Title       string `json:"title,omitempty"`
	Author      string `json:"author,omitempty"`
}

// StartDeploy adds a deploy of the present actor and forgets the oldest ones.
func (t *Tx) StartDeploy(deploy Deploy) error {
	content, err := json.Marshal(deploy)
	if err != nil {
		return err
	}
	if _, err := t.tx.Exec("INSERT INTO deploys (id, workload_id, actor, created_at, image, content) VALUES (?, ?, ?, ?, '', ?)",
		deploy.ID, deploy.WorkloadID, t.actor, milliseconds(t.now), string(content)); err != nil {
		return err
	}
	_, err = t.tx.Exec(`DELETE FROM deploys WHERE workload_id = ?1
		AND sequence NOT IN (SELECT sequence FROM deploys WHERE workload_id = ?1 ORDER BY sequence DESC LIMIT ?2)
		AND sequence NOT IN (SELECT MAX(sequence) FROM deploys WHERE workload_id = ?1 AND image != '' GROUP BY image ORDER BY 1 DESC LIMIT ?3)`,
		deploy.WorkloadID, keptDeploys, keptImages)
	return err
}

// StartCommand records an uncertain outcome before the agent can run anything.
func (t *Tx) StartCommand(deploy Deploy) error {
	deploy.BeforeDeploy = "unknown"
	content, err := json.Marshal(deploy)
	if err != nil {
		return err
	}
	return t.exec(ErrNotFound, "UPDATE deploys SET content = ? WHERE id = ? AND image = ''", string(content), deploy.ID)
}

// EndDeploy saves the result and the log. A commit that fails again in the same way takes the place of its last failure.
func (t *Tx) EndDeploy(deploy Deploy, log []byte) error {
	deploy.EndedAt = t.now
	content, err := json.Marshal(deploy)
	if err != nil {
		return err
	}
	compressed, err := compressLog(log)
	if err != nil {
		return err
	}
	if err := t.exec(nil, "UPDATE deploys SET image = ?, content = ?, log = ? WHERE id = ?", deploy.Image, string(content), compressed, deploy.ID); err != nil {
		return err
	}
	deploys, err := t.Deploys(deploy.WorkloadID)
	if err != nil || len(deploys) < 2 || !deploys[0].repeats(deploys[1]) {
		return err
	}
	return t.exec(nil, "DELETE FROM deploys WHERE id = ?", deploys[1].ID)
}

func compressLog(log []byte) ([]byte, error) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write(log); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return compressed.Bytes(), nil
}

func (d Deploy) repeats(before Deploy) bool {
	return d.BeforeDeploy == "" && before.BeforeDeploy == "" && d.Source != nil && before.Source != nil && d.Source.ID == before.Source.ID && d.Problem != "" && d.Problem == before.Problem
}

const selectDeploy = "SELECT id, workload_id, actor, created_at, image, content FROM deploys "

// Deploys returns the deploys of a workload, or all deploys for an empty ID, the newest first.
func (t *Tx) Deploys(workloadID string) ([]Deploy, error) {
	rows, err := t.tx.Query(selectDeploy+"WHERE ? IN ('', workload_id) ORDER BY sequence DESC", workloadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var deploys []Deploy
	for rows.Next() {
		deploy, err := scanDeploy(rows)
		if err != nil {
			return nil, err
		}
		deploys = append(deploys, deploy)
	}
	return deploys, rows.Err()
}

// Deploy finds the build or pull request test for log access and cancellation.
func (t *Tx) Deploy(id string) (Deploy, error) {
	deploy, err := scanDeploy(t.tx.QueryRow(selectDeploy+"WHERE id = ?1 UNION ALL SELECT id, workload_id, 'github', created_at, '', content FROM pull_tests WHERE id = ?1", id))
	return deploy, found(err)
}

func scanDeploy(row interface{ Scan(...any) error }) (deploy Deploy, err error) {
	var createdAt int64
	var content string
	if err := row.Scan(&deploy.ID, &deploy.WorkloadID, &deploy.Actor, &createdAt, &deploy.Image, &content); err != nil {
		return deploy, err
	}
	deploy.At = timeOf(createdAt)
	return deploy, json.Unmarshal([]byte(content), &deploy)
}

// DeployLog returns the end of the log. It is empty for a build that did not end.
func (t *Tx) DeployLog(id string) ([]byte, error) {
	var compressed []byte
	if err := t.tx.QueryRow("SELECT log FROM deploys WHERE id = ?1 UNION ALL SELECT log FROM pull_tests WHERE id = ?1", id).Scan(&compressed); err != nil || len(compressed) == 0 {
		return nil, found(err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}
	log, err := io.ReadAll(reader)
	return log, errors.Join(err, reader.Close())
}

// RollbackImages returns the images that the workload can still use, the newest first.
func RollbackImages(deploys []Deploy) []string {
	var images []string
	for _, deploy := range deploys {
		if deploy.Image != "" && !slices.Contains(images, deploy.Image) && len(images) < keptImages {
			images = append(images, deploy.Image)
		}
	}
	return images
}

// NeededImages returns the digests that a rollback or a saved generation can use.
func (t *Tx) NeededImages() ([]string, error) {
	workloads, err := t.Workloads("")
	if err != nil {
		return nil, err
	}
	var digests []string
	for _, workload := range workloads {
		if workload.Intent.Container == nil || workload.Intent.Container.Build == nil {
			continue
		}
		deploys, err := t.Deploys(workload.Intent.WorkloadID)
		if err != nil {
			return nil, err
		}
		for _, image := range append(RollbackImages(deploys), workload.Intent.Container.Image) {
			if digest := model.ImageDigest(image); digest != "" {
				digests = append(digests, digest)
			}
		}
	}
	return digests, nil
}
